package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"github.com/shibukawa/tinybind-go/internal/gensource"
	"github.com/shibukawa/tinybind-go/internal/godoc"
)

// FieldSource is where a request field is read from.
type FieldSource string

const (
	SourceInput   FieldSource = "input"
	SourceQuery   FieldSource = "query"
	SourcePayload FieldSource = "payload"
	SourcePath    FieldSource = "path"
	SourceHeader  FieldSource = "header"
	SourceCookie  FieldSource = "cookie"
	SourceMethod  FieldSource = "method"
)

// Composite and special field kinds.
const (
	KindRestAny = "rest_any" // map[string]any with payload:"*"
	// KindAny is a field declared as any or interface{}: an arbitrary JSON
	// value, decoded to the shapes encoding/json gives an any destination and
	// encoded back from them. It used to leave the plan without a word, so a
	// member arriving under its name was skipped and a value set in Go was
	// never written.
	KindAny     = "any"
	KindRestRaw = "rest_raw" // map[string]json.RawMessage with payload:"*"
	KindStruct  = "struct"
	KindSlice   = "slice"
	// KindArray is a fixed-length Go array field, which is a different kind
	// from KindSlice because the two decode differently: a slice is built and
	// assigned, while an array is filled in place against a length the type
	// already states. Encoding is the one place they agree, and both arms say
	// so by sharing it.
	KindArray = "array"
	// KindBytes is a slice or a fixed-length array of bytes, which is one kind
	// rather than an element kind because its wire form has nothing to do with
	// the uint8 it is made of: a base64 string in JSON and a byte string in
	// CBOR. ArrayLen tells the two spellings apart, exactly as it does for
	// KindArray.
	KindBytes = "bytes"
	KindMap   = "map"
	// KindPtr is a pointer field: nil is null on the wire, and anything else
	// is the pointee, which Elem describes. It used to leave the plan in
	// silence, which is how a recursive type such as a tree node or a
	// retweeted status lost its link.
	KindPtr = "ptr"
	// KindForeign is a field whose type is declared in another package and
	// carries its own JSON codec through the jsonbind interfaces.
	//
	// Such a field used to be dropped from the plan without a word, because
	// analysis is per package and a qualified type name resolves to nothing it
	// can walk. It still resolves to nothing this run can walk; what changed is
	// that the type can say it does not need walking.
	KindForeign = "foreign"
)

// ForeignCodec records which halves of the jsonbind codec contract a foreign
// field's type carries.
//
// A type carrying one half is usable in that direction alone. Which halves a
// field needs is a property of its parent's usage, which is not known while the
// field is being admitted, so both are recorded and the requirement is checked
// at emission by checkForeignFieldDirections.
type ForeignCodec struct {
	// Append is AppendJSONTo on the value, so the field can be encoded.
	Append bool
	// Decode is DecodeJSONFrom on the pointer, so the field can be read.
	Decode bool
}

// Any reports whether either half is present, which is what admits the field at
// all.
func (c ForeignCodec) Any() bool { return c.Append || c.Decode }

// FieldPlan is one struct field mapping plan (compile-time).
type FieldPlan struct {
	Name      string      // Go field name
	Wire      string      // wire / tag name ("*" for payload rest)
	Source    FieldSource // input|query|payload|path|header|cookie|method
	Kind      string      // string|int|int64|bool|float64|file|rest_*|struct|slice|map
	JSON      string      // json name for encode/document keys
	JSONSkip  bool        // json:"-": the JSON codec neither writes nor reads it
	OmitEmpty bool        // json:",omitempty": skip when it would encode as "", [] or {}
	OmitZero  bool        // json:",omitzero": skip when the field holds the Go zero value
	Check     CheckRules  // from check:"" tag; empty if absent
	Enum      EnumRule    // from enum:"" tag; unset if absent
	Default   DefaultRule // from default:"" tag; unset if absent
	TypeName  string      // KindStruct name, or element struct name for slice/map of struct
	// Named is the declared type of a field whose Kind was resolved from that
	// type's underlying kind, such as UserID for a named string. It is empty
	// for a field written as a predeclared type.
	//
	// Generated code converts across it in both directions, because the codec
	// works in the underlying kind and the field is declared in the named one.
	Named string
	// Foreign is which codec halves a KindForeign field's type carries. It is
	// the zero value for every other kind.
	Foreign  ForeignCodec
	ElemKind string // for slice/array/map: string|int|int64|bool|float64|struct
	// ElemNamed is the declared type of a collection element whose ElemKind was
	// resolved from that type's underlying kind, such as Mark for a []Mark over
	// uint. It is the element's half of Named, and empty when the element is
	// written as a predeclared type.
	ElemNamed string
	// ArrayLen is a KindArray field's length exactly as it was written, so a
	// generated type spells [boardSize]Cell the way the source did rather than
	// resolving the constant behind the author's back. It is empty for every
	// other kind.
	ArrayLen string
	// Elem describes the element of a collection, or the pointee of a
	// pointer, when that is itself a collection or a pointer: a [][]float64
	// is a slice whose Elem is a slice of float64, a *Node a pointer whose
	// Elem is the struct. It is nil when ElemKind says everything, which is
	// every scalar, struct and any element, so the readers of ElemKind keep
	// working unchanged and only the two JSON emitters and the schema walk
	// down.
	Elem     *FieldPlan
	DB       string // SQL result column (db tag or snake_case field name)
	GroupKey bool   // groupkey tag presence
	Doc      string // godoc of the field (doc or line comment)
}

// Read renders an expression yielding the field's value in its underlying
// kind, so a codec working in that kind can consume it.
//
// A field declared as a predeclared type reads as itself; one declared as a
// named type is converted, because Go has no implicit conversion between the
// two and generated code that omitted it would not compile.
func (f FieldPlan) Read(expr string) string {
	if f.Named == "" {
		return expr
	}
	return f.Kind + "(" + expr + ")"
}

// Write renders an expression converting a value of the underlying kind back
// to the field's declared type, for the assigning direction.
func (f FieldPlan) Write(expr string) string {
	if f.Named == "" {
		return expr
	}
	return f.Named + "(" + expr + ")"
}

// ElemPlan is the collection element as a field of its own, which is what lets
// the scalar emitters serve an element without knowing they are inside a
// collection. It carries the element's declared name, so the conversions Read
// and Write spell for a named field are the same ones an element gets.
func (f FieldPlan) ElemPlan() FieldPlan {
	if f.Elem != nil {
		return *f.Elem
	}
	return FieldPlan{Kind: f.ElemKind, TypeName: f.TypeName, Named: f.ElemNamed}
}

// ElemGoType is the Go type of one element, as generated code has to spell it.
func (f FieldPlan) ElemGoType() string {
	switch {
	case f.Elem != nil:
		return f.Elem.GoType()
	case f.ElemKind == KindStruct:
		return f.TypeName
	case f.ElemNamed != "":
		return f.ElemNamed
	default:
		return f.ElemKind
	}
}

// HasValidation reports whether anything about the field can reject a bound
// value, across every tag that carries a constraint.
func (f FieldPlan) HasValidation() bool {
	return f.Check.HasValidation() || f.Enum.Set
}

// NeedsPresence is true when codegen must track whether the field was present:
// validation has to skip absent optional values, and a default only applies to
// a field nobody supplied.
func (f FieldPlan) NeedsPresence() bool {
	return f.HasValidation() || f.Default.Set
}

// IsRest reports whether f is a payload rest map field.
func (f FieldPlan) IsRest() bool {
	return f.Kind == KindRestAny || f.Kind == KindRestRaw
}

// BindsFromString reports a field a query, path, header or cookie value can
// fill: every scalar, plus a byte sequence, which is the one composite that has
// a string form.
func (f FieldPlan) BindsFromString() bool {
	return f.Kind == KindBytes || !f.IsComposite()
}

// BindsRepeatedFromQuery reports a field one repeated query key fills: a slice
// of scalars. A URL carries a key many times natively and an urlencoded form
// submits a checkbox group exactly that way, so this is the one composite
// besides a byte sequence that a query string has a spelling for.
//
// A slice of struct is not one: an object still needs a document.
func (f FieldPlan) BindsRepeatedFromQuery() bool {
	return f.Kind == KindSlice && isScalarKind(f.ElemKind)
}

// IsComposite reports nested struct/slice/map kinds.
//
// A foreign field counts, because it is read from the document body through a
// raw sub-slice exactly as a nested struct is, and never from the query.
func (f FieldPlan) IsComposite() bool {
	return f.Kind == KindStruct || f.Kind == KindSlice || f.Kind == KindArray || f.Kind == KindBytes || f.Kind == KindMap || f.Kind == KindForeign || f.Kind == KindAny || f.Kind == KindPtr
}

// StructTypeName is the name of the struct this field reaches, through any
// collections and pointers on the way, or empty when it reaches none.
func (f FieldPlan) StructTypeName() string {
	for e := &f; e != nil; e = e.Elem {
		if e.Kind == KindStruct || e.ElemKind == KindStruct {
			return e.TypeName
		}
	}
	return ""
}

// IsFixedBytes reports a KindBytes field declared as [N]byte rather than
// []byte, which is the one thing the two spellings decode differently.
func (f FieldPlan) IsFixedBytes() bool { return f.Kind == KindBytes && f.ArrayLen != "" }

// BytesRead renders a KindBytes field as the []byte every helper takes, which
// for a fixed-length field means slicing it.
func (f FieldPlan) BytesRead(expr string) string {
	if f.IsFixedBytes() {
		return expr + "[:]"
	}
	return expr
}

// GoType returns a Go type string for generated code (e.g. NestedCustomer, []string).
func (f FieldPlan) GoType() string {
	switch f.Kind {
	case KindStruct:
		return f.TypeName
	case KindSlice:
		return "[]" + f.ElemGoType()
	case KindArray:
		return "[" + f.ArrayLen + "]" + f.ElemGoType()
	case KindBytes:
		// Spelled byte rather than uint8: they are the same type, and byte is
		// what an author writing a blob field wrote.
		if f.IsFixedBytes() {
			return "[" + f.ArrayLen + "]byte"
		}
		return "[]byte"
	case KindMap:
		return "map[string]" + f.ElemGoType()
	case KindPtr:
		return "*" + f.ElemGoType()
	case KindRestAny:
		return "map[string]any"
	case KindRestRaw:
		return "map[string]json.RawMessage"
	case KindAny:
		return "any"
	case "file":
		return "httpbind.File"
	default:
		if f.Named != "" {
			return f.Named
		}
		return f.Kind
	}
}

const (
	httpbindImportPath = "github.com/shibukawa/tinybind-go/httpbind"
	jsonbindImportPath = "github.com/shibukawa/tinybind-go/jsonbind"
	sqlbindImportPath  = "github.com/shibukawa/tinybind-go/sqlbind"
)

// TypePlan is the mapping plan for one struct type.
type TypePlan struct {
	Name string
	// SourcePath is the Go file that declares the type. It is the owning source
	// of every artifact generated for this type.
	SourcePath string
	Fields     []FieldPlan
	// Doc is the godoc of the type declaration.
	Doc string
	// Usage records which generated entry points are referenced by source code.
	// Zero means the type is unused and emits no mapping paths.
	Usage Usage
	// DirectUsage excludes usage inherited from containing structs.
	DirectUsage Usage
}

// Usage selects generated mapping entry points.
type Usage uint32

const (
	UsageBind Usage = 1 << iota
	UsageWrite
	UsageDecodeJSON
	UsageEncodeJSON
	UsageScanRows
	UsageEncodeItem
	UsageDecodeItem
	UsageItemKey
	UsageEncodeEntity
	UsageDecodeEntity
	UsageEntityKey
	UsageCacheKey
	// UsageAppendMethod and UsageDecodeMethod publish a type's JSON codec as
	// the Appender and Decoder methods of the jsonbind package, so a consumer
	// that never analyzed the type can still encode and decode it.
	//
	// Only a jsonbind annotation sets them, and each direction is its own bit
	// because the annotation names the direction. Reading the direction off the
	// type's overall usage instead would publish both methods for a type that
	// asked for one, since GenerateAll gives every type every codec.
	//
	// They stay out of UsageAll for the reason UsageItem does: a type reached
	// by an ordinary call site should not acquire a public method it never
	// asked for, since that is code size in every binary carrying the type.
	UsageAppendMethod
	UsageDecodeMethod
	// The four CBOR codec bits, one per container shape and direction, set by
	// the cborbind entry point a call site named. They stay out of UsageAll and
	// have no generate-all rule at all: a CBOR codec is a protocol, so giving
	// every struct in a package one would publish a wire format nobody asked
	// for. The item and entity codecs each have a tag-driven generate-all; this
	// has none, because there is no tag that means "this is a message".
	UsageCBORArrayEncode
	UsageCBORArrayDecode
	UsageCBORMapEncode
	UsageCBORMapDecode
	// UsageBindObject emits BindObject<Type>, a binder from an already-parsed
	// JSON object. No call site sets it; only a TypeRequest asks for it, which
	// is why it stays out of UsageAll: GenerateAll would otherwise give every
	// struct an exported function nobody named.
	UsageBindObject
	UsageAll = UsageBind | UsageWrite | UsageDecodeJSON | UsageEncodeJSON
	// UsageJSONMethods is either published method, for a caller asking whether
	// a type publishes any.
	UsageJSONMethods = UsageAppendMethod | UsageDecodeMethod
	// UsageItem is every DynamoDB item entry point. It stays out of UsageAll:
	// the item codec has its own generate-all rule, which requires a dynamo tag,
	// so an unrelated request struct never acquires one.
	UsageItem = UsageEncodeItem | UsageDecodeItem | UsageItemKey
	// UsageEntity is every Firestore entity entry point, and stays out of
	// UsageAll for the same reason, requiring a firestore tag instead.
	UsageEntity = UsageEncodeEntity | UsageDecodeEntity | UsageEntityKey
	// UsageCBORArray and UsageCBORMap are one shape's two directions, and
	// UsageCBOR is every CBOR bit, for a caller asking whether a type has a
	// codec of that shape at all.
	UsageCBORArray = UsageCBORArrayEncode | UsageCBORArrayDecode
	UsageCBORMap   = UsageCBORMapEncode | UsageCBORMapDecode
	UsageCBOR      = UsageCBORArray | UsageCBORMap
	// usageEmittedByMapping is every bit the mapping emitter reads. It is what
	// decides whether a struct the walk could not map is a defect or merely a
	// struct: the item, entity and cache-key codecs are written by their own
	// passes over their own analyses, and none of them needs a field plan from
	// this one.
	usageEmittedByMapping = UsageAll | UsageScanRows | UsageJSONMethods | UsageBindObject
)

// DiscoverySymbol identifies a generic function and the entry point it needs.
// PackagePath is matched by go/types identity, so import aliases are supported.
type DiscoverySymbol struct {
	PackagePath         string
	Name                string
	ReceiverPackagePath string
	ReceiverType        string
	Usage               Usage
	TypeArgument        int
	ArgumentType        *int
}

// PackagePlan is all type plans in a package.
type PackagePlan struct {
	Package     string
	PackagePath string
	Types       []TypePlan
	// ServerActions are the typed server actions this package emits an entry
	// point for, carried from Options so emission needs no second input.
	ServerActions []ServerAction
	// CBORHTTP and CBORHTTPProfile carry Options.EnableCBORHTTP and its profile
	// into emission, the way ServerActions travels: emission takes a plan and a
	// transport target and no Options.
	CBORHTTP        bool
	CBORHTTPProfile CBORHTTPProfile
	// Discovered lists type names referenced by configured generic call sites.
	Discovered []string
}

// AnalyzePackage builds field plans for all package-level structs with exported fields.
// Generic call discovery (Bind/Write/DecodeJSON/EncodeJSON) uses go/types symbol identity.
func AnalyzePackage(dir string) (*PackagePlan, error) {
	opts := DefaultOptions()
	opts.GenerateAll = true
	return AnalyzePackageWithOptions(dir, opts)
}

// AnalyzePackageWithOptions is AnalyzePackage with customizable call targets.
func AnalyzePackageWithOptions(dir string, opts Options) (*PackagePlan, error) {
	return analyzeLoadedPackage(newPackageLoad(dir), opts)
}

// analyzeLoadedPackage builds the plan from a package the run already loaded.
func analyzeLoadedPackage(load *packageLoad, opts Options) (*PackagePlan, error) {
	pkg, err := load.get()
	if err != nil {
		return nil, err
	}

	plan := &PackagePlan{Package: pkg.Name, PackagePath: pkg.PkgPath}
	discovered := map[string]Usage{}
	// unmappable holds the structs this walk could not map, against the day
	// something turns out to need one. See checkUnmappable.
	unmappable := map[string]error{}
	normalized, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	symbols := normalized.symbols
	fset := pkg.Fset
	// Merged across the package's files, for the synthesized argument struct of
	// a typed server action. That struct belongs to no file, so it is analyzed
	// against everything the package can name rather than against one file's
	// imports. Two files aliasing different packages alike would collapse here,
	// which no analyzed file has ever done and which a type checker would catch
	// downstream anyway.
	packageBinderNames := map[string]bool{}
	packageForeignCodecs := map[string]ForeignCodec{}
	packageNamedKinds := map[string]NamedKind{}
	for _, f := range pkg.Syntax {
		if f == nil {
			continue
		}
		base, sourcePath := "", ""
		if fset != nil {
			// A file the parser could not read still arrives as a syntax
			// entry, but it reports token.NoPos and the FileSet has no handle
			// for it. Leaving the path empty is what the fset == nil arm above
			// already does, and everything downstream tolerates it.
			if handle := fset.File(f.Pos()); handle != nil {
				sourcePath = handle.Name()
				base = filepath.Base(sourcePath)
			}
		}
		if strings.HasSuffix(base, "_test.go") ||
			strings.HasSuffix(base, "_httpbind_gen.go") ||
			strings.HasSuffix(base, "_openapi_gen.go") ||
			base == "httpbind_gen.go" ||
			base == "httpbind_openapi_gen.go" ||
			base == "tinybind_gen.go" ||
			base == "tinybind_openapi_gen.go" ||
			// Nothing a generation run wrote is an input to what it reads,
			// whatever the output file was named or headed with.
			gensource.IsGenerated(f, normalized.parserConfig.GeneratedHeaders...) {
			continue
		}
		binderNames := configuredTypeNames(f, normalized.fileTypes, pkg.Imports)
		foreignCodecs := codecCapableTypeNames(f, pkg.TypesInfo)
		namedKinds := namedFieldKinds(f, pkg.TypesInfo, plan.PackagePath)
		for name, ok := range binderNames {
			packageBinderNames[name] = ok
		}
		for name, codec := range foreignCodecs {
			packageForeignCodecs[name] = codec
		}
		for name, kind := range namedKinds {
			packageNamedKinds[name] = kind
		}
		discoveredInFile, err := discoverGenericTypeArgs(f, pkg.TypesInfo, symbols, plan.PackagePath)
		if err != nil {
			return nil, err
		}
		for name, usage := range discoveredInFile {
			discovered[name] |= usage
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name == nil {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok || st.Fields == nil {
					continue
				}
				// An ungrouped declaration carries its doc on the GenDecl;
				// a group's own doc describes the group, not each spec.
				var declDoc *ast.CommentGroup
				if len(gd.Specs) == 1 {
					declDoc = gd.Doc
				}
				tp, ok, err := analyzeStruct(ts.Name.Name, godoc.Text(ts.Doc, declDoc), st, binderNames, foreignCodecs, namedKinds)
				if err != nil {
					// Held rather than raised. This walk visits every
					// package-level struct, including ones no mapping path will
					// ever touch, and a field kind the JSON codec cannot map is
					// only a defect for a struct something asks it to map.
					// Which structs those are is not known until usage is
					// assigned below, so the refusal waits there.
					unmappable[ts.Name.Name] = fmt.Errorf("%s: %w", ts.Name.Name, err)
					continue
				}
				if ok {
					tp.SourcePath = sourcePath
					plan.Types = append(plan.Types, tp)
				}
			}
		}
	}
	if err := applyTypeRequests(plan, opts.TypeRequests, discovered, unmappable); err != nil {
		return nil, err
	}
	for name := range discovered {
		plan.Discovered = append(plan.Discovered, name)
	}
	for i := range plan.Types {
		plan.Types[i].Usage = discovered[plan.Types[i].Name]
		plan.Types[i].DirectUsage = plan.Types[i].Usage
	}
	if opts.GenerateAll {
		for i := range plan.Types {
			plan.Types[i].Usage |= UsageAll & normalized.enabledUsage
			plan.Types[i].DirectUsage |= UsageAll & normalized.enabledUsage
		}
	}
	if err := checkUnmappable(plan, discovered, unmappable, opts.GenerateAll); err != nil {
		return nil, err
	}
	propagateNestedUsage(plan.Types)
	// A typed server action's argument struct and result type are named by a
	// call this phase is about to write, and rule:generated-source-not-discovered
	// requires every analysis to skip such a call. The declaration is what marks
	// them instead, which is why this runs after usage is otherwise settled.
	if err := planServerActions(plan, opts.ServerActions, packageBinderNames, packageForeignCodecs, packageNamedKinds); err != nil {
		return nil, err
	}
	plan.CBORHTTP = opts.EnableCBORHTTP
	plan.CBORHTTPProfile = opts.CBORHTTPProfile
	return plan, nil
}

func configuredTypeNames(f *ast.File, configured []TypePattern, imports map[string]*packages.Package) map[string]bool {
	out := map[string]bool{}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		local := filepath.Base(path)
		if imported := imports[path]; imported != nil && imported.Name != "" {
			local = imported.Name
		}
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == "_" || local == "." {
			continue
		}
		for _, q := range configured {
			if path == q.PackagePath {
				out[local+"."+q.Name] = true
			}
		}
	}
	return out
}

// codecCapableTypeNames reports which qualified type names used as struct field
// types in this file carry their own JSON codec.
//
// The key is the name as written, so the field analysis below can look it up
// from the AST alone, the way it already looks up a configured file type.
//
// Only selector expressions actually appearing as field types are resolved,
// rather than every exported type of every import: the set is small and the
// answer is needed for exactly those.
func codecCapableTypeNames(f *ast.File, info *types.Info) map[string]ForeignCodec {
	if f == nil || info == nil {
		return nil
	}
	out := map[string]ForeignCodec{}
	ast.Inspect(f, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, field := range st.Fields.List {
			sel, ok := field.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel == nil {
				continue
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				continue
			}
			name := pkg.Name + "." + sel.Sel.Name
			if _, seen := out[name]; seen {
				continue
			}
			out[name] = carriesJSONCodec(info.TypeOf(field.Type))
		}
		return true
	})
	return out
}

// NamedKind is what a same-package named type resolves to underneath.
//
// A named type is not a struct just because it is not a predeclared scalar,
// which is what the field analysis assumed before this: it mapped every
// same-package identifier to a nested struct, and a named scalar then had a
// codec named for it that nothing emitted, because only struct declarations
// enter the plan.
type NamedKind struct {
	// Kind is the bind kind the underlying type supports: one of the scalar
	// names, or KindStruct. Empty means the underlying type is one this
	// generator cannot place.
	Kind string
	// Underlying is the underlying type as written, for the diagnostic that
	// reports a type nothing can be done with.
	Underlying string
	// Declared is the name generated code spells for this field's type: the
	// name of the *types.Named the identifier resolves to once every alias
	// layer is peeled away. It is "" when nothing resolves to a same-package
	// *types.Named at all -- a predeclared scalar, or an alias of one -- which
	// is what lets such a field read and write with no conversion at all,
	// identical to declaring it with the predeclared type directly.
	Declared string
	// ForeignPackage is the import path an alias resolved into when it is not
	// this package's own. Set only when Kind and Underlying are both unset:
	// this package's run is the only thing that will ever generate a
	// decode<Name>JSON, so a struct declared elsewhere cannot be planned here,
	// and neither can a scalar whose identity this generator would have to
	// spell with an import it does not manage.
	ForeignPackage string
}

// namedFieldKinds resolves every same-package identifier used as a struct field
// type in this file to what it is underneath.
//
// It is precomputed per file, the way the file type and foreign codec sets are,
// so the field analysis stays an AST walk with a lookup rather than gaining a
// type checker of its own.
func namedFieldKinds(f *ast.File, info *types.Info, packagePath string) map[string]NamedKind {
	if f == nil || info == nil {
		return nil
	}
	out := map[string]NamedKind{}
	ast.Inspect(f, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, field := range st.Fields.List {
			collectNamedKinds(field.Type, info, packagePath, out)
		}
		return true
	})
	return out
}

// collectNamedKinds records the identifier at every position a field type can
// put one, so an element type is resolved as well as a whole field type.
//
// packagePath is carried down to resolveNamedKind unchanged: it is the package
// this run is analyzing, needed there to tell an alias reaching a same-package
// declaration from one crossing into another package's.
func collectNamedKinds(expr ast.Expr, info *types.Info, packagePath string, out map[string]NamedKind) {
	switch e := expr.(type) {
	case *ast.Ident:
		if _, seen := out[e.Name]; seen {
			return
		}
		out[e.Name] = resolveNamedKind(info.TypeOf(e), packagePath)
	case *ast.ArrayType:
		collectNamedKinds(e.Elt, info, packagePath, out)
	case *ast.MapType:
		collectNamedKinds(e.Value, info, packagePath, out)
	case *ast.StarExpr:
		collectNamedKinds(e.X, info, packagePath, out)
	}
}

// resolveNamedKind resolves t -- the type of a same-package identifier used as
// a struct field type or collection element -- to what it is underneath, per
// requirement:alias-transparent-type-analysis: an alias behaves exactly like
// the type it names, at every depth.
//
// packagePath is the package this run is analyzing. It is needed only to tell
// a same-package declaration from one an alias reaches across a package
// boundary into, which this generator can no more plan for than it could plan
// for the same foreign type spelled out with its package qualifier.
func resolveNamedKind(t types.Type, packagePath string) NamedKind {
	if t == nil {
		return NamedKind{}
	}
	// types.Unalias follows an entire alias chain to its end, not just one
	// layer: type M = Mark (with type Mark uint) lands on Mark's own
	// *types.Named exactly as if the field had been declared Mark directly,
	// and type Mark = uint lands on uint's own *types.Basic with no Named in
	// sight at all.
	resolved := types.Unalias(t)
	var declared string
	if named, ok := resolved.(*types.Named); ok && named.Obj() != nil {
		if pkg := named.Obj().Pkg(); pkg != nil && pkg.Path() != packagePath {
			// This package's run is the only thing that will ever generate a
			// decode<Name>JSON, so a struct declared elsewhere is refused
			// exactly as one reached any other way already is -- the field
			// kind analysis does not learn a new way to reach foreign code.
			return NamedKind{ForeignPackage: pkg.Path()}
		}
		// Declared is the type's own declared name, not necessarily the
		// identifier the field was written with: for a plain defined type the
		// two are the same string, and for an alias they differ, which is
		// what makes type M = Mark generate the same conversions type Mark
		// would rather than calling a conversion "M" that only compiles by
		// coincidence.
		declared = named.Obj().Name()
		resolved = named.Underlying()
	}
	// declared stays "" when resolved never passed through a same-package
	// *types.Named at all: a predeclared scalar, or an alias of one. A field
	// in that shape reads and writes as its underlying kind with no
	// conversion, which is what makes it byte-identical to declaring the
	// field with the predeclared type directly -- the acceptance
	// requirement:alias-transparent-type-analysis states for every site it
	// covers, this one included.
	kind := NamedKind{Underlying: resolved.String(), Declared: declared}
	switch u := resolved.(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.String:
			kind.Kind = "string"
		case types.Int:
			kind.Kind = "int"
		case types.Int64:
			kind.Kind = "int64"
		case types.Bool:
			kind.Kind = "bool"
		case types.Float64:
			kind.Kind = "float64"
		case types.Int8:
			kind.Kind = "int8"
		case types.Int16:
			kind.Kind = "int16"
		case types.Int32:
			// types.Int32 is also rune.
			kind.Kind = "int32"
		case types.Uint:
			kind.Kind = "uint"
		case types.Uint8:
			kind.Kind = "uint8"
		case types.Uint16:
			kind.Kind = "uint16"
		case types.Uint32:
			kind.Kind = "uint32"
		case types.Uint64:
			kind.Kind = "uint64"
		}
	case *types.Struct:
		kind.Kind = KindStruct
	}
	return kind
}

// carriesJSONCodec reports which halves of the jsonbind codec contract t
// carries: AppendJSONTo on the value, DecodeJSONFrom on the pointer.
//
// The check is structural rather than against the declared interfaces, so it
// needs no import of jsonbind in the file being analyzed and holds for a type
// whose author never named the interface either.
//
// The directions are reported separately rather than collapsed into one answer
// because this runs while the file is being walked, and a type's usage is
// assigned only after every type is collected. At the moment a field is
// admitted nobody knows yet which direction its parent will need, so a field
// carrying one direction cannot be judged here — it is admitted with what it
// has, and checkForeignFieldDirections refuses it later only if the parent
// turns out to need the half it lacks.
func carriesJSONCodec(t types.Type) ForeignCodec {
	if t == nil {
		return ForeignCodec{}
	}
	return ForeignCodec{
		Append: hasMethodShape(t, "AppendJSONTo"),
		Decode: hasMethodShape(types.NewPointer(t), "DecodeJSONFrom"),
	}
}

func hasMethodShape(t types.Type, name string) bool {
	set := types.NewMethodSet(t)
	for i := 0; i < set.Len(); i++ {
		fn, ok := set.At(i).Obj().(*types.Func)
		if !ok || fn.Name() != name {
			continue
		}
		signature, ok := fn.Type().(*types.Signature)
		if !ok || signature.Params().Len() != 1 || signature.Results().Len() != 1 {
			return false
		}
		if !isByteSliceType(signature.Params().At(0).Type()) {
			return false
		}
		switch name {
		case "AppendJSONTo":
			return isByteSliceType(signature.Results().At(0).Type())
		default:
			named, ok := signature.Results().At(0).Type().(*types.Named)
			return ok && named.Obj() != nil && named.Obj().Name() == "error" && named.Obj().Pkg() == nil
		}
	}
	return false
}

func isByteSliceType(t types.Type) bool {
	slice, ok := t.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	return isByteSlice(slice)
}

// discoverGenericTypeArgs finds type arguments of httpbind Bind/Write/DecodeJSON/EncodeJSON
// using go/types-resolved function identity (import-alias safe).
func discoverGenericTypeArgs(f *ast.File, info *types.Info, symbols []DiscoverySymbol, packagePath string) (map[string]Usage, error) {
	out := map[string]Usage{}
	if f == nil || info == nil {
		return out, nil
	}
	var discoveryErr error
	ast.Inspect(f, func(n ast.Node) bool {
		if discoveryErr != nil {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		obj := objectOfCall(info, call.Fun)
		for _, symbol := range symbols {
			if !discoverySymbolMatches(obj, symbol) {
				continue
			}
			signature, _ := obj.Type().(*types.Signature)
			if symbol.ArgumentType != nil {
				if signature == nil || signature.Params().Len() <= *symbol.ArgumentType {
					discoveryErr = fmt.Errorf("generator: call pattern %s.%s argument_type index %d exceeds wrapper signature", symbol.PackagePath, symbol.Name, *symbol.ArgumentType)
					return false
				}
			} else if signature == nil || signature.TypeParams().Len() <= symbol.TypeArgument {
				discoveryErr = fmt.Errorf("generator: call pattern %s.%s generic_argument index %d exceeds wrapper signature", symbol.PackagePath, symbol.Name, symbol.TypeArgument)
				return false
			}
			args := genericTypeArgExprs(call.Fun)
			if symbol.ArgumentType != nil {
				if len(call.Args) > *symbol.ArgumentType {
					if name := argumentTypeName(info.TypeOf(call.Args[*symbol.ArgumentType])); name != "" {
						out[name] |= symbol.Usage
					}
				}
				continue
			}
			if len(args) > symbol.TypeArgument {
				name, declaredIn := namedTypeIdentity(info.TypeOf(args[symbol.TypeArgument]))
				if err := checkDeclarationIsLocal(symbol, name, declaredIn, packagePath); err != nil {
					discoveryErr = err
					return false
				}
				if name != "" {
					out[name] |= symbol.Usage
				}
				continue
			}
			if name := instantiatedTypeNameAt(info, call.Fun, symbol.TypeArgument); name != "" {
				out[name] |= symbol.Usage
			}
		}
		return true
	})
	return out, discoveryErr
}

// checkDeclarationIsLocal refuses a codec annotation naming a type this package
// does not declare.
//
// Only an annotation is checked, which the published-method bits identify: an
// ordinary generic call may legitimately name a type from anywhere, and this
// package planning nothing for it is the right answer there.
//
// An annotation is different. It is a request to generate, and generation is
// per package: the plan holds this package's declarations, so a name that
// matches none of them marks nothing and emits nothing. Left alone that is
// silent — the author writes the annotation, gets no codec, and is told
// nothing, which is the failure this whole mechanism exists to remove arriving
// through its own front door.
//
// The remedy is to write the annotation beside the type. That works: the owning
// package generates the codec and publishes it as the methods of
// requirement:json-codec-interface, and a consumer holding the type reaches it
// through those.
func checkDeclarationIsLocal(symbol DiscoverySymbol, name, declaredIn, packagePath string) error {
	if symbol.Usage&UsageJSONMethods == 0 || name == "" {
		return nil
	}
	if declaredIn == "" || packagePath == "" || declaredIn == packagePath {
		return nil
	}
	return fmt.Errorf(
		"generator: %s.%s declares a codec for %s, which %s declares; generation is per package, so write the declaration in %s beside the type and this package will reach it through the generated methods",
		symbol.PackagePath, symbol.Name, name, declaredIn, declaredIn)
}

func discoverySymbolMatches(obj types.Object, symbol DiscoverySymbol) bool {
	fn, ok := obj.(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != symbol.PackagePath || fn.Name() != symbol.Name {
		return false
	}
	signature, ok := fn.Type().(*types.Signature)
	if !ok {
		return false
	}
	if symbol.ReceiverType == "" {
		return signature.Recv() == nil
	}
	if signature.Recv() == nil {
		return false
	}
	named, ok := unaliasPtr(signature.Recv().Type()).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == symbol.ReceiverPackagePath && named.Obj().Name() == symbol.ReceiverType
}

func instantiatedTypeNameAt(info *types.Info, fun ast.Expr, index int) string {
	return namedTypeName(instantiatedTypeArgAt(info, fun, index))
}

// instantiatedTypeArgAt returns the type argument inferred for an instantiated
// generic call, for the calls that spell no explicit type argument.
func instantiatedTypeArgAt(info *types.Info, fun ast.Expr, index int) types.Type {
	for {
		switch e := fun.(type) {
		case *ast.ParenExpr:
			fun = e.X
		case *ast.IndexExpr:
			fun = e.X
		case *ast.IndexListExpr:
			fun = e.X
		case *ast.SelectorExpr:
			if inst, ok := info.Instances[e.Sel]; ok && inst.TypeArgs.Len() > index {
				return inst.TypeArgs.At(index)
			}
			return nil
		case *ast.Ident:
			if inst, ok := info.Instances[e]; ok && inst.TypeArgs.Len() > index {
				return inst.TypeArgs.At(index)
			}
			return nil
		default:
			return nil
		}
	}
}

// argumentTypeName is namedTypeName through one slice or array, so a call that
// takes a batch of values discovers the element type. A scalar argument behaves
// exactly as before.
func argumentTypeName(t types.Type) string {
	if name := namedTypeName(t); name != "" {
		return name
	}
	switch collection := types.Unalias(t).(type) {
	case *types.Slice:
		return namedTypeName(collection.Elem())
	case *types.Array:
		return namedTypeName(collection.Elem())
	}
	return ""
}

func namedTypeName(t types.Type) string {
	name, _ := namedTypeIdentity(t)
	return name
}

// namedTypeIdentity is namedTypeName plus the package the type is declared in,
// which is what tells a declaration naming this package's type from one naming
// somebody else's.
func namedTypeIdentity(t types.Type) (name, pkgPath string) {
	n, ok := unaliasPtr(t).(*types.Named)
	if !ok || n.Obj() == nil {
		return "", ""
	}
	if pkg := n.Obj().Pkg(); pkg != nil {
		pkgPath = pkg.Path()
	}
	return n.Obj().Name(), pkgPath
}

// unaliasPtr resolves type aliases and strips one pointer indirection. Since
// Go 1.24 the go/types default is gotypesalias=1, so an alias arrives as
// *types.Alias and passes no *types.Named assertion on its own; every named
// type test here goes through this helper so an alias behaves as the type it
// names. A defined type stays itself: only aliases are transparent.
func unaliasPtr(t types.Type) types.Type {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	return t
}

// checkUnmappable reports a struct the walk could not map, but only once it is
// clear that something needs it mapped.
//
// A package may hold a struct no mapping path touches: a message type carrying
// its own hand-written codec, a value passed to a driver, a plain record.
// Refusing the whole run for a field kind that would never have been emitted
// made those packages ungeneratable for a reason that never applied to them.
//
// A struct is needed when a configured call named it, when a struct that is
// itself used holds it as a field, or when the run was asked to generate
// everything. In each of those cases the emitted code would have named a
// function this package never defined, inside a file headed DO NOT EDIT, which
// is the failure a diagnostic exists to replace.
func checkUnmappable(plan *PackagePlan, discovered map[string]Usage, unmappable map[string]error, generateAll bool) error {
	if len(unmappable) == 0 {
		return nil
	}
	// Deterministic, so a package with two such structs reports the same one
	// every run rather than whichever the map yielded first.
	names := make([]string, 0, len(unmappable))
	for name := range unmappable {
		names = append(names, name)
	}
	sort.Strings(names)

	if generateAll {
		return unmappable[names[0]]
	}
	needed := map[string]bool{}
	for name, usage := range discovered {
		if usage&usageEmittedByMapping != 0 {
			needed[name] = true
		}
	}
	// One pass is enough: a chain reaching an unmappable struct through another
	// unmappable one cannot exist, because the middle struct is not in the plan
	// to be walked. The struct that does hold the reference is in the plan, and
	// it is the one whose diagnostic the author needs.
	for _, tp := range plan.Types {
		if discovered[tp.Name]&usageEmittedByMapping == 0 {
			continue
		}
		for _, f := range tp.Fields {
			if f.TypeName != "" {
				needed[f.TypeName] = true
			}
		}
	}
	for _, name := range names {
		if needed[name] {
			return unmappable[name]
		}
	}
	return nil
}

func propagateNestedUsage(plans []TypePlan) {
	index := make(map[string]int, len(plans))
	for i := range plans {
		index[plans[i].Name] = i
	}
	changed := true
	for changed {
		changed = false
		for i := range plans {
			u := plans[i].Usage
			var nested Usage
			if u&(UsageBind|UsageDecodeJSON|UsageBindObject) != 0 {
				nested |= UsageDecodeJSON
			}
			if u&(UsageWrite|UsageEncodeJSON) != 0 {
				nested |= UsageEncodeJSON
			}
			if u&UsageScanRows != 0 {
				nested |= UsageScanRows
			}
			// A CBOR codec reaches its nested structs in the same shape and the
			// same direction. The direction matters: an encode-only root on a
			// wasm client would otherwise carry a decoder for every struct
			// below it, which is the code size the narrowing exists to avoid.
			nested |= u & UsageCBOR
			for _, f := range plans[i].Fields {
				if f.TypeName == "" {
					continue
				}
				j, ok := index[f.TypeName]
				if ok && plans[j].Usage|nested != plans[j].Usage {
					plans[j].Usage |= nested
					changed = true
				}
			}
		}
	}
}

func objectOfCall(info *types.Info, fun ast.Expr) types.Object {
	if info == nil || fun == nil {
		return nil
	}
	for {
		switch e := fun.(type) {
		case *ast.ParenExpr:
			fun = e.X
			continue
		case *ast.IndexExpr:
			fun = e.X
			continue
		case *ast.IndexListExpr:
			fun = e.X
			continue
		case *ast.Ident:
			return info.Uses[e]
		case *ast.SelectorExpr:
			if sel, ok := info.Selections[e]; ok && sel != nil {
				return sel.Obj()
			}
			if e.Sel != nil {
				return info.Uses[e.Sel]
			}
			return nil
		default:
			return nil
		}
	}
}

func genericTypeArgExprs(fun ast.Expr) []ast.Expr {
	switch f := fun.(type) {
	case *ast.IndexExpr:
		return []ast.Expr{f.Index}
	case *ast.IndexListExpr:
		return f.Indices
	default:
		return nil
	}
}

func analyzeStruct(name, doc string, st *ast.StructType, binderNames map[string]bool, foreignCodecs map[string]ForeignCodec, namedKinds map[string]NamedKind) (TypePlan, bool, error) {
	var fields []FieldPlan
	restCount := 0
	for _, f := range st.Fields.List {
		if len(f.Names) == 0 {
			continue // embedded
		}
		for _, id := range f.Names {
			if id == nil || !exported(id.Name) {
				continue
			}
			src, wire := parseFieldTag(id.Name, f.Tag)
			fp, ok, err := analyzeField(id.Name, godoc.Text(f.Doc, f.Comment), f.Type, f.Tag, src, wire, binderNames, foreignCodecs, namedKinds)
			if err != nil {
				return TypePlan{}, false, err
			}
			if !ok {
				continue
			}
			if fp.Kind == "file" {
				switch src {
				case SourceInput, SourcePayload:
					fp.Source = SourcePayload
				default:
					return TypePlan{}, false, fmt.Errorf("field %s: httpbind.File only supports payload/input tags, got %s", id.Name, src)
				}
			}
			if fp.IsRest() {
				fp.Source = SourcePayload
				fp.Wire = "*"
				restCount++
				if restCount > 1 {
					return TypePlan{}, false, fmt.Errorf("field %s: at most one payload:\"*\" rest field allowed", id.Name)
				}
			}
			// Nested composites are JSON-oriented; force payload when tagged input for body nesting.
			if fp.IsComposite() {
				switch fp.Source {
				case SourceInput, SourcePayload:
					// keep; JSON bind uses body
				case SourceQuery:
					// Two composites have a spelling outside a document. A byte
					// sequence binds as base64, and a slice of scalar binds
					// from a repeated key, which is what a URL carries natively
					// and what a checkbox group submits.
					if fp.Kind != KindBytes && !fp.BindsRepeatedFromQuery() {
						return TypePlan{}, false, fmt.Errorf("field %s: nested %s only supports payload/input sources", id.Name, fp.Kind)
					}
				case SourcePath, SourceHeader, SourceCookie:
					// A byte sequence is the one composite with a spelling
					// outside a document, so it binds from a value source as
					// base64. An untagged one stays body-only: a blob's home is
					// the body, and reading it off a URL is asked for by name.
					//
					// A repeated key stops here: a path segment carries one
					// value, and a repeated header or cookie is a question
					// about those protocols rather than about arrays.
					if fp.Kind != KindBytes {
						return TypePlan{}, false, fmt.Errorf("field %s: nested %s only supports payload/input sources", id.Name, fp.Kind)
					}
				case SourceMethod:
					return TypePlan{}, false, fmt.Errorf("field %s: nested %s only supports payload/input sources", id.Name, fp.Kind)
				}
			}
			fields = append(fields, fp)
		}
	}
	// A struct with no mappable field still gets a plan. It encodes as {} and
	// decodes by consuming one object, which is a valid codec and the one
	// encoding/json applies; dropping it here left a parent that names the
	// type calling a decoder nothing had written, and the generated file did
	// not compile.
	return TypePlan{Name: name, Doc: doc, Fields: fields}, true, nil
}

func analyzeField(fieldName, doc string, typ ast.Expr, tag *ast.BasicLit, src FieldSource, wire string, binderNames map[string]bool, foreignCodecs map[string]ForeignCodec, namedKinds map[string]NamedKind) (FieldPlan, bool, error) {
	kind, typeName, elemKind, elem, ok, err := fieldTypeKind(typ, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
	if err != nil {
		return FieldPlan{}, false, err
	}
	if !ok {
		return FieldPlan{}, false, nil
	}
	jsonName := wire
	if jsonName == "" || jsonName == "*" {
		jsonName = lowerFirst(fieldName)
	}
	jsonSkip, jsonTagName, omitEmpty, omitZero, err := parseJSONTag(tagValue(tag, "json"))
	if err != nil {
		return FieldPlan{}, false, fmt.Errorf("field %s: %w", fieldName, err)
	}
	if kind == KindForeign && (omitEmpty || omitZero) {
		// Both options ask this module whether the value is empty, and a type
		// carrying its own codec is one whose shape this module never read. It
		// is refused rather than treated as never-empty, because silently
		// writing a member the author asked to omit is the failure they would
		// find last.
		option := "omitempty"
		if omitZero {
			option = "omitzero"
		}
		return FieldPlan{}, false, fmt.Errorf("field %s: %s is not available on %s, whose type carries its own JSON codec and whose emptiness this generator cannot judge", fieldName, option, typeName)
	}
	if kind == KindArray && elemKind == KindStruct && omitZero {
		// omitzero compares the field against its type's zero value, and a Go
		// array is comparable only when its element is. A struct element here
		// may hold a slice or a map, so the comparison would be a compile error
		// in the generated file rather than a wrong answer -- refused with the
		// reason instead, as a foreign field's omitzero already is.
		return FieldPlan{}, false, fmt.Errorf("field %s: omitzero is not available on an array of %s, because a Go array is comparable only when its element type is", fieldName, typeName)
	}
	if jsonTagName != "" {
		jsonName = jsonTagName
	}
	checkRaw := tagValue(tag, "check")
	check, err := ParseCheckTag(checkRaw, kind)
	if err != nil {
		return FieldPlan{}, false, fmt.Errorf("field %s: %w", fieldName, err)
	}
	var enum EnumRule
	if enumRaw, ok := tagLookup(tag, "enum"); ok {
		enum, err = ParseEnumTag(enumRaw, kind)
		if err != nil {
			return FieldPlan{}, false, fmt.Errorf("field %s: %w", fieldName, err)
		}
	}
	// Looked up rather than read, so that default:"" is an empty-string default
	// and not the same thing as carrying no default tag at all.
	var def DefaultRule
	if defRaw, ok := tagLookup(tag, "default"); ok {
		def, err = ParseDefaultTag(defRaw, kind)
		if err != nil {
			return FieldPlan{}, false, fmt.Errorf("field %s: %w", fieldName, err)
		}
	}
	shape := shapePlan(kind, typeName, elemKind, elem, typ)
	elemNamed, typeName, arrayLen := shape.ElemNamed, shape.TypeName, shape.ArrayLen
	return FieldPlan{
		Name:      fieldName,
		Wire:      wire,
		Source:    src,
		Kind:      kind,
		JSON:      jsonName,
		JSONSkip:  jsonSkip,
		OmitEmpty: omitEmpty,
		OmitZero:  omitZero,
		Check:     check,
		Enum:      enum,
		Default:   def,
		TypeName:  typeName,
		Elem:      elem,
		Named:     namedScalarType(kind, typeName),
		Foreign:   foreignCodecs[typeName],
		ElemKind:  elemKind,
		ElemNamed: elemNamed,
		ArrayLen:  arrayLen,
		DB:        dbColumn(fieldName, tag),
		GroupKey:  tagPresent(tag, "groupkey"),
		Doc:       doc,
	}, true, nil
}

// parseJSONTag splits a json tag into the parts the codec acts on. The name and
// the option list follow encoding/json, including its one piece of punctuation
// trivia: a bare "-" excludes the field, while "-," names it "-".
//
// Only omitempty and omitzero are recognised as options; an unknown one is an
// error rather than a tag that silently does nothing, since a misspelled option
// looks exactly like a working one until someone diffs the output.
func parseJSONTag(raw string) (skip bool, name string, omitEmpty, omitZero bool, err error) {
	if raw == "" {
		return false, "", false, false, nil
	}
	if raw == "-" {
		return true, "", false, false, nil
	}
	parts := strings.Split(raw, ",")
	for _, opt := range parts[1:] {
		switch opt {
		case "omitempty":
			omitEmpty = true
		case "omitzero":
			omitZero = true
		case "":
			// A trailing or doubled comma carries no option.
		default:
			return false, "", false, false, fmt.Errorf("unknown json tag option %q", opt)
		}
	}
	return false, parts[0], omitEmpty, omitZero, nil
}

func dbColumn(fieldName string, tag *ast.BasicLit) string {
	if v := tagValue(tag, "db"); v != "" {
		return strings.Split(v, ",")[0]
	}
	var b strings.Builder
	for i, r := range fieldName {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func tagPresent(tag *ast.BasicLit, key string) bool {
	if tag == nil {
		return false
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return false
	}
	_, ok := reflect.StructTag(raw).Lookup(key)
	return ok
}

// namedScalarType reports the declared type of a field whose kind came from
// that type's underlying kind. A field written as a predeclared type, or one
// whose kind is composite, has none.
func namedScalarType(kind, typeName string) string {
	if typeName == "" || !isScalarKind(kind) {
		return ""
	}
	return typeName
}

// predeclaredAliasKind resolves the two predeclared alias spellings to the kind
// names the emitters switch on.
//
// This arm dispatches on the identifier as written, and byte and rune are not
// spellings go/types resolves for it: they are alternative names for the same
// *types.Basic rather than the *types.Alias node
// requirement:alias-transparent-type-analysis handles, so nothing upstream ever
// rewrote them. A field declared as byte therefore fell past every scalar name,
// reached the named-type lookup, matched no *types.Named, and was refused --
// while a named type over byte was accepted, because that path reads
// Underlying() and gets uint8.
//
// No conversion follows from this. The Go spec makes byte and uint8 the same
// type, and rune and int32 the same type, so the resolved name describes the
// field exactly and generated code assigns across it without a cast.
func predeclaredAliasKind(name string) string {
	switch name {
	case "byte":
		return "uint8"
	case "rune":
		return "int32"
	}
	return name
}

func isScalarKind(kind string) bool {
	switch kind {
	case "string", "bool", "float64":
		return true
	}
	_, _, ok := intKindBits(kind)
	return ok
}

// intKindBits reports the width and signedness of an integer field kind.
//
// The kind string is the Go type name, as it already is for int, int64 and
// float64, so a diagnostic quotes the width the author declared rather than a
// family name they never wrote. bits is 0 for the two platform-width kinds,
// which are 64 on a host and 32 under wasm; both are admitted, since int has
// always been, and refusing uint alone would be an inconsistency rather than a
// protection.
func intKindBits(kind string) (bits int, unsigned, ok bool) {
	switch kind {
	case "int":
		return 0, false, true
	case "int8":
		return 8, false, true
	case "int16":
		return 16, false, true
	case "int32":
		return 32, false, true
	case "int64":
		return 64, false, true
	case "uint":
		return 0, true, true
	case "uint8":
		return 8, true, true
	case "uint16":
		return 16, true, true
	case "uint32":
		return 32, true, true
	case "uint64":
		return 64, true, true
	}
	return 0, false, false
}

// isSizedIntKind reports an integer kind that int and int64 do not already
// cover, which is the set every emitter reaches through a new arm rather than
// through the one it has.
func isSizedIntKind(kind string) bool {
	if kind == "int" || kind == "int64" {
		return false
	}
	_, _, ok := intKindBits(kind)
	return ok
}

// intKindBounds returns the decimal bounds of a narrow integer kind, as
// literals the emitter writes into a range check. A 64-bit or platform-width
// kind needs none: the parse itself is what refuses an out-of-range value.
func intKindBounds(kind string) (lo, hi string, needed bool) {
	bits, unsigned, ok := intKindBits(kind)
	if !ok || bits == 0 || bits == 64 {
		return "", "", false
	}
	if unsigned {
		return "0", strconv.FormatUint(uint64(1)<<bits-1, 10), true
	}
	half := int64(1) << (bits - 1)
	return strconv.FormatInt(-half, 10), strconv.FormatInt(half-1, 10), true
}

func exported(name string) bool {
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}

// fieldTypeKind resolves a field's bind kind.
// shapePlan settles the parts of a plan that depend on how the kind was
// reached: a collection of a named scalar carries the element's declared name
// where a collection of structs carries the struct's, so the two are moved
// apart and TypeName keeps meaning "a struct this plan holds"; and a fixed
// length is read off the node that carried it, spelled as the source did.
func shapePlan(kind, typeName, elemKind string, elem *FieldPlan, expr ast.Expr) FieldPlan {
	var elemNamed string
	if typeName != "" && isScalarKind(elemKind) {
		elemNamed, typeName = typeName, ""
	}
	var arrayLen string
	if kind == KindArray || kind == KindBytes {
		if at, ok := expr.(*ast.ArrayType); ok && at.Len != nil {
			arrayLen = types.ExprString(at.Len)
		}
	}
	return FieldPlan{Kind: kind, TypeName: typeName, ElemKind: elemKind, ElemNamed: elemNamed, ArrayLen: arrayLen, Elem: elem, Named: namedScalarType(kind, typeName)}
}

// elementPlan plans the element of a collection, or the pointee of a
// pointer, that is itself a collection or a pointer, so a [][]T or a []*T
// carries the shape of what is inside it.
func elementPlan(expr ast.Expr, binderNames map[string]bool, foreignCodecs map[string]ForeignCodec, namedKinds map[string]NamedKind, src FieldSource, wire, fieldName string) (*FieldPlan, error) {
	kind, typeName, elemKind, elem, ok, err := fieldTypeKind(expr, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("field %s: this generator cannot map %s", fieldName, types.ExprString(expr))
	}
	p := shapePlan(kind, typeName, elemKind, elem, expr)
	return &p, nil
}

// composite reports the kinds whose element needs a plan of its own.
func composite(kind string) bool {
	return kind == KindSlice || kind == KindArray || kind == KindMap || kind == KindPtr || kind == KindBytes
}

func fieldTypeKind(expr ast.Expr, binderNames map[string]bool, foreignCodecs map[string]ForeignCodec, namedKinds map[string]NamedKind, src FieldSource, wire, fieldName string) (kind, typeName, elemKind string, elem *FieldPlan, ok bool, err error) {
	if restKind, isRest := mapRestKind(expr); isRest {
		if wire != "*" {
			if restKind == KindRestAny {
				// Without payload:"*" a map[string]any is an ordinary map
				// field whose values happen to be arbitrary, and the map arm
				// below plans it as one. It used to be dropped here in
				// silence, as an any field was.
				goto ordinary
			}
			return "", "", "", nil, false, nil
		}
		if src != SourcePayload {
			return "", "", "", nil, false, fmt.Errorf("field %s: rest map requires payload:\"*\", got %s:%q", fieldName, src, wire)
		}
		return restKind, "", "", nil, true, nil
	}
	if wire == "*" {
		return "", "", "", nil, false, fmt.Errorf("field %s: payload:\"*\" requires map[string]any or map[string]json.RawMessage", fieldName)
	}

ordinary:
	switch t := expr.(type) {
	case *ast.Ident:
		// string, bool, float64 and every fixed-width integer; the widths were
		// added by requirement:sized-integer-field-kinds and a field kind is
		// still spelled as the Go type name. byte and rune arrive as the width
		// they are aliases for, which is what makes them ordinary fields here.
		if name := predeclaredAliasKind(t.Name); isScalarKind(name) {
			return name, "", "", nil, true, nil
		}
		switch t.Name {
		case "any":
			return KindAny, "", "", nil, true, nil
		case "error":
			// There is no document shape for an error value, so the field is
			// refused by name rather than dropped in silence.
			return "", "", "", nil, false, fmt.Errorf(
				"field %s: an error value has no JSON form; declare the field as a supported type or mark it json:\"-\"",
				fieldName)
		default:
			if t.Name == "" {
				break
			}
			// A same-package identifier used to become a nested struct by
			// default, which is right only when it is one. A named scalar took
			// that path too and had a codec named for it that nothing emitted,
			// because only struct declarations enter the plan.
			named, resolved := namedKinds[t.Name]
			if !resolved {
				// No type information, which is the analysis running without a
				// loaded package. The old assumption is all there is, and it is
				// right for the ordinary case.
				return KindStruct, t.Name, "", nil, true, nil
			}
			if named.ForeignPackage != "" {
				// t.Name is an alias reaching into another package, which this
				// generator cannot plan for any more than it could plan for
				// the same foreign type spelled out with a package qualifier.
				return "", "", "", nil, false, fmt.Errorf(
					"field %s: %s is declared in %s, across a package boundary this generator cannot reach; declare the field as a supported type, or give %s its own JSON codec",
					fieldName, t.Name, named.ForeignPackage, t.Name)
			}
			switch named.Kind {
			case KindStruct:
				// named.Declared is the struct's own declared name. It is
				// t.Name for a field written with the struct type directly,
				// and something else for one reached through an alias -- using
				// the wrong one here would plan a struct nothing declares, and
				// the emitted file would call a decode<Name>JSON that nothing
				// defines.
				return KindStruct, named.Declared, "", nil, true, nil
			case "":
				// A predeclared type is its own underlying type, so saying so
				// twice reads as a bug in the message rather than as a fact
				// about the field.
				if named.Underlying == "" || named.Underlying == t.Name {
					return "", "", "", nil, false, fmt.Errorf(
						"field %s: this generator cannot map %s; declare the field as a supported type, or give %s its own JSON codec",
						fieldName, t.Name, t.Name)
				}
				return "", "", "", nil, false, fmt.Errorf(
					"field %s: type %s is %s underneath, which this generator cannot map; declare the field as a supported type, or give %s its own JSON codec",
					fieldName, t.Name, named.Underlying, t.Name)
			default:
				// A named scalar binds and encodes as what it is underneath,
				// which is what encoding/json does with one. named.Declared
				// carries the declared name generated code converts across in
				// both directions -- empty for an alias of the predeclared
				// type itself, which is what makes such a field generate with
				// no conversion at all, identical to declaring it with the
				// predeclared type directly.
				return named.Kind, named.Declared, "", nil, true, nil
			}
		}
	case *ast.InterfaceType:
		// interface{} is the older spelling of any, and the field is the same
		// arbitrary value. An interface with methods is not a document shape.
		if t.Methods == nil || len(t.Methods.List) == 0 {
			return KindAny, "", "", nil, true, nil
		}
	case *ast.SelectorExpr:
		if t.Sel != nil {
			if pkg, ok := t.X.(*ast.Ident); ok {
				qualified := pkg.Name + "." + t.Sel.Name
				if binderNames[qualified] {
					return "file", "", "", nil, true, nil
				}
				// A type from another package is otherwise unwalkable here, so
				// it enters the plan only when it carries its own codec. One
				// half is enough to enter: which halves this field needs
				// follows from its parent's usage, which nothing knows yet.
				if foreignCodecs[qualified].Any() {
					return KindForeign, qualified, "", nil, true, nil
				}
				// A foreign type carrying no codec stays out of the plan, as
				// it always has: the file may hold fields of types this
				// generator was never asked to reach.
				return "", "", "", nil, false, nil
			}
		}
	case *ast.ArrayType:
		// []T and [N]T are the same node, and only Len tells them apart. They
		// were read as one kind before, so a fixed-length field was planned as
		// a slice and its generated decoder assigned a []T to it -- a compile
		// error inside a file headed DO NOT EDIT.
		kind := KindSlice
		if t.Len != nil {
			kind = KindArray
		}
		ek, et, _, _, eok, eerr := fieldTypeKind(t.Elt, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
		if eerr != nil {
			return "", "", "", nil, false, eerr
		}
		if !eok {
			return "", "", "", nil, false, nil
		}
		if composite(ek) {
			// A collection of collections, or of pointers: the element gets
			// a plan of its own, and the struct it reaches, if any, is named
			// here so usage propagation and the emitted-set check still find
			// it.
			inner, err := elementPlan(t.Elt, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
			if err != nil {
				return "", "", "", nil, false, err
			}
			return kind, inner.StructTypeName(), ek, inner, true, nil
		}
		switch {
		case ek == "uint8" && et == "":
			// A byte sequence, whatever it was spelled as. []byte and []uint8
			// are one type, so they get one wire form, and it is the base64
			// string encoding/json writes rather than the list of numbers the
			// element kind would otherwise produce. A named element is not that
			// type, so []Mark over byte stays a list of numbers.
			return KindBytes, "", ek, nil, true, nil
		case isScalarKind(ek):
			// et is the element's declared name when it has one. It used to be
			// a refusal: the bulk decoders answer a concrete []int that Go will
			// not assign to a slice of the named type, and converting meant a
			// loop per element kind. The emitted element-reader closure is that
			// loop written once as a shape, so the cost is one already paid.
			return kind, et, ek, nil, true, nil
		case ek == KindStruct:
			return kind, et, KindStruct, nil, true, nil
		case ek == KindAny:
			return kind, "", KindAny, nil, true, nil
		default:
			return "", "", "", nil, false, fmt.Errorf("field %s: this generator cannot map an array of %s", fieldName, types.ExprString(t.Elt))
		}
	case *ast.StarExpr:
		// A pointer is null or its pointee. The pointee is planned as an
		// element, so a *Node inside Node, the shape every tree has, is
		// reached through the same struct plan the value form would be.
		inner, err := elementPlan(t.X, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
		if err != nil {
			return "", "", "", nil, false, err
		}
		if inner.Kind == "file" || inner.Kind == KindForeign || inner.IsRest() {
			return "", "", "", nil, false, fmt.Errorf("field %s: this generator cannot map a pointer to %s", fieldName, types.ExprString(t.X))
		}
		return KindPtr, inner.StructTypeName(), inner.Kind, inner, true, nil
	case *ast.MapType:
		key, ok := t.Key.(*ast.Ident)
		if !ok || key.Name != "string" {
			return "", "", "", nil, false, fmt.Errorf("field %s: a map is mapped with a string key only, not %s", fieldName, types.ExprString(t.Key))
		}
		ek, et, _, _, eok, eerr := fieldTypeKind(t.Value, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
		if eerr != nil {
			return "", "", "", nil, false, eerr
		}
		if !eok {
			return "", "", "", nil, false, nil
		}
		if composite(ek) {
			inner, err := elementPlan(t.Value, binderNames, foreignCodecs, namedKinds, src, wire, fieldName)
			if err != nil {
				return "", "", "", nil, false, err
			}
			return KindMap, inner.StructTypeName(), ek, inner, true, nil
		}
		switch {
		case isScalarKind(ek):
			return KindMap, et, ek, nil, true, nil
		case ek == KindStruct:
			return KindMap, et, KindStruct, nil, true, nil
		case ek == KindAny:
			return KindMap, "", KindAny, nil, true, nil
		default:
			return "", "", "", nil, false, fmt.Errorf("field %s: this generator cannot map a map of %s", fieldName, types.ExprString(t.Value))
		}
	}
	// A shape nothing above recognises -- a channel, a function, an
	// interface with methods -- is refused by name rather than dropped, so a
	// member the author declared never vanishes from the document in silence.
	return "", "", "", nil, false, fmt.Errorf("field %s: this generator cannot map %s", fieldName, types.ExprString(expr))
}

func mapRestKind(expr ast.Expr) (string, bool) {
	mt, ok := expr.(*ast.MapType)
	if !ok {
		return "", false
	}
	key, ok := mt.Key.(*ast.Ident)
	if !ok || key.Name != "string" {
		return "", false
	}
	switch v := mt.Value.(type) {
	case *ast.Ident:
		if v.Name == "any" {
			return KindRestAny, true
		}
	case *ast.InterfaceType:
		if v.Methods == nil || len(v.Methods.List) == 0 {
			return KindRestAny, true
		}
	case *ast.SelectorExpr:
		if v.Sel != nil && v.Sel.Name == "RawMessage" {
			if pkg, ok := v.X.(*ast.Ident); ok && pkg.Name == "json" {
				return KindRestRaw, true
			}
		}
	}
	return "", false
}

func parseFieldTag(fieldName string, tag *ast.BasicLit) (FieldSource, string) {
	defaultWire := lowerFirst(fieldName)
	if tag == nil {
		return SourceInput, defaultWire
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return SourceInput, defaultWire
	}
	for _, src := range []FieldSource{SourceInput, SourceQuery, SourcePayload, SourcePath, SourceHeader, SourceCookie, SourceMethod} {
		if v := lookupTag(raw, string(src)); v != "" {
			if v == "-" {
				continue
			}
			return src, v
		}
	}
	return SourceInput, defaultWire
}

func tagValue(tag *ast.BasicLit, key string) string {
	if tag == nil {
		return ""
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return ""
	}
	return lookupTag(raw, key)
}

// tagLookup reports the value of key and whether the tag carried it at all,
// which tagValue cannot express for tags whose empty value is meaningful.
// The tag readers go through reflect.StructTag, which is the grammar the
// runtime applies: a quoted value may hold spaces, so json:"Box Drawing" is
// one name. Splitting on whitespace read it as two, and the second half was
// a duplicate case in the generated switch.
func tagLookup(tag *ast.BasicLit, key string) (string, bool) {
	if tag == nil {
		return "", false
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return "", false
	}
	return reflect.StructTag(raw).Lookup(key)
}

func lookupTag(raw, key string) string {
	return reflect.StructTag(raw).Get(key)
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[size:]
}
