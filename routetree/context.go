package routetree

import (
	"fmt"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"

	"github.com/shibukawa/tinybind-go/internal/loadscan"
	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// ContextFuncName is the reserved name of a directory context, declared in the
// directory's context file ([DefaultContextFile]).
const ContextFuncName = "Context"

// DefaultContextBinding is the name templates read their directory context
// under when [GenerateOptions.ContextBinding] is empty.
const DefaultContextBinding = "context"

// ContextType is the Go type of the value one directory context returns, as
// [GenerateOptions.ContextResolver] answers it.
type ContextType struct {
	// ImportPath is the import path of the context's own package.
	ImportPath string
	// Type is the value's Go type, and Structs every named struct it reaches,
	// keyed by [htmlbind.GoType.Key], as a load's result is described.
	Type    htmlbind.GoType
	Structs map[string]htmlbind.GoStruct
}

// ContextResolver answers the Go type of a directory context's value.
type ContextResolver func(context Context) (ContextType, error)

// defaultContextResolver type-checks the context's package with the go command.
// The package need not type-check as a whole, because on a first run its
// generated RouteParams does not exist yet; see [loadscan.Result].
func defaultContextResolver(context Context) (ContextType, error) {
	importPath, result, structs, err := loadscan.Result(context.Dir, ContextFuncName)
	if err != nil {
		return ContextType{}, err
	}
	return ContextType{ImportPath: importPath, Type: result, Structs: structs}, nil
}

// declaresFunc reports whether a Go file declares a package-level function of
// the given name, whatever its shape.
func declaresFunc(path, name string) (bool, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	return findFunc(file, name) != nil, nil
}

// InspectContext checks the shape of one directory context's func Context:
//
//	func Context(ctx context.Context, route RouteParams) (T, error)
//
// where RouteParams is paramsType, the route params type of the context's own
// package. Any other shape is an error naming the expected one. The check is
// syntactic, because it runs before the package's generated files exist.
func InspectContext(context Context, paramsType string) error {
	if paramsType == "" {
		paramsType = RouteParamsType
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, context.File, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	decl := findFunc(file, ContextFuncName)
	if decl == nil {
		return &Error{Path: context.File, Message: "declares no func " + ContextFuncName}
	}
	params := flattenFields(decl.Type.Params)
	results := flattenFields(decl.Type.Results)
	ok := decl.Type.TypeParams == nil && decl.Name.IsExported() &&
		takesLeadingContext(file, params) && len(params) == 2 && params[1].Type == paramsType &&
		len(results) == 2 && results[1].Type == "error"
	if ok {
		return nil
	}
	got := "func(" + describe(params) + ")"
	switch len(results) {
	case 0:
	case 1:
		got += " " + describe(results)
	default:
		got += " (" + describe(results) + ")"
	}
	if decl.Type.TypeParams != nil {
		got = "a generic function"
	}
	return &Error{
		Path: fmt.Sprintf("%s:%d", context.File, fset.Position(decl.Pos()).Line),
		Message: fmt.Sprintf("func %s must be func(ctx context.Context, route %s) (T, error), "+
			"where %s is the route params type of this directory; it is declared as %s",
			ContextFuncName, paramsType, paramsType, got),
	}
}

// nearestContext is the deepest context at or above relDir, which is the one a
// template in relDir reads: a layout never depends on a context below it.
func nearestContext(contexts []Context, relDir string) (Context, bool) {
	for i := len(contexts) - 1; i >= 0; i-- {
		if within(relDir, contexts[i].RelDir) {
			return contexts[i], true
		}
	}
	return Context{}, false
}

// within reports whether relDir is dir or below it.
func within(relDir, dir string) bool {
	return dir == "" || relDir == dir || strings.HasPrefix(relDir, dir+"/")
}

// contextBinding is the typed binding a template in relDir reads its nearest
// context through, if any context covers it.
//
// A value whose type is declared in the route root package cannot be read
// below the root: the root holds the registry, which imports every route
// package, so a route package importing the root back is a cycle. The binding
// still exists there, so a read is reported with what to do rather than as an
// unknown name.
func contextBinding(name string, contexts []Context, types map[string]ContextType, rootImport, relDir string) []htmlbind.ImplicitBinding {
	context, ok := nearestContext(contexts, relDir)
	if !ok {
		return nil
	}
	resolved := types[context.RelDir]
	value := &htmlbind.BindingValue{Key: context.RelDir, Type: resolved.Type, Structs: resolved.Structs}
	if relDir != "" && rootImport != "" && importsPackage(resolved, rootImport) {
		value = &htmlbind.BindingValue{
			Key: context.RelDir,
			Refusal: fmt.Sprintf("the context of %s returns a type declared in the route root package, "+
				"which this template's package cannot import because the route root imports every route package; "+
				"declare the type in a package outside the route tree", contextLocation(context)),
		}
	}
	return []htmlbind.ImplicitBinding{{Name: name, Value: value}}
}

// importsPackage reports whether spelling t names a type of importPath.
func importsPackage(resolved ContextType, importPath string) bool {
	if spells(resolved.Type, importPath) {
		return true
	}
	for key := range resolved.Structs {
		if strings.HasPrefix(key, importPath+".") {
			return true
		}
	}
	return false
}

// spells reports whether writing t in Go names a type of importPath.
func spells(t htmlbind.GoType, importPath string) bool {
	if t.Kind == htmlbind.GoKindStruct && t.Package == importPath {
		return true
	}
	if t.Elem != nil && spells(*t.Elem, importPath) {
		return true
	}
	for _, arg := range t.Args {
		if spells(arg, importPath) {
			return true
		}
	}
	return false
}

func contextLocation(context Context) string {
	if context.RelDir == "" {
		return "the route root"
	}
	return context.RelDir
}

// treeContexts lists every directory context of the tree once, outermost
// first and then by directory.
func treeContexts(tree *Tree) []Context {
	seen := map[string]bool{}
	var out []Context
	for _, route := range tree.Routes {
		for _, context := range route.Contexts {
			if !seen[context.RelDir] {
				seen[context.RelDir] = true
				out = append(out, context)
			}
		}
	}
	return out
}

// prepareContexts checks every directory context's shape, resolves the type of
// its value, and emits the route decoder of a context directory that holds no
// page, since a context takes its own directory's route params and only a page
// directory has them otherwise.
func prepareContexts(tree *Tree, emitter *Emitter, options GenerateOptions, decoderOut string) (map[string]ContextType, []Generated, error) {
	contexts := treeContexts(tree)
	if len(contexts) == 0 {
		return nil, nil, nil
	}
	resolver := options.ContextResolver
	if resolver == nil {
		resolver = defaultContextResolver
	}
	pageDirs := map[string]bool{}
	for _, route := range tree.Routes {
		pageDirs[route.RelDir] = true
	}
	types := map[string]ContextType{}
	var files []Generated
	var errs []error
	for _, context := range contexts {
		if tree.ImportBase == "" {
			errs = append(errs, &Error{Path: context.File,
				Message: "a directory context needs Config.ImportBase, because the generated registry imports the package declaring it"})
			continue
		}
		if err := InspectContext(context, emitter.ParamsType); err != nil {
			errs = append(errs, err)
			continue
		}
		resolved, err := resolver(context)
		if err != nil {
			errs = append(errs, &Error{Path: context.File, Message: "func " + ContextFuncName + ": " + err.Error()})
			continue
		}
		types[context.RelDir] = resolved
		if pageDirs[context.RelDir] {
			continue
		}
		decoder, err := emitter.Decoder(contextRoute(context), pathInputs(contextRoute(context)))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		files = append(files, Generated{Path: filepath.Join(context.Dir, decoderOut), Source: decoder})
	}
	if len(errs) > 0 {
		return nil, nil, joinErrors(errs)
	}
	return types, files, nil
}

// contextRoute is the route a page-less context directory would be, which is
// what its route decoder is generated for: the path down to it, binding the
// dynamic segments in scope as strings.
func contextRoute(context Context) Route {
	var segments []Segment
	if context.RelDir != "" {
		for _, dir := range strings.Split(context.RelDir, "/") {
			segments = append(segments, ParseSegment(dir))
		}
	}
	return Route{
		RelDir:     context.RelDir,
		Dir:        context.Dir,
		PageFile:   context.File,
		Package:    context.Package,
		ImportPath: context.ImportPath,
		Path:       urlPath(segments),
		Segments:   segments,
		Params:     context.Params,
	}
}

// refuseHandlerContextReads reports a page template reading the context
// binding on a route served by its own handler. Such a handler owns the whole
// response, so nothing runs the route's contexts, and the read would render a
// zero value.
//
// Only the page is refused. A layout is shared with the routes below it that
// do run their contexts, and refusing it for one handler route would refuse it
// for all of them.
func refuseHandlerContextReads(tree *Tree, analyses []Analysis, readsContext map[string]bool, name string) []error {
	var errs []error
	for i, route := range tree.Routes {
		if i >= len(analyses) || analyses[i].Page == nil || analyses[i].Page.Rung != RungHandlerPage {
			continue
		}
		if len(route.Contexts) > 0 && readsContext[route.PageFile] {
			errs = append(errs, &Error{Path: route.PageFile, Message: fmt.Sprintf(
				"reads %s, but route %s is served by its own func %s, which runs no directory context; "+
					"read the value in the handler and pass it as a parameter", name, route.Path, PageFuncName)})
		}
	}
	return errs
}
