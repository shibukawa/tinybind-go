package routetree

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/shibukawa/tinybind-go/internal/externalscan"
	"github.com/shibukawa/tinybind-go/internal/loadscan"
	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// Default base names of the files [Generate] produces.
const (
	DefaultDecoderOutput  = "route_gen.go"
	DefaultRegistryOutput = "routes_gen.go"
	// ComponentSuffix is appended to a template's base name to form its
	// generated file, so page.tb.html and layout.tb.html in one directory do not
	// claim the same output.
	ComponentSuffix = "_gen.go"
)

// Generated is one emitted Go file and where it belongs.
type Generated struct {
	// Path is the absolute destination.
	Path string
	// Source is the formatted Go source.
	Source []byte
	// Registry marks the one file registering every route and endpoint.
	//
	// It is flagged because it is the one file whose write has an order. It
	// names the entry point of every typed server action, and those are emitted
	// by the binding phase, which runs after this one because it type-checks
	// each route package and a package does not type-check until the compiled
	// component is in it. Writing the registry first would leave the root
	// package naming a symbol nothing had written yet.
	//
	// Writing it last costs nothing: the binding phase is required to skip it
	// anyway, per rule:generated-source-not-discovered, so writing it earlier
	// only produces a file that phase must ignore.
	Registry bool
}

// SplitRegistry separates the files a caller writes before the binding phase
// from the registry it writes after, per [Generated.Registry].
func SplitRegistry(files []Generated) (before []Generated, registry []Generated) {
	for _, file := range files {
		if file.Registry {
			registry = append(registry, file)
			continue
		}
		before = append(before, file)
	}
	return before, registry
}

// Result is everything one whole-tree generation run produced.
//
// Go sources and public assets are two lists rather than one tagged list
// because only one of them has a destination this package can compute. A
// generated component belongs beside the template that produced it; an
// extracted asset belongs wherever the caller serves PublicURLBase from, which
// is the caller's layout and not the tree's.
type Result struct {
	// Files are the emitted Go sources: a compiled component per template, a
	// typed decoder per route, and one registry in the route root.
	Files []Generated
	// Assets are the stylesheets and component scripts the tree's templates
	// extracted, deduplicated across the tree. A file name carries the hash of
	// its own bytes, so two templates producing one name produced identical
	// content and the duplicate is dropped rather than returned twice.
	//
	// Nothing writes them. Each carries Base, Extension, Content, and the URL it
	// was compiled against, which is what a caller needs to put the file where
	// that URL resolves. A page declaring a script block whose asset is dropped
	// leaves a reference to a file that answers 404.
	Assets []htmlbind.Asset
	// Routes are the discovered routes in tree order, each with its
	// Capabilities filled in from the compiled templates.
	Routes []Route
	// Actions is every server function the tree discovered, raw and typed
	// alike, in the order the registry registers them.
	//
	// A caller needs the typed ones: the entry point each is registered under
	// is emitted by the binding phase, which runs after this, so the signature
	// read here has to reach that phase. The raw ones are reported beside them
	// because one table is what every other consumer already reads.
	Actions []Action
}

// GenerateOptions configures one whole-tree generation run.
type GenerateOptions struct {
	// Config selects the route root and reserved names.
	Config Config
	// RootPackage is the Go package clause of the route root directory, which is
	// where the registry is emitted. Empty derives it from the directory name.
	RootPackage string
	// Emitter renders the Go source. Nil uses [NewEmitter].
	Emitter *Emitter
	// ComponentSuffix, DecoderOutput, and RegistryOutput override the generated
	// file names.
	ComponentSuffix string
	DecoderOutput   string
	RegistryOutput  string
	// ActionResolver supplies the endpoint URL of a server action this tree does
	// not declare, so a framework can address a handler from its own route table.
	// A handler exported by the template's own route package always wins, which is
	// what keeps a resolver from silently retargeting a discovered action.
	ActionResolver func(name string) (url string, ok bool)
	// ScriptResolver reads the component script blocks of one template and
	// answers what each block exposes and which of the component's parameters to
	// emit onto its root element.
	//
	// It is how a framework that parses JavaScript supplies what this module
	// refuses to read. Configuring one costs a second parse of every template
	// carrying a block, because the blocks have to be reported before the compile
	// that consumes the answers can run; a tree with no resolver parses once, as
	// it always has.
	ScriptResolver func(path string, scripts []htmlbind.ComponentScript) (ScriptAnswers, error)
	// DataAttributePrefix is the boundary attribute prefix compiled into every
	// template in the tree. Empty uses the htmlbind default.
	//
	// A project configuring its runtime with a prefix of its own sets the same
	// value here. Without it a page tree takes the default while a registered
	// template takes the configured one, and two halves of one project disagree
	// about an attribute name they both have to read.
	DataAttributePrefix string
	// PublicURLBase is the URL prefix an extracted asset's reference is computed
	// against. Empty uses the htmlbind default.
	//
	// It has to name where the caller actually serves Result.Assets from, since
	// the URL it produces is written into the generated component and nothing
	// downstream can correct it.
	PublicURLBase string
	// ImplicitBindings are the names an embedder puts in every template's
	// scope, and Messages plus MessageContextBinding are the message symbol
	// table and the binding supplying those symbols' leading argument.
	//
	// They are here because a page tree is a second compile path: a seam filled
	// only where templates are compiled as a package would leave every
	// filesystem route without the feature, which is the shape of
	// .knowledge requirement:route-package-context-externals.
	ImplicitBindings      []htmlbind.ImplicitBinding
	Messages              map[string]htmlbind.MessageSymbol
	MessageContextBinding string
	// LoadResolver answers the Go signature of the function each template load
	// calls. Nil type-checks the imported package with the go command run in
	// the route root, which is what building the generated code would do; a
	// framework that already holds the packages supplies its own.
	LoadResolver htmlbind.LoadResolver
	// TypeResolver answers the Go type an imported template type names, such
	// as users.Point in an external live's result. Nil reads the package the
	// way the default LoadResolver does.
	TypeResolver htmlbind.TypeResolver
	// ExternalsWithoutContext is [htmlbind.GenerateOptions.ExternalsWithoutContext]
	// for every template of the tree: an external whose Go implementation takes
	// a context.Context fails generation. An external live stays allowed.
	ExternalsWithoutContext bool
	// ServerActionNames is [htmlbind.GenerateOptions.ServerActionNames] for every
	// template of the tree. With [htmlbind.ActionNamesResolved] a server-action
	// may name an operation ID, which ActionResolver alone answers.
	ServerActionNames htmlbind.ActionNameMode
	// ContextBinding is the name a template reads its directory context's value
	// under: the context of the nearest directory at or above the template's
	// own, so a layout reads the same value on every route it wraps. Empty uses
	// [DefaultContextBinding]. A template no context covers has no such name.
	ContextBinding string
	// ContextResolver answers the Go type of each directory context's value.
	// Nil type-checks the context's package with the go command, tolerating the
	// errors a first run's missing generated files cause.
	ContextResolver ContextResolver
}

// PageCapabilities is what one page route's templates read and post to, the
// page and every layout above it together.
type PageCapabilities struct {
	// Loads are the loads the route's templates declare, layouts first and
	// outermost first, then the page.
	Loads []LoadRef
	// Actions are the operation IDs the route's templates name in
	// server-action, deduplicated, in the same order. A Go handler name is not
	// one; those are reported in [Result.Actions].
	Actions []string
	// Forms are the server-action references naming an operation, with the
	// controls each form carries, so a framework can check a form against the
	// operation's input.
	Forms []htmlbind.ActionRef
}

// LoadRef is one load a route's template declares.
type LoadRef struct {
	// Name is the binding the template reads.
	Name string
	// ImportPath and Function name the callee.
	ImportPath string
	Function   string
	// Template is the absolute path of the template declaring it.
	Template string
	// Optional is true for a load declared as possibly absent,
	// `load name? = ...`.
	Optional bool
}

// Generate discovers the tree and emits its Go files, discarding the public
// assets its templates extracted. Callers that write files use [GenerateTree]
// instead.
//
// Discarding them is safe only for a tree whose templates declare no style or
// script block. One that does gets a generated component referencing an asset
// URL, and no bytes for anything to serve there.
func Generate(options GenerateOptions) ([]Generated, error) {
	result, err := GenerateTree(options)
	return result.Files, err
}

// GenerateTree discovers the tree and emits everything it needs: the compiled
// components for each template, a typed decoder per route, one registry in the
// route root carrying the integrated ServeMux, and the public files the
// templates extracted.
//
// Nothing is written to disk; the caller owns that, which is what lets a
// framework post-process or redirect the output.
func GenerateTree(options GenerateOptions) (Result, error) {
	emitter := options.Emitter
	if emitter == nil {
		emitter = NewEmitter()
	}
	componentSuffix := orDefault(options.ComponentSuffix, ComponentSuffix)
	decoderOut := orDefault(options.DecoderOutput, DefaultDecoderOutput)
	registryOut := orDefault(options.RegistryOutput, DefaultRegistryOutput)

	tree, err := Discover(options.Config)
	if err != nil {
		return Result{}, err
	}
	rootPackage := options.RootPackage
	if rootPackage == "" {
		rootPackage = PackageName(filepath.Base(tree.Root))
	}

	if err := ValidateActionPrefix(emitter.ActionPrefix, tree); err != nil {
		return Result{}, err
	}
	if options.LoadResolver == nil || options.TypeResolver == nil {
		scanner := loadscan.New(tree.Root)
		if options.LoadResolver == nil {
			options.LoadResolver = scanner.Resolve
		}
		if options.TypeResolver == nil {
			options.TypeResolver = scanner.ResolveType
		}
	}
	contextName := orDefault(options.ContextBinding, DefaultContextBinding)
	contextTypes, contextFiles, err := prepareContexts(tree, emitter, options, decoderOut)
	if err != nil {
		return Result{}, err
	}
	// Each template reads the context of the nearest directory at or above its
	// own, so its binding table and its own import path are per template.
	inputsFor := func(relDir, importPath string, contexts []Context) templateInputs {
		bindings := append([]htmlbind.ImplicitBinding(nil), options.ImplicitBindings...)
		bindings = append(bindings, contextBinding(contextName, contexts, contextTypes, tree.ImportBase, relDir)...)
		return templateInputs{bindings: bindings, importPath: importPath}
	}
	analysisOptions := func(inputs templateInputs) []htmlbind.AnalysisOption {
		return []htmlbind.AnalysisOption{
			htmlbind.WithAnalysisBindings(inputs.bindings),
			htmlbind.WithAnalysisLoads(options.LoadResolver),
			htmlbind.WithAnalysisTypes(options.TypeResolver),
			htmlbind.WithAnalysisActionNames(options.ServerActionNames),
			htmlbind.WithAnalysisImportPath(inputs.importPath),
		}
	}
	// readsContext records the templates that read the context binding, so a
	// route whose own handler runs no context can be refused for them.
	readsContext := map[string]bool{}
	// What each compiled template reads and posts to, keyed by its path, so a
	// route can union its layouts' with its page's.
	capabilities := map[string]PageCapabilities{}

	var out []Generated
	var assets []htmlbind.Asset
	var errs []error

	// An asset's file name carries the hash of its own bytes, so one name is one
	// content and the second template to extract it adds nothing. A layout
	// shared by twenty routes is compiled once, but a style block two pages
	// happen to write identically still arrives twice.
	seenAsset := map[string]bool{}
	// nativeForm records which handlers a template named from a form, keyed by
	// the declaring directory and the handler name. Only those need a POST on the
	// page's own pattern: an action on a bare button has no native submit to
	// serve, and registering one would claim a pattern an application is
	// documented to be free to register itself.
	nativeForm := map[string]bool{}
	collect := func(relDir string, compiled htmlbind.Result) {
		for _, asset := range compiled.Assets {
			if seenAsset[asset.FileName()] {
				continue
			}
			seenAsset[asset.FileName()] = true
			assets = append(assets, asset)
		}
		for _, ref := range compiled.ActionRefs {
			if ref.Element == "form" && !ref.Operation {
				nativeForm[relDir+"\x00"+ref.Handler] = true
			}
		}
	}
	record := func(path string, compiled htmlbind.Result) {
		for _, name := range compiled.Bindings {
			if name == contextName {
				readsContext[path] = true
			}
		}
		var found PageCapabilities
		for _, load := range compiled.Loads {
			found.Loads = append(found.Loads, LoadRef{Name: load.Name, ImportPath: load.ImportPath, Function: load.Function, Template: path, Optional: load.Optional})
		}
		for _, ref := range compiled.ActionRefs {
			if ref.Operation {
				found.Actions = append(found.Actions, ref.Handler)
				found.Forms = append(found.Forms, ref)
			}
		}
		capabilities[path] = found
	}

	// Layout templates are compiled once per directory, and their signatures
	// are keyed by RelDir so every route sharing a layout reads the same one.
	layoutSignatures := map[string]ComponentSignature{}
	seenLayout := map[string]bool{}

	// Server functions are resolved before any template is compiled, because a
	// template names a handler and the compiler needs the URL that name lowers
	// to. Discovery is keyed by the declaring directory, so a package holding
	// both a page and a layout is read once.
	actionsByDir := map[string][]Action{}
	var allActions []Action
	discoverActions := func(dir, relDir, pkg, importPath string) {
		if _, done := actionsByDir[relDir]; done {
			return
		}
		found, err := DiscoverActionsWith(dir, relDir, pkg, importPath, emitter.ActionPrefix, emitter.handlerShape())
		if err != nil {
			errs = append(errs, err)
			actionsByDir[relDir] = nil
			return
		}
		actionsByDir[relDir] = found
		allActions = append(allActions, found...)
	}

	analyses := make([]Analysis, 0, len(tree.Routes))
	for _, route := range tree.Routes {
		for _, layout := range route.Layouts {
			if seenLayout[layout.RelDir] {
				continue
			}
			seenLayout[layout.RelDir] = true
			inputs := inputsFor(layout.RelDir, layout.ImportPath, route.Contexts)
			signature, err := LayoutComponent(layout.File, analysisOptions(inputs)...)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			layoutSignatures[layout.RelDir] = signature
			discoverActions(filepath.Dir(layout.File), layout.RelDir, layout.Package, layout.ImportPath)
			compiled, err := compileTemplate(layout.File, layout.Package, emitter, actionsByDir[layout.RelDir], options, inputs)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			collect(layout.RelDir, compiled)
			record(layout.File, compiled)
			out = append(out, Generated{Path: componentPath(layout.File, componentSuffix), Source: compiled.GoSource})
		}
		discoverActions(route.Dir, route.RelDir, route.Package, route.ImportPath)

		inputs := inputsFor(route.RelDir, route.ImportPath, route.Contexts)
		analysis, err := AnalyzeWith(route, emitter.handlerShape(), analysisOptions(inputs)...)
		if err != nil {
			errs = append(errs, err)
			// A failed analysis still contributes a placeholder, so route and
			// analysis stay index-aligned for the registry below.
			analyses = append(analyses, analysis)
			continue
		}
		analyses = append(analyses, analysis)

		pagePath := componentPath(route.PageFile, componentSuffix)
		if !alreadyEmitted(out, pagePath) {
			compiled, err := compileTemplate(route.PageFile, route.Package, emitter, actionsByDir[route.RelDir], options, inputs)
			if err != nil {
				errs = append(errs, err)
			} else {
				collect(route.RelDir, compiled)
				record(route.PageFile, compiled)
				out = append(out, Generated{Path: pagePath, Source: compiled.GoSource})
			}
		}

		decoder, err := emitter.Decoder(route, analysis.Inputs)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, Generated{Path: filepath.Join(route.Dir, decoderOut), Source: decoder})
	}
	out = append(out, contextFiles...)
	errs = append(errs, refuseHandlerContextReads(tree, analyses, readsContext, contextName)...)

	if len(errs) > 0 {
		return Result{}, joinErrors(errs)
	}

	// The page POST route is decided by the markup rather than by the Go sources,
	// so the flag is applied once every template has been compiled.
	for i := range allActions {
		allActions[i].NativeForm = nativeForm[allActions[i].RelDir+"\x00"+allActions[i].Name]
	}

	// Capabilities are filled before the registry renders, because the page POST
	// route also serves the operations a route's forms name.
	for i := range tree.Routes {
		tree.Routes[i].Capabilities = routeCapabilities(tree.Routes[i], capabilities)
	}
	registry, err := emitter.Registry(tree, rootPackage, analyses, layoutSignatures, allActions)
	if err != nil {
		return Result{}, err
	}
	out = append(out, Generated{Path: filepath.Join(tree.Root, registryOut), Source: registry, Registry: true})
	routes := append([]Route(nil), tree.Routes...)
	return Result{Files: out, Assets: assets, Routes: routes, Actions: allActions}, nil
}

// routeCapabilities unions what a route's layouts and page read and post to.
func routeCapabilities(route Route, byTemplate map[string]PageCapabilities) PageCapabilities {
	var out PageCapabilities
	seenAction := map[string]bool{}
	templates := make([]string, 0, len(route.Layouts)+1)
	for _, layout := range route.Layouts {
		templates = append(templates, layout.File)
	}
	templates = append(templates, route.PageFile)
	for _, path := range templates {
		found := byTemplate[path]
		out.Loads = append(out.Loads, found.Loads...)
		out.Forms = append(out.Forms, found.Forms...)
		for _, action := range found.Actions {
			if !seenAction[action] {
				seenAction[action] = true
				out.Actions = append(out.Actions, action)
			}
		}
	}
	return out
}

// Write writes generated files to disk, creating directories as needed.
func Write(files []Generated) error {
	for _, file := range files {
		if err := os.MkdirAll(filepath.Dir(file.Path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file.Path, file.Source, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// componentPath names a template's generated file after the template itself,
// so every template in one directory keeps its own output.
func componentPath(templatePath, suffix string) string {
	base := filepath.Base(templatePath)
	if cut := strings.IndexByte(base, '.'); cut > 0 {
		base = base[:cut]
	}
	return filepath.Join(filepath.Dir(templatePath), base+suffix)
}

// ScriptAnswers is what a [GenerateOptions.ScriptResolver] returns for one
// template: what each component's script block exposes, and which of each
// component's parameters to emit onto its root element.
//
// Both maps are keyed by component declaration name, which is unique within one
// template module. A component absent from Handlers is unchecked, and one absent
// from Parameters emits nothing.
type ScriptAnswers struct {
	Handlers   map[string]htmlbind.ClientHandlerSet
	Parameters map[string][]string
}

// templateInputs are the generation inputs that differ per template: the
// binding table, which carries the context the template's directory reads, and
// the template package's own import path.
type templateInputs struct {
	bindings   []htmlbind.ImplicitBinding
	importPath string
}

func compileTemplate(path, pkg string, emitter *Emitter, actions []Action, options GenerateOptions, inputs templateInputs) (htmlbind.Result, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return htmlbind.Result{}, err
	}
	// A route directory is its own Go package, so an external's implementation
	// sits beside the template that calls it. Scanning that directory is what
	// lets a function declaring a leading context.Context receive one here, the
	// way it already does in a templates package. Without it the same
	// declaration generates a bare call and the route package does not build.
	signatures, err := externalscan.Scan(filepath.Dir(path))
	if err != nil {
		return htmlbind.Result{}, err
	}
	// GenerateModule rather than Generate: the tree's own templates declare
	// style and script blocks, and Generate is the variant that drops what they
	// extract, which leaves the component referencing a file nobody wrote.
	var answers ScriptAnswers
	if options.ScriptResolver != nil {
		// The blocks are reported before the compile that consumes the answers,
		// which is why this parses once more. Only a tree configuring a resolver
		// pays it.
		scripts, err := htmlbind.ComponentScripts(path, source, htmlbind.WithAnalysisBindings(inputs.bindings),
			htmlbind.WithAnalysisLoads(options.LoadResolver), htmlbind.WithAnalysisTypes(options.TypeResolver),
			htmlbind.WithAnalysisActionNames(options.ServerActionNames),
			htmlbind.WithAnalysisImportPath(inputs.importPath))
		if err != nil {
			return htmlbind.Result{}, err
		}
		if len(scripts) > 0 {
			answers, err = options.ScriptResolver(path, scripts)
			if err != nil {
				return htmlbind.Result{}, err
			}
		}
	}
	return htmlbind.GenerateModule(path, source, htmlbind.GenerateOptions{
		Package:                   pkg,
		ClientHandlers:            answers.Handlers,
		ClientHandlerAttr:         emitter.ClientHandlerAttr,
		ComponentParameters:       answers.Parameters,
		ComponentParameterAttr:    emitter.ComponentParameterAttr,
		ServerActions:             actionURLs(actions),
		ServerActionRefusals:      actionRefusals(actions),
		ServerActionSelectors:     actionSelectors(actions),
		ServerActionSelectorField: emitter.ActionSelectorField,
		ServerActionResolver:      options.ActionResolver,
		ServerActionAttr:          emitter.ActionAttr,
		ContextExternals:          signatures.Context,
		ErrorExternals:            signatures.Error,
		ExternalsWithoutContext:   options.ExternalsWithoutContext,
		ImportPath:                inputs.importPath,
		LoadResolver:              options.LoadResolver,
		TypeResolver:              options.TypeResolver,
		ServerActionNames:         options.ServerActionNames,
		DataAttributePrefix:       options.DataAttributePrefix,
		PublicURLBase:             options.PublicURLBase,
		ImplicitBindings:          inputs.bindings,
		Messages:                  options.Messages,
		MessageContextBinding:     options.MessageContextBinding,
	})
}

func alreadyEmitted(files []Generated, path string) bool {
	for _, file := range files {
		if file.Path == path {
			return true
		}
	}
	return false
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
