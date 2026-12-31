package htmlbind

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/shibukawa/tinybind-go/templates/internal/syntax"
)

// LoadDecl is one module-level `load name = alias.Func(field: expr, ...)`.
type LoadDecl = syntax.LoadDecl

// LoadArg is one named argument of a load.
type LoadArg = syntax.LoadArg

// LoadResolver answers the Go signature of the function a load calls.
//
// This module reads no Go, so whoever compiles a template that declares a load
// has to supply one. It is called once per load declaration with the import
// path the template's alias names and the exported function name. An error is
// reported at the load, so it should say what is wrong with the function rather
// than where it is.
type LoadResolver func(importPath, function string) (LoadFunc, error)

// TypeResolver answers the Go type an imported template type names.
//
// A template may name a struct of a package it imports — users.Point after
// import "example.com/app/resources/users" — anywhere a type goes: an
// external's parameters or result, a component parameter, a record field. A
// load's result is described by its LoadResolver, but a type nothing loads,
// such as what an external live yields, has no callee to be read through, so it
// is asked for by name. It is called with the import path the alias names and
// the type's name, and answers the type and every named struct it reaches,
// keyed by [GoType.Key], exactly as [LoadFunc] does. An error is reported at the
// type reference.
type TypeResolver func(importPath, name string) (GoType, map[string]GoStruct, error)

// LoadFunc describes a load's callee, which must have the shape
// func(context.Context, In) (Out, error) with In a named struct.
type LoadFunc struct {
	// Input is In, which must be a named struct.
	Input GoType
	// Output is Out.
	Output GoType
	// Structs holds every named struct Input and Output reach, keyed by
	// [GoType.Key]. A struct reaching itself is described once.
	Structs map[string]GoStruct
}

// GoKind classifies a Go type by what a template can do with it.
type GoKind string

const (
	GoKindString GoKind = "string"
	GoKindBool   GoKind = "bool"
	GoKindInt    GoKind = "int"
	GoKindFloat  GoKind = "float64"
	GoKindTime   GoKind = "time.Time"
	GoKindURL    GoKind = "url.URL"
	GoKindBytes  GoKind = "[]byte"
	GoKindStruct GoKind = "struct"
	GoKindSlice  GoKind = "slice"
	// GoKindPointer is a pointer, which a template reads as an optional value.
	GoKindPointer GoKind = "pointer"
	// GoKindUnsupported is any other type. A field of one is invisible to the
	// template, and an input field of one cannot be set.
	GoKindUnsupported GoKind = "unsupported"
)

// GoType is one Go type as a template sees it.
type GoType struct {
	Kind GoKind
	// Package and Name identify a named struct. Args are the type arguments of
	// an instantiated generic one.
	Package string
	Name    string
	Args    []GoType
	// Elem is the element of a slice or pointer.
	Elem *GoType
	// Spelling is how Go writes an unsupported type, for the diagnostic that
	// names it.
	Spelling string
}

// Key is the identity of a named struct within [LoadFunc.Structs].
func (t GoType) Key() string {
	key := t.Package + "." + t.Name
	if len(t.Args) > 0 {
		parts := make([]string, len(t.Args))
		for i, arg := range t.Args {
			parts[i] = arg.describe()
		}
		key += "[" + strings.Join(parts, ",") + "]"
	}
	return key
}

// describe is a readable, unique rendering of any type, used for keys and for
// diagnostics.
func (t GoType) describe() string {
	switch t.Kind {
	case GoKindStruct:
		return t.Key()
	case GoKindSlice:
		if t.Elem != nil {
			return "[]" + t.Elem.describe()
		}
	case GoKindPointer:
		if t.Elem != nil {
			return "*" + t.Elem.describe()
		}
	case GoKindUnsupported:
		return t.Spelling
	}
	return string(t.Kind)
}

// GoStruct is the exported, non-embedded fields of one named struct.
type GoStruct struct {
	Fields []GoField
}

// GoField is one struct field. Input is the name a load argument sets it by,
// which the resolver decides; the bundled one uses the wire name BindObject
// gives the field. An empty Input is a field no argument can set.
//
// Tag is the field's struct tag. A load reads the check and enum rules of its
// input's fields from it and enforces them before calling, as BindObject does;
// the default and source tags are not read.
type GoField struct {
	Name  string
	Input string
	Type  GoType
	Tag   string
}

// LoadRef is one load a template module declares, reported so a framework can
// say what a page reads.
type LoadRef struct {
	// Name is the binding the template reads, such as user.
	Name string
	// ImportPath is the package the callee belongs to, and Function its name.
	ImportPath string
	Function   string
	// Optional is true for a load declared as possibly absent, `load name? = ...`.
	Optional bool
	Pos      Position
}

// LoadRefs parses a template module and returns the loads it declares, in
// source order. It needs no resolver, because it reports what the template
// wrote rather than what it means.
func LoadRefs(filename string, source []byte) ([]LoadRef, error) {
	module, err := Parse(filename, source)
	if err != nil {
		return nil, err
	}
	var refs []LoadRef
	for _, declaration := range module.Declarations {
		decl, ok := declaration.(*LoadDecl)
		if !ok {
			continue
		}
		importPath, _ := importPathFor(module, decl.Package)
		refs = append(refs, LoadRef{Name: decl.Name, ImportPath: importPath, Function: decl.Function, Optional: decl.Optional, Pos: decl.Pos})
	}
	return refs, nil
}

// importPathFor answers the import an alias names in module.
func importPathFor(module *Module, alias string) (string, bool) {
	for _, imported := range module.Imports {
		name := imported.Alias
		if name == "" {
			name = path.Base(imported.Path)
		}
		if name == alias {
			return imported.Path, true
		}
	}
	return "", false
}

// loadInfo is one analyzed load.
type loadInfo struct {
	decl       *LoadDecl
	importPath string
	// result is what reading the name yields. An optional load's is optional.
	result valueType
	// pointer marks a callee whose result is already a pointer, which an
	// optional load reads as the same optional value rather than wrapping again.
	pointer bool
	// input is the Go spelling of In, and inputFields its settable fields by
	// argument name.
	input       string
	inputFields map[string]inputField
	inputOrder  []string
	// argTypes are the argument types, fixed by the first entry component that
	// types them; every later one has to agree.
	argTypes  []valueType
	typedBy   string
	read      bool
	fieldName string
}

// inputField is one field of a load's input struct.
type inputField struct {
	goName string
	goKind GoKind
	t      valueType
	// check is what the field's check and enum tags require.
	check inputCheck
	// reason is set for a field whose Go type no template value can supply.
	reason string
}

// callee is the qualified name a diagnostic and the runtime identity use.
func (l *loadInfo) callee() string { return l.importPath + "." + l.decl.Function }

// hiddenField is the generated parameter field carrying a load into a component
// that does not call it. It begins with a lowercase letter, so no declared
// parameter, whose field is always capitalized, can collide with it.
func hiddenLoadField(name string) string { return "tinybindLoad" + goPublicName(name) }

// loadPathKey is the emit scope key holding the path to a load's Loaded value,
// as opposed to the path its name reads, which is that value's Value field. It
// cannot collide with a template identifier.
func loadPathKey(name string) string { return "load:" + name }

// errNoLoadResolver is reported against a load when nothing can answer it.
var errNoLoadResolver = errors.New("no load resolver is configured, so the callee's signature cannot be read; " +
	"set GenerateOptions.LoadResolver, or WithAnalysisLoads for an analysis entry point")

// errNoTypeResolver is reported against an imported type when nothing can
// answer it.
var errNoTypeResolver = errors.New("no type resolver is configured, so the Go type cannot be read; " +
	"set GenerateOptions.TypeResolver, or WithAnalysisTypes for an analysis entry point")

// resolveImportedType registers the record an imported type reference names,
// such as users.Point, through the type resolver. It reports false, and does
// nothing, for a name that is not qualified by one of the template's imports,
// which the caller then reports as unknown.
func (c *compiler) resolveImportedType(ref TypeRef) (bool, error) {
	alias, name, qualified := strings.Cut(ref.Name, ".")
	if !qualified || name == "" || strings.ContainsAny(name, ".[") {
		return false, nil
	}
	importPath, imported := importPathFor(c.module, alias)
	if !imported {
		return false, nil
	}
	if c.typeResolver == nil {
		return true, c.error(ref.Pos, "type "+ref.Name+": "+errNoTypeResolver.Error())
	}
	t, structs, err := c.typeResolver(importPath, name)
	if err != nil {
		return true, c.error(ref.Pos, "type "+ref.Name+": "+err.Error())
	}
	if t.Kind != GoKindStruct {
		return true, c.error(ref.Pos, "type "+ref.Name+" is "+t.describe()+"; only a named struct of an imported package can be named as a template type")
	}
	if len(t.Args) > 0 {
		return true, c.error(ref.Pos, "type "+ref.Name+" is generic, which a template type reference cannot instantiate")
	}
	resolved, reason := c.foreignRef(LoadFunc{Structs: structs}, t)
	if reason != "" {
		return true, c.error(ref.Pos, "type "+ref.Name+" cannot be read by a template ("+reason+")")
	}
	if resolved.Name != ref.Name {
		// Only the generated package's own type is spelled otherwise, bare.
		return true, c.error(ref.Pos, "type "+ref.Name+" belongs to the package being generated; name it "+resolved.Name)
	}
	return true, nil
}

// registerLoads resolves every load declaration. It runs after the template's
// own records are known and before any component parameter is typed, so a
// parameter may name a struct a load returns.
func (c *compiler) registerLoads() error {
	for _, declaration := range c.module.Declarations {
		decl, ok := declaration.(*LoadDecl)
		if !ok {
			continue
		}
		if decl.Name == "outer" {
			return c.error(decl.Pos, "load cannot be named outer; the generated scope reserves that name")
		}
		if _, exists := c.loads[decl.Name]; exists {
			return c.error(decl.Pos, "duplicate load "+decl.Name)
		}
		if _, declared := c.bindings.lookup(decl.Name); declared {
			return c.error(decl.Pos, "load "+decl.Name+" shadows the implicit binding "+decl.Name+
				", which every template already has in scope")
		}
		importPath, ok := importPathFor(c.module, decl.Package)
		if !ok {
			return c.error(decl.CallPos, "load "+decl.Name+" calls "+decl.Package+"."+decl.Function+
				", but no import is named "+decl.Package+"; write import \"path/to/"+decl.Package+"\"")
		}
		if c.loadResolver == nil {
			return c.error(decl.CallPos, "load "+decl.Name+": "+errNoLoadResolver.Error())
		}
		fn, err := c.loadResolver(importPath, decl.Function)
		if err != nil {
			return c.error(decl.CallPos, "load "+decl.Name+" calls "+decl.Package+"."+decl.Function+": "+err.Error())
		}
		info := &loadInfo{decl: decl, importPath: importPath, inputFields: map[string]inputField{}, fieldName: goPublicName(decl.Name)}
		if fn.Input.Kind != GoKindStruct {
			return c.error(decl.CallPos, "load "+decl.Name+": "+decl.Function+" must take a named struct as its input, after the context")
		}
		info.input = c.foreignSpelling(fn.Input)
		structure, ok := fn.Structs[fn.Input.Key()]
		if !ok {
			return c.error(decl.CallPos, "load "+decl.Name+": the resolver did not describe "+fn.Input.Key())
		}
		for _, field := range structure.Fields {
			if field.Input == "" {
				continue
			}
			ref, reason := c.foreignRef(fn, field.Type)
			check, err := readInputCheck(field)
			if err != nil {
				return c.error(decl.CallPos, "load "+decl.Name+": "+fn.Input.Name+"."+field.Name+": "+err.Error())
			}
			entry := inputField{goName: field.Name, goKind: field.Type.Kind, reason: reason, check: check}
			if reason == "" {
				t, err := c.resolveType(ref)
				if err != nil {
					return err
				}
				entry.t = t
			}
			if _, duplicate := info.inputFields[field.Input]; duplicate {
				return c.error(decl.CallPos, "load "+decl.Name+": two fields of "+fn.Input.Name+" are set by "+field.Input)
			}
			info.inputFields[field.Input] = entry
			info.inputOrder = append(info.inputOrder, field.Input)
		}
		ref, reason := c.foreignRef(fn, fn.Output)
		if reason != "" {
			return c.error(decl.CallPos, "load "+decl.Name+": "+decl.Function+" returns "+fn.Output.describe()+
				", which a template cannot read ("+reason+")")
		}
		result, err := c.resolveType(ref)
		if err != nil {
			return err
		}
		info.pointer = fn.Output.Kind == GoKindPointer
		if decl.Optional {
			if result.kind == kindHTML || result.kind == kindBool {
				return c.error(decl.Pos, "load "+decl.Name+"? returns "+result.required().String()+
					", whose absence a template cannot test; return a struct holding it")
			}
			// Absent and a nil result read alike: both are no value.
			result.optional = true
		}
		info.result = result
		// Every argument has to name a field before any component is typed, so
		// a typo is reported at the load even when nothing reads it yet.
		for _, arg := range decl.Args {
			field, ok := info.inputFields[arg.Name]
			if !ok {
				return c.error(arg.Pos, "load "+decl.Name+": "+fn.Input.Name+" has no field set by "+arg.Name+
					"; it takes "+quotedList(info.inputOrder))
			}
			if field.reason != "" {
				return c.error(arg.Pos, "load "+decl.Name+": "+fn.Input.Name+"."+field.goName+" cannot be set from a template ("+field.reason+")")
			}
		}
		if err := c.checkLoadInput(info, fn.Input.Name); err != nil {
			return err
		}
		c.loads[decl.Name] = info
		c.loadOrder = append(c.loadOrder, decl.Name)
	}
	return nil
}

func quotedList(names []string) string {
	if len(names) == 0 {
		return "no fields"
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return strings.Join(quoted, ", ")
}

// foreignRef maps a Go type to the template type reference naming it, or to
// the reason it has none.
//
// A struct becomes a record named by its Go spelling, so goType writes it back
// unchanged and a template may name it in a parameter type. Its fields keep
// their Go names, which is how a template reads them: {user.Name}.
func (c *compiler) foreignRef(fn LoadFunc, t GoType) (TypeRef, string) {
	switch t.Kind {
	case GoKindString:
		return TypeRef{Name: "string"}, ""
	case GoKindBool:
		return TypeRef{Name: "bool"}, ""
	case GoKindInt:
		return TypeRef{Name: "int"}, ""
	case GoKindFloat:
		return TypeRef{Name: "float"}, ""
	case GoKindTime:
		return TypeRef{Name: "datetime"}, ""
	case GoKindURL:
		return TypeRef{Name: "url"}, ""
	case GoKindBytes:
		return TypeRef{Name: "bytes"}, ""
	case GoKindPointer:
		if t.Elem == nil {
			return TypeRef{}, "a pointer to nothing"
		}
		ref, reason := c.foreignRef(fn, *t.Elem)
		if reason != "" {
			return TypeRef{}, reason
		}
		if ref.Optional {
			return TypeRef{}, "a pointer to a pointer"
		}
		ref.Optional = true
		return ref, ""
	case GoKindSlice:
		if t.Elem == nil {
			return TypeRef{}, "a slice of nothing"
		}
		ref, reason := c.foreignRef(fn, *t.Elem)
		if reason != "" {
			return TypeRef{}, reason
		}
		// A template array holds required elements of a non-array type, which
		// is all a TypeRef can say.
		if ref.Optional || ref.Array {
			return TypeRef{}, "a slice of " + t.Elem.describe() + "; an array element can be neither a pointer nor a slice"
		}
		ref.Array = true
		return ref, ""
	case GoKindStruct:
		name := c.foreignSpelling(t)
		if _, registered := c.records[name]; registered {
			return TypeRef{Name: name}, ""
		}
		structure, ok := fn.Structs[t.Key()]
		if !ok {
			return TypeRef{}, "the resolver did not describe " + t.Key()
		}
		// Registered before its fields are walked, so a struct that reaches
		// itself resolves to the record being built rather than recursing.
		record := &TypeDecl{Kind: "template:type", Name: name}
		c.records[name] = record
		c.foreignRecords[name] = true
		for _, field := range structure.Fields {
			ref, reason := c.foreignRef(fn, field.Type)
			if reason != "" {
				c.hiddenFields[name+"."+field.Name] = reason
				continue
			}
			record.Fields = append(record.Fields, Field{Name: field.Name, Type: ref})
		}
		return TypeRef{Name: name}, ""
	case GoKindUnsupported:
		return TypeRef{}, "its Go type is " + t.Spelling + ", which has no template type"
	}
	return TypeRef{}, "its Go type is " + t.describe() + ", which has no template type"
}

// foreignSpelling is how generated Go writes a named struct, which is also the
// record name the template knows it by. A package the template imported keeps
// the alias the template gave it; any other is imported under a name of its own.
func (c *compiler) foreignSpelling(t GoType) string {
	// A type of the generated package itself is spelled bare: importing the
	// package being generated would be an import cycle.
	name := t.Name
	if c.importPath == "" || t.Package != c.importPath {
		name = c.foreignAlias(t.Package) + "." + t.Name
	}
	if len(t.Args) > 0 {
		parts := make([]string, len(t.Args))
		for i, arg := range t.Args {
			parts[i] = c.foreignGoType(arg)
		}
		name += "[" + strings.Join(parts, ", ") + "]"
	}
	return name
}

// foreignGoType writes any Go type, for a type argument.
func (c *compiler) foreignGoType(t GoType) string {
	switch t.Kind {
	case GoKindStruct:
		return c.foreignSpelling(t)
	case GoKindSlice:
		if t.Elem != nil {
			return "[]" + c.foreignGoType(*t.Elem)
		}
	case GoKindPointer:
		if t.Elem != nil {
			return "*" + c.foreignGoType(*t.Elem)
		}
	case GoKindTime:
		c.foreignNeedsTime = true
		return "time.Time"
	case GoKindURL:
		c.foreignNeedsURL = true
		return "url.URL"
	case GoKindUnsupported:
		return t.Spelling
	}
	return string(t.Kind)
}

// reservedImportNames are the package names generated code may already use,
// which a foreign import must not take.
var reservedImportNames = map[string]bool{
	"context": true, "strings": true, "time": true, "url": true,
	"htmlbind": true, "delta": true, "htmlupdate": true,
}

// foreignAlias returns the alias generated code uses for an import path.
func (c *compiler) foreignAlias(importPath string) string {
	for _, imported := range c.module.Imports {
		if imported.Path == importPath {
			if imported.Alias != "" {
				return imported.Alias
			}
			return path.Base(imported.Path)
		}
	}
	if alias, ok := c.foreignImports[importPath]; ok {
		return alias
	}
	base := goIdentifier(pathBase(importPath))
	taken := func(name string) bool {
		if reservedImportNames[name] {
			return true
		}
		if _, ok := importPathFor(c.module, name); ok {
			return true
		}
		for _, alias := range c.foreignImports {
			if alias == name {
				return true
			}
		}
		return false
	}
	alias := base
	for n := 2; taken(alias); n++ {
		alias = base + strconv.Itoa(n)
	}
	c.foreignImports[importPath] = alias
	return alias
}

// recordIdent turns a record name into something that can be part of a Go
// identifier. A template record's name already is one; a foreign record's is a
// qualified, possibly instantiated, Go spelling.
func recordIdent(name string) string {
	var out strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			out.WriteRune(r)
		} else {
			out.WriteRune('_')
		}
	}
	return out.String()
}

// isEntry reports whether a component evaluates its loads itself rather than
// receiving them from its caller. An exported component is bound by Go code
// outside the module, and a reloadable one by a redraw endpoint, so neither has
// a caller in this module that could hand it a value.
func (c *compiler) isEntry(info *componentInfo) bool {
	return info.decl.Exported || info.reloadable
}

// resolveLoadReach computes, for every component, the loads it needs: the ones
// it reads, and the ones every component it calls needs and does not evaluate
// for itself. It then types each load's arguments in every entry component that
// needs it, which is where they are evaluated.
func (c *compiler) resolveLoadReach() error {
	if len(c.loads) == 0 {
		return nil
	}
	var visit func(name string, visiting map[string]bool) map[string]bool
	memo := map[string]map[string]bool{}
	visit = func(name string, visiting map[string]bool) map[string]bool {
		if reach, done := memo[name]; done {
			return reach
		}
		info := c.components[name]
		reach := map[string]bool{}
		if info == nil || visiting[name] {
			return reach
		}
		visiting[name] = true
		for _, load := range info.loadReads {
			reach[load] = true
		}
		for _, callee := range c.calledComponents(info) {
			calleeInfo := c.components[callee]
			if calleeInfo == nil || c.isEntry(calleeInfo) {
				continue
			}
			for load := range visit(callee, visiting) {
				reach[load] = true
			}
		}
		delete(visiting, name)
		memo[name] = reach
		return reach
	}
	for _, declaration := range c.module.Declarations {
		component, ok := declaration.(*TemplateDecl)
		if !ok {
			continue
		}
		info := c.components[component.Name]
		reach := visit(component.Name, map[string]bool{})
		for _, name := range c.loadOrder {
			if reach[name] {
				info.loadReach = append(info.loadReach, name)
			}
		}
	}
	evaluated := map[string]bool{}
	for _, info := range c.components {
		if c.isEntry(info) {
			for _, name := range info.loadReach {
				evaluated[name] = true
			}
		}
	}
	for _, name := range c.loadOrder {
		if !c.loads[name].read {
			return c.error(c.loads[name].decl.Pos, "load "+name+" is never read; it would be called on every render and discarded, so read it or remove it")
		}
		if !evaluated[name] {
			return c.error(c.loads[name].decl.Pos, "load "+name+" is read only by components no exported component renders, so nothing would ever call it")
		}
	}
	for _, declaration := range c.module.Declarations {
		component, ok := declaration.(*TemplateDecl)
		if !ok {
			continue
		}
		info := c.components[component.Name]
		if !c.isEntry(info) {
			continue
		}
		for _, name := range info.loadReach {
			if err := c.typeLoadArgs(info, c.loads[name]); err != nil {
				return err
			}
		}
	}
	return nil
}

// typeLoadArgs types one load's arguments in the parameter scope of the entry
// component that evaluates it. Other loads are not in that scope: the loads of
// one render run together, so none can wait for another.
func (c *compiler) typeLoadArgs(entry *componentInfo, load *loadInfo) error {
	scope := copyScope(entry.params)
	saved := c.current
	c.current = entry
	defer func() { c.current = saved }()
	var types []valueType
	for _, arg := range load.decl.Args {
		var reads error
		walkExpr(arg.Value, func(expr Expr) {
			// The type an expression has depends on the scope it is read in,
			// and each entry is its own scope, so nothing typed for an earlier
			// entry may be read back for this one.
			delete(c.exprTypes, expr)
			identifier, ok := expr.(*IdentifierExpr)
			if !ok || reads != nil {
				return
			}
			if _, other := c.loads[identifier.Name]; other {
				reads = c.error(identifier.Pos, "load "+load.decl.Name+" reads "+identifier.Name+
					", another load; the loads of a render run together, so a load's arguments may read only the component's parameters")
				return
			}
			if _, param := scope[identifier.Name]; !param {
				if _, member := c.enumMembers[identifier.Name]; member {
					return
				}
				if _, declared := c.bindings.lookup(identifier.Name); declared {
					return
				}
				reads = c.error(identifier.Pos, "load "+load.decl.Name+" reads "+identifier.Name+", which "+
					entry.decl.Name+" does not declare; a load's arguments are evaluated in each exported component that reads it, and may read only that component's parameters")
			}
		})
		if reads != nil {
			return reads
		}
		got, err := c.infer(arg.Value, scope)
		if err != nil {
			return err
		}
		want := load.inputFields[arg.Name]
		if !assignable(want.t, got) {
			return c.error(exprPos(arg.Value), fmt.Sprintf("load %s: %s expects %s, got %s", load.decl.Name, arg.Name, want.t, got))
		}
		types = append(types, got)
	}
	if load.typedBy == "" {
		load.argTypes, load.typedBy = types, entry.decl.Name
		return nil
	}
	for i := range types {
		if types[i].String() != load.argTypes[i].String() {
			return c.error(exprPos(load.decl.Args[i].Value), fmt.Sprintf("load %s: %s is %s in %s and %s in %s; every component evaluating a load must give it the same argument types",
				load.decl.Name, load.decl.Args[i].Name, load.argTypes[i], load.typedBy, types[i], entry.decl.Name))
		}
	}
	return nil
}

// recordLoadRead notes that the component being analyzed reads a load.
func (c *compiler) recordLoadRead(name string) {
	load := c.loads[name]
	load.read = true
	if c.current == nil {
		return
	}
	for _, existing := range c.current.loadReads {
		if existing == name {
			return
		}
	}
	c.current.loadReads = append(c.current.loadReads, name)
}

// usesLoads reports whether any component evaluates a load, which is what pulls
// the context import in.
func (c *compiler) usesLoads() bool {
	for _, info := range c.components {
		if c.isEntry(info) && len(info.loadReach) > 0 {
			return true
		}
	}
	return false
}

// loadRefs reports the module's loads for Result.Loads.
func (c *compiler) loadRefs() []LoadRef {
	var refs []LoadRef
	for _, name := range c.loadOrder {
		load := c.loads[name]
		refs = append(refs, LoadRef{Name: name, ImportPath: load.importPath, Function: load.decl.Function, Optional: load.decl.Optional, Pos: load.decl.Pos})
	}
	return refs
}

// foreignImportUses declares a use of each package a foreign record lives in
// that the template did not import itself. Whether generated code spells one of
// that package's types depends on what the template reads, and an unused import
// does not compile.
func (e *goEmitter) foreignImportUses() string {
	if len(e.c.foreignImports) == 0 {
		return ""
	}
	byAlias := map[string]string{}
	names := make([]string, 0, len(e.c.foreignRecords))
	for name := range e.c.foreignRecords {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		alias, _, _ := strings.Cut(name, ".")
		if _, done := byAlias[alias]; !done {
			byAlias[alias] = name
		}
	}
	var out strings.Builder
	for _, importPath := range sortedKeys(e.c.foreignImports) {
		alias := e.c.foreignImports[importPath]
		if record, ok := byAlias[alias]; ok {
			fmt.Fprintf(&out, "var _ *%s\n\n", record)
		}
	}
	return out.String()
}

// emitLoadFunc writes the function an entry component's prologue calls: every
// load the component needs, run together, each through the render's memo.
func (e *goEmitter) emitLoadFunc(component *TemplateDecl, info *componentInfo, funcName, loadsType string, scope *emitScope) error {
	var tasks []string
	for _, name := range info.loadReach {
		load := e.c.loads[name]
		var fields, keys []string
		for _, arg := range load.decl.Args {
			code, err := e.exprCode(arg.Value, scope)
			if err != nil {
				return err
			}
			field := load.inputFields[arg.Name]
			fields = append(fields, field.goName+": "+code)
			// Keyed on the field as the input holds it, so each argument is
			// evaluated once and a null literal is encoded as the absence it
			// became.
			keys = append(keys, "htmlbind.KeyString("+strconv.Quote(arg.Name)+") + "+cacheKeyCall(field.t, "in."+field.goName))
		}
		key := `""`
		if len(keys) > 0 {
			key = strings.Join(keys, " + ")
		}
		// An optional load's closure returns the callee's own result; the
		// runtime adds the pointer that carries absence, unless the result is
		// one already.
		function, result := "Load", goType(load.result)
		if load.decl.Optional {
			function = "LoadOptional"
			if load.pointer {
				function = "LoadOptionalPointer"
			} else {
				result = goType(load.result.required())
			}
		}
		call := fmt.Sprintf("value.%s, err = htmlbind.%s(ctx, %s, %s, %s, func(ctx context.Context) (%s, error) {\n\treturn %s.%s(ctx, in)\n})",
			load.fieldName, function, strconv.Quote(name), strconv.Quote(load.callee()), key, result,
			load.decl.Package, load.decl.Function)
		// The input is checked as BindObject checks it, before the callee or
		// the load hook sees it.
		if checks := e.loadInputChecks(load); checks != "" {
			call = fmt.Sprintf("var invalid []htmlbind.FieldError\n%sif err = htmlbind.InvalidLoadInput(%s, %s, invalid); err == nil {\n%s\n}",
				checks, strconv.Quote(name), strconv.Quote(load.callee()), indentBlock(call, "\t"))
		}
		tasks = append(tasks, fmt.Sprintf("in := %s{%s}\n%s", load.input, strings.Join(fields, ", "), call))
	}
	params := e.c.paramsGoName(component.Name)
	fmt.Fprintf(&e.declarations, "// %s runs the loads %s reads, together and before it writes anything.\n", funcName, component.Name)
	fmt.Fprintf(&e.declarations, "func %s(ctx context.Context, %s %s) (%s, error) {\n\tvar value %s\n", funcName, receiverIdent, params, loadsType, loadsType)
	if len(tasks) == 1 {
		fmt.Fprintf(&e.declarations, "\tvar err error\n\t%s\n\tif err != nil {\n\t\treturn %s{}, err\n\t}\n\treturn value, nil\n}\n\n",
			indentBlock(tasks[0], "\t"), loadsType)
		return nil
	}
	e.declarations.WriteString("\tif err := htmlbind.Concurrent(ctx,\n")
	for _, task := range tasks {
		fmt.Fprintf(&e.declarations, "\t\tfunc() (err error) {\n\t\t\t%s\n\t\t\treturn err\n\t\t},\n", indentBlock(task, "\t\t\t"))
	}
	// The value is read only once every task has joined: a cancelled wait
	// abandons tasks still writing it.
	fmt.Fprintf(&e.declarations, "\t); err != nil {\n\t\treturn %s{}, err\n\t}\n\treturn value, nil\n}\n\n", loadsType)
	return nil
}

// receivedLoads lists the loads a component is handed by its caller rather than
// evaluating: everything it needs, when it is not an entry.
func (c *compiler) receivedLoads(info *componentInfo) []string {
	if info == nil || c.isEntry(info) {
		return nil
	}
	return info.loadReach
}

// refuseContextExternals is GenerateOptions.ExternalsWithoutContext. A live
// external is exempt, context and all: a feed is not a one-shot read a load
// could replace.
func (c *compiler) refuseContextExternals(contextExternals map[string]bool) error {
	for _, declaration := range c.module.Declarations {
		external, ok := declaration.(*ExternalDecl)
		if !ok {
			continue
		}
		if contextExternals[external.Name] && !external.Live {
			return c.error(external.Pos, "external "+external.Name+" takes a context.Context, and this project reads data only through load; "+
				"declare a load for what it reads, or drop the context if it only formats")
		}
	}
	return nil
}

// readsLoad reports whether an expression reads a load, which a plan check
// cannot do: it runs against the parameters alone, before any load has.
func (e *goEmitter) readsLoad(expr Expr) bool {
	found := false
	walkExpr(expr, func(node Expr) {
		if identifier, ok := node.(*IdentifierExpr); ok {
			if _, load := e.c.loads[identifier.Name]; load {
				found = true
			}
		}
	})
	return found
}
