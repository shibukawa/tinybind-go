// Package loadscan reads the Go signature of a template load's callee, which
// is what htmlbind.LoadResolver asks for and the template compiler cannot read
// itself.
package loadscan

import (
	"fmt"
	"go/types"
	"reflect"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// Resolver answers load signatures for templates in one module. Packages are
// type-checked once and kept, because every template of a tree that loads from
// the same resource package asks about it again.
type Resolver struct {
	dir string

	mu       sync.Mutex
	packages map[string]*packageResult
}

type packageResult struct {
	pkg *types.Package
	err error
}

// New returns a resolver that loads packages as the go command run in dir
// would, so an import path resolves exactly as it does when the generated code
// is built.
func New(dir string) *Resolver {
	return &Resolver{dir: dir, packages: map[string]*packageResult{}}
}

// Resolve implements htmlbind.LoadResolver.
func (r *Resolver) Resolve(importPath, function string) (htmlbind.LoadFunc, error) {
	pkg, err := r.load(importPath)
	if err != nil {
		return htmlbind.LoadFunc{}, err
	}
	return Describe(pkg, function)
}

// ResolveType implements htmlbind.TypeResolver: the named type of the package,
// and every struct it reaches.
func (r *Resolver) ResolveType(importPath, name string) (htmlbind.GoType, map[string]htmlbind.GoStruct, error) {
	pkg, err := r.load(importPath)
	if err != nil {
		return htmlbind.GoType{}, nil, err
	}
	return DescribeType(pkg, name)
}

// DescribeType reads one named type of a type-checked package. It is exported
// for a framework that already holds the package.
func DescribeType(pkg *types.Package, name string) (htmlbind.GoType, map[string]htmlbind.GoStruct, error) {
	object, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok {
		return htmlbind.GoType{}, nil, fmt.Errorf("package %s declares no type %s", pkg.Path(), name)
	}
	if named, ok := types.Unalias(object.Type()).(*types.Named); ok && named.TypeParams().Len() > 0 {
		return htmlbind.GoType{}, nil, fmt.Errorf("%s.%s is generic, which a template type reference cannot instantiate", pkg.Name(), name)
	}
	d := &describer{structs: map[string]htmlbind.GoStruct{}}
	return d.describe(object.Type()), d.structs, nil
}

func (r *Resolver) load(importPath string) (*types.Package, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if done, ok := r.packages[importPath]; ok {
		return done.pkg, done.err
	}
	result := &packageResult{}
	r.packages[importPath] = result
	loaded, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes, Dir: r.dir}, importPath)
	switch {
	case err != nil:
		result.err = fmt.Errorf("cannot load package %s: %w", importPath, err)
	case len(loaded) != 1:
		result.err = fmt.Errorf("cannot load package %s", importPath)
	case len(loaded[0].Errors) > 0:
		result.err = fmt.Errorf("package %s does not type-check: %v", importPath, loaded[0].Errors[0])
	case loaded[0].Types == nil:
		result.err = fmt.Errorf("package %s has no type information", importPath)
	default:
		result.pkg = loaded[0].Types
	}
	return result.pkg, result.err
}

// Describe reads one function of a type-checked package. It is exported for a
// framework that already holds the package.
func Describe(pkg *types.Package, function string) (htmlbind.LoadFunc, error) {
	object := pkg.Scope().Lookup(function)
	if object == nil {
		return htmlbind.LoadFunc{}, fmt.Errorf("package %s declares no %s", pkg.Path(), function)
	}
	fn, ok := object.(*types.Func)
	if !ok {
		return htmlbind.LoadFunc{}, fmt.Errorf("%s.%s is not a function", pkg.Name(), function)
	}
	signature := fn.Type().(*types.Signature)
	shape := "func(context.Context, In) (Out, error) with In a named struct"
	if signature.TypeParams().Len() > 0 {
		return htmlbind.LoadFunc{}, fmt.Errorf("%s is generic; a load calls a function of the shape %s", function, shape)
	}
	params, results := signature.Params(), signature.Results()
	if signature.Variadic() || params.Len() != 2 || results.Len() != 2 || !isContext(params.At(0).Type()) || !isError(results.At(1).Type()) {
		return htmlbind.LoadFunc{}, fmt.Errorf("%s has the signature %s; a load calls a function of the shape %s",
			function, types.TypeString(signature, types.RelativeTo(pkg)), shape)
	}
	d := &describer{structs: map[string]htmlbind.GoStruct{}}
	input := d.describe(params.At(1).Type())
	if input.Kind != htmlbind.GoKindStruct {
		return htmlbind.LoadFunc{}, fmt.Errorf("%s takes %s after the context; a load's input must be a named struct",
			function, types.TypeString(params.At(1).Type(), types.RelativeTo(pkg)))
	}
	output := d.describe(results.At(0).Type())
	return htmlbind.LoadFunc{Input: input, Output: output, Structs: d.structs}, nil
}

func isContext(t types.Type) bool {
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func isError(t types.Type) bool {
	return types.Identical(t, types.Universe.Lookup("error").Type())
}

type describer struct {
	structs map[string]htmlbind.GoStruct
}

func unsupported(t types.Type) htmlbind.GoType {
	return htmlbind.GoType{Kind: htmlbind.GoKindUnsupported, Spelling: types.TypeString(t, func(p *types.Package) string { return p.Name() })}
}

func (d *describer) describe(t types.Type) htmlbind.GoType {
	switch t := types.Unalias(t).(type) {
	case *types.Basic:
		switch t.Kind() {
		case types.String:
			return htmlbind.GoType{Kind: htmlbind.GoKindString}
		case types.Bool:
			return htmlbind.GoType{Kind: htmlbind.GoKindBool}
		case types.Int:
			return htmlbind.GoType{Kind: htmlbind.GoKindInt}
		case types.Float64:
			return htmlbind.GoType{Kind: htmlbind.GoKindFloat}
		}
		return unsupported(t)
	case *types.Pointer:
		elem := d.describe(t.Elem())
		if elem.Kind == htmlbind.GoKindUnsupported {
			return unsupported(t)
		}
		return htmlbind.GoType{Kind: htmlbind.GoKindPointer, Elem: &elem}
	case *types.Slice:
		if basic, ok := t.Elem().(*types.Basic); ok && basic.Kind() == types.Byte {
			return htmlbind.GoType{Kind: htmlbind.GoKindBytes}
		}
		elem := d.describe(t.Elem())
		if elem.Kind == htmlbind.GoKindUnsupported {
			return unsupported(t)
		}
		return htmlbind.GoType{Kind: htmlbind.GoKindSlice, Elem: &elem}
	case *types.Named:
		obj := t.Obj()
		if obj.Pkg() == nil {
			return unsupported(t)
		}
		switch obj.Pkg().Path() + "." + obj.Name() {
		case "time.Time":
			return htmlbind.GoType{Kind: htmlbind.GoKindTime}
		case "net/url.URL":
			return htmlbind.GoType{Kind: htmlbind.GoKindURL}
		}
		structure, ok := t.Underlying().(*types.Struct)
		if !ok || !obj.Exported() {
			return unsupported(t)
		}
		described := htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: obj.Pkg().Path(), Name: obj.Name()}
		if args := t.TypeArgs(); args != nil {
			for i := 0; i < args.Len(); i++ {
				arg := d.describe(args.At(i))
				if arg.Kind == htmlbind.GoKindUnsupported {
					return unsupported(t)
				}
				described.Args = append(described.Args, arg)
			}
		}
		key := described.Key()
		if _, done := d.structs[key]; done {
			return described
		}
		// Recorded before the fields are walked, so a struct reaching itself
		// stops here instead of recursing.
		d.structs[key] = htmlbind.GoStruct{}
		var fields []htmlbind.GoField
		for i := 0; i < structure.NumFields(); i++ {
			field := structure.Field(i)
			if !field.Exported() || field.Embedded() {
				continue
			}
			fields = append(fields, htmlbind.GoField{
				Name:  field.Name(),
				Input: inputName(field.Name(), structure.Tag(i)),
				Type:  d.describe(field.Type()),
				Tag:   structure.Tag(i),
			})
		}
		d.structs[key] = htmlbind.GoStruct{Fields: fields}
		return described
	}
	return unsupported(t)
}

// inputName is the name a load argument sets a field by. It is the wire name
// BindObject gives the same field: the first of its input, query, payload,
// path, header, cookie, or method tags that is set and not "-", and otherwise
// the Go name with its first letter lowered. A page and an MCP client
// therefore spell one input the same way.
func inputName(field, tag string) string {
	for _, key := range []string{"input", "query", "payload", "path", "header", "cookie", "method"} {
		if value := reflect.StructTag(tag).Get(key); value != "" && value != "-" {
			return value
		}
	}
	r, size := utf8.DecodeRuneInString(field)
	return string(unicode.ToLower(r)) + field[size:]
}

// Result describes the first result of a function declared in the package in
// dir, together with the package's import path. It is what a route tree's
// directory context needs: the Go type of the value its Context returns.
//
// Unlike a load's callee, the package is read even when it does not
// type-check. A route package's own generated files are written by the run that
// asks, so on a first run the parameter type a Context names does not exist
// yet; only the result's type has to be sound. A result that is not is reported
// with the package's first error.
func Result(dir, function string) (importPath string, result htmlbind.GoType, structs map[string]htmlbind.GoStruct, err error) {
	loaded, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes, Dir: dir}, ".")
	if err != nil {
		return "", htmlbind.GoType{}, nil, fmt.Errorf("cannot load the package in %s: %w", dir, err)
	}
	if len(loaded) != 1 || loaded[0].Types == nil {
		return "", htmlbind.GoType{}, nil, fmt.Errorf("cannot load the package in %s", dir)
	}
	pkg := loaded[0].Types
	firstError := func() string {
		if len(loaded[0].Errors) > 0 {
			return ": " + loaded[0].Errors[0].Error()
		}
		return ""
	}
	fn, ok := pkg.Scope().Lookup(function).(*types.Func)
	if !ok {
		return "", htmlbind.GoType{}, nil, fmt.Errorf("package %s declares no func %s%s", pkg.Path(), function, firstError())
	}
	results := fn.Type().(*types.Signature).Results()
	if results.Len() == 0 {
		return "", htmlbind.GoType{}, nil, fmt.Errorf("%s returns nothing", function)
	}
	first := results.At(0).Type()
	if !sound(first) {
		return "", htmlbind.GoType{}, nil, fmt.Errorf("the result type of %s does not type-check%s", function, firstError())
	}
	d := &describer{structs: map[string]htmlbind.GoStruct{}}
	return pkg.Path(), d.describe(first), d.structs, nil
}

// sound reports whether a type and everything it is built from type-checked.
func sound(t types.Type) bool {
	seen := map[types.Type]bool{}
	var visit func(types.Type) bool
	visit = func(t types.Type) bool {
		if seen[t] {
			return true
		}
		seen[t] = true
		switch t := types.Unalias(t).(type) {
		case *types.Basic:
			return t.Kind() != types.Invalid
		case *types.Pointer:
			return visit(t.Elem())
		case *types.Slice:
			return visit(t.Elem())
		case *types.Array:
			return visit(t.Elem())
		case *types.Map:
			return visit(t.Key()) && visit(t.Elem())
		case *types.Named:
			if args := t.TypeArgs(); args != nil {
				for i := 0; i < args.Len(); i++ {
					if !visit(args.At(i)) {
						return false
					}
				}
			}
			return visit(t.Underlying())
		case *types.Struct:
			for i := 0; i < t.NumFields(); i++ {
				if !visit(t.Field(i).Type()) {
					return false
				}
			}
		}
		return true
	}
	return visit(t)
}
