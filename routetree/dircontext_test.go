package routetree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeModule writes a scratch module depending on this one, for a test that
// type-checks or builds what a tree generates.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain unavailable")
	}
	dir := t.TempDir()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{
		"go.mod": fmt.Sprintf("module example.com/app\n\ngo 1.27\n\nrequire github.com/shibukawa/tinybind-go v0.0.0\nreplace github.com/shibukawa/tinybind-go => %s\n", root),
		"go.sum": string(sum),
	}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func generateIn(t *testing.T, dir string, emitter *Emitter) (Result, error) {
	t.Helper()
	return GenerateTree(GenerateOptions{
		Config:      Config{Root: filepath.Join(dir, "pages"), ImportBase: "example.com/app/pages"},
		RootPackage: "pages",
		Emitter:     emitter,
	})
}

const rootContext = `package pages

import "context"

type Site struct{ Title string }

func Context(ctx context.Context, route RouteParams) (Site, error) {
	return Site{Title: "t"}, nil
}
`

func TestAContextOfAnotherShapeIsAnError(t *testing.T) {
	for name, decl := range map[string]string{
		"no route":     "func Context(ctx context.Context) (int, error) { return 0, nil }",
		"no error":     "func Context(ctx context.Context, route RouteParams) int { return 0 }",
		"no context":   "func Context(route RouteParams) (int, error) { return 0, nil }",
		"other params": "func Context(ctx context.Context, route string) (int, error) { return 0, nil }",
		"generic":      "func Context[T any](ctx context.Context, route RouteParams) (T, error) { var z T; return z, nil }",
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeModule(t, map[string]string{
				"pages/page.tb.html": "export component Page(): html { <p>home</p> }",
				"pages/context.go":   "package pages\n\nimport \"context\"\n\nvar _ context.Context\n\n" + decl + "\n",
			})
			_, err := generateIn(t, dir, nil)
			if err == nil || !strings.Contains(err.Error(), "func Context must be func(ctx context.Context, route RouteParams) (T, error)") {
				t.Fatalf("err = %v, want the expected shape named", err)
			}
		})
	}
}

func TestAContextFileWithoutAContextIsNoContext(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"pages/page.tb.html": "export component Page(): html { <p>home</p> }",
		"pages/context.go":   "package pages\n\nfunc helper() {}\n",
	})
	result, err := generateIn(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Routes[0].Contexts) != 0 {
		t.Errorf("contexts = %+v", result.Routes[0].Contexts)
	}
}

// A value whose type the route root declares is readable in the root, and
// refused below it with the reason, since a route package cannot import the
// package holding the registry.
func TestARootTypeIsRefusedBelowTheRoot(t *testing.T) {
	files := map[string]string{
		"pages/context.go":         rootContext,
		"pages/layout.tb.html":     "export component Layout(children: html): html { <title>{context.Title}</title><slot required/> }",
		"pages/page.tb.html":       "export component Page(): html { <p>{context.Title}</p> }",
		"pages/about/page.tb.html": "export component Page(): html { <p>about</p> }",
	}
	dir := writeModule(t, files)
	result, err := generateIn(t, dir, nil)
	if err != nil {
		t.Fatalf("a root-package type read in the root failed: %v", err)
	}
	if err := Write(result.Files); err != nil {
		t.Fatal(err)
	}
	goCommand(t, dir, "mod", "tidy")
	goCommand(t, dir, "vet", "./...")

	if err := os.WriteFile(filepath.Join(dir, "pages/about/page.tb.html"),
		[]byte("export component Page(): html { <p>{context.Title}</p> }"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = generateIn(t, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "declare the type in a package outside the route tree") {
		t.Fatalf("err = %v, want the cycle explained", err)
	}
}

func TestAHandlerPageCannotReadAContext(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"site/site.go":           "package site\n\ntype Site struct{ Title string }\n",
		"pages/context.go":       "package pages\n\nimport (\n\t\"context\"\n\n\t\"example.com/app/site\"\n)\n\nfunc Context(ctx context.Context, route RouteParams) (site.Site, error) {\n\treturn site.Site{}, nil\n}\n",
		"pages/page.tb.html":     "export component Page(): html { <p>home</p> }",
		"pages/raw/page.tb.html": "export component Page(): html { <p>{context.Title}</p> }",
		"pages/raw/page.go":      "package raw\n\nimport \"net/http\"\n\nfunc Load(w http.ResponseWriter, r *http.Request) {}\n",
	})
	_, err := generateIn(t, dir, nil)
	if err == nil || !strings.Contains(err.Error(), "runs no directory context") {
		t.Fatalf("err = %v, want the handler route refused", err)
	}
}

// The fasthttp handler's request value is a context itself, so the contexts'
// chain has to be declared as an interface to be carried forward.
func TestContextsBuildOnFastHTTP(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"pages/context.go":         rootContext,
		"pages/page.tb.html":       "export component Page(): html { <p>{context.Title}</p> }",
		"pages/id_/context.go":     "package id_\n\nimport \"context\"\n\ntype Item struct{ ID string }\n\nfunc Context(ctx context.Context, route RouteParams) (Item, error) {\n\treturn Item{ID: route.ID}, nil\n}\n",
		"pages/id_/x/page.tb.html": "export component Page(id: string): html { <p>{context.ID}</p> }",
	})
	result, err := generateIn(t, dir, NewFastHTTPEmitter(""))
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(result.Files); err != nil {
		t.Fatal(err)
	}
	goCommand(t, dir, "mod", "tidy")
	goCommand(t, dir, "vet", "./...")
	tree, err := Discover(Config{Root: filepath.Join(dir, "pages"), ImportBase: "example.com/app/pages"})
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, pkg := range tree.Packages() {
		listed = listed || pkg.RelDir == "id_"
	}
	if !listed {
		t.Error("Packages omits a directory holding only a context")
	}
	registry := generated(t, result.Files, "routes_gen.go")
	mustContain(t, registry, "var renderCtx context.Context = ctx", "id_.DecodeRoute(ctx)", "func RenderFragment(ctx context.Context, w io.Writer, path string")
}
