package routetree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// loadModule is a module whose pages read a resources package through load and
// post to an operation, which is the MCP-first page shape end to end.
var loadModule = map[string]string{
	"resources/users/users.go": `package users

import (
	"context"
	"sync/atomic"

	"example.com/app/resources/shared"
	"github.com/shibukawa/tinybind-go/httpbind"
)

// Calls counts each callee, so a test can see a load called once per render.
var Calls = map[string]*atomic.Int32{"Get": {}, "Teams": {}, "Site": {}}

// FailSite makes the layout's load fail.
var FailSite atomic.Bool

type GetInput struct {
	ID int ` + "`input:\"id\" check:\"min=1\"`" + `
}

type UserDetail struct {
	Name   string
	Email  *string
	Age    int64
	Avatar shared.Avatar
}

type TeamsInput struct {
	UserID int ` + "`input:\"userID\"`" + `
	Limit  int
}

type Team struct{ Name string }

type Page[T any] struct {
	Items []T
	Total int
}

type SiteInput struct{}

// Point is read by no load: only an external live yields it.
type Point struct{ Value int }

type Site struct{ Title string }

func Get(ctx context.Context, in GetInput) (UserDetail, error) {
	Calls["Get"].Add(1)
	if in.ID == 404 {
		return UserDetail{}, httpbind.NotFound(httpbind.Problem{Code: "no_user", Message: "no such user"})
	}
	return UserDetail{Name: "ada", Age: 36, Avatar: shared.Avatar{URL: "/ada.png"}}, nil
}

func Teams(ctx context.Context, in TeamsInput) (Page[Team], error) {
	Calls["Teams"].Add(1)
	items := []Team{{Name: "red"}, {Name: "blue"}, {Name: "green"}}
	if in.Limit < len(items) {
		items = items[:in.Limit]
	}
	return Page[Team]{Items: items, Total: 3}, nil
}

func GetSite(ctx context.Context, in SiteInput) (Site, error) {
	Calls["Site"].Add(1)
	if FailSite.Load() {
		return Site{}, httpbind.Forbidden(httpbind.Problem{Code: "closed", Message: "closed"})
	}
	return Site{Title: "Directory"}, nil
}
`,
	"resources/shared/shared.go": `package shared

type Avatar struct{ URL string }
`,
	"pages/layout.tb.html": `import "example.com/app/resources/users"

load site = users.GetSite()

export component Layout(children: html): html {
<html><head><title>{site.Title}</title></head><body><slot required /></body></html>
}
`,
	"pages/page.tb.html": `export component Page(): html { <p>home</p> }`,
	// feed names a resource type no load returns, and passes a url only to
	// another external, so nothing it writes spells net/url.
	"pages/feed/page.tb.html": `import "example.com/app/resources/users"

external live Watch(): users.Point
external Avatar(): url
external Shown(link: url): string

export component Page(): html {
<p class="avatar">{Shown(Avatar())}</p>
{await point = Watch()}<p class="point">{point.Value}</p>{fallback}<p>waiting</p>{/await}
}
`,
	"pages/feed/externals.go": `package feed

import (
	"context"
	"iter"
	"net/url"

	"example.com/app/resources/users"
)

func Watch(ctx context.Context) iter.Seq2[users.Point, error] {
	return func(yield func(users.Point, error) bool) { yield(users.Point{Value: 7}, nil) }
}

func Avatar() url.URL { return url.URL{Path: "/ada.png"} }

func Shown(link url.URL) string { return "shown " + link.Path }
`,
	// links renders an external's url directly, which is not addressable.
	"pages/links/page.tb.html": `external Home(): url

export component Page(): html { <a href={Home()}>home</a> }
`,
	"pages/links/externals.go": `package links

import "net/url"

func Home() url.URL { return url.URL{Path: "/home"} }
`,
	"pages/users/id_/page.tb.html": `import "example.com/app/resources/users"

load user  = users.Get(id: id)
load teams = users.Teams(userID: id, limit: 2)
load site  = users.GetSite()

component Teams(): html {
<ul>{for team in teams.Items}<li>{team.Name}</li>{/for}</ul><p>{user.Name} of {site.Title}</p><Badge />
}

@cache(ttl: "1m")
component Badge(): html {
<span data-avatar={user.Avatar.URL}></span>
}

export component Page(id: int): html {
<h1>{user.Name}</h1>
<Teams />
<form server-action="users.retire">
<input type="hidden" name="id" value={id}>
<input name="reason" required>
<button>Retire</button>
</form>
}
`,
	// web is the framework runtime the tree's generated code calls: httpbind
	// itself plus DispatchOperations, which is what a framework resolving
	// operations supplies.
	"web/web.go": `package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/shibukawa/tinybind-go/httpbind"
)

type Problem = httpbind.Problem

var (
	BadRequest     = httpbind.BadRequest
	WriteError     = httpbind.WriteError
	PathValue      = httpbind.PathValue
	Queries        = httpbind.Queries
	QueryLookup    = httpbind.QueryLookup
	QueryLookupAll = httpbind.QueryLookupAll
	ActionSelector = httpbind.ActionSelector
	DispatchAction = httpbind.DispatchAction
)

// DispatchOperations answers which operation of the page's list was submitted,
// with the path value and a field, so the test sees what reached it.
func DispatchOperations(w http.ResponseWriter, r *http.Request, operations ...string) {
	selector := ActionSelector(r, "_action")
	for _, operation := range operations {
		if operation == selector {
			fmt.Fprintf(w, "%s id=%s reason=%s of [%s]", selector, r.PathValue("id"), r.FormValue("reason"), strings.Join(operations, " "))
			return
		}
	}
	WriteError(w, r, BadRequest(Problem{Code: "unknown_operation"}))
}
`,
	"pages/server_test.go": `package pages

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"example.com/app/resources/users"
	"github.com/shibukawa/tinybind-go/htmlbind"
)

func get(target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	NewServeMux(htmlbind.WithCSRFToken("token")).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func reset() {
	for _, counter := range users.Calls {
		counter.Store(0)
	}
	users.FailSite.Store(false)
}

func TestAPageRendersWhatItLoads(t *testing.T) {
	reset()
	rec := get("/users/7")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{"<title>Directory</title>", "<h1>ada</h1>", "<li>red</li><li>blue</li></ul>", "<p>ada of Directory</p>", ` + "`<span data-avatar=\"/ada.png\">`" + `,
		` + "`name=\"_action\" value=\"users.retire\"`" + `, ` + "`data-tb-action=\"/users/{id}\"`" + `, ` + "`method=\"post\"`" + `} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "green") {
		t.Errorf("the limit argument did not reach the callee:\n%s", body)
	}
	// The page reads user in two components and the layout and page both load
	// the site: one call each.
	for name, want := range map[string]int32{"Get": 1, "Teams": 1, "Site": 1} {
		if got := users.Calls[name].Load(); got != want {
			t.Errorf("%s called %d times, want %d", name, got, want)
		}
	}
}

func post(target string, form url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	NewServeMux(htmlbind.WithCSRFToken("token")).ServeHTTP(rec, request)
	return rec
}

func TestANativeSubmitOfAnOperationFormReachesDispatchOperations(t *testing.T) {
	reset()
	rec := post("/users/7", url.Values{"_action": {"users.retire"}, "id": {"7"}, "reason": {"left"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if got, want := rec.Body.String(), "users.retire id=7 reason=left of [users.retire]"; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
	if rec := post("/users/7", url.Values{"_action": {"users.ban"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("an operation the page does not name answered %d: %s", rec.Code, rec.Body)
	}
}

func TestAFailingLoadChoosesTheResponse(t *testing.T) {
	reset()
	rec := get("/users/404")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<html>") {
		t.Errorf("a failed load wrote part of the page:\n%s", rec.Body)
	}
}

func TestALoadRefusesAnInputItsChecksRefuse(t *testing.T) {
	reset()
	rec := get("/users/0")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, ` + "`\"field\":\"id\",\"location\":\"input\"`" + `) || strings.Contains(body, "<html>") {
		t.Errorf("body = %s", body)
	}
	if got := users.Calls["Get"].Load(); got != 0 {
		t.Errorf("Get was called %d times with an input its check refuses", got)
	}
}

func TestExternalsReadImportedTypesAndURLs(t *testing.T) {
	reset()
	if rec := get("/links"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ` + "`href=\"/home\"`" + `) {
		t.Errorf("links: status = %d, body = %s", rec.Code, rec.Body)
	}
	if rec := get("/feed"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "shown /ada.png") {
		t.Errorf("feed: status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestAFailingLayoutLoadChoosesTheResponse(t *testing.T) {
	reset()
	users.FailSite.Store(true)
	rec := get("/")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<html>") {
		t.Errorf("a failed layout load wrote part of the page:\n%s", rec.Body)
	}
}
`,
}

func writeLoadModule(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain unavailable")
	}
	dir := t.TempDir()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	goMod := fmt.Sprintf("module example.com/app\n\ngo 1.27\n\nrequire github.com/shibukawa/tinybind-go v0.0.0\nreplace github.com/shibukawa/tinybind-go => %s\n", root)
	sum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"go.mod": goMod, "go.sum": string(sum)}
	for name, content := range loadModule {
		files[name] = content
	}
	for name, content := range files {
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

func goCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("go", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return string(output)
}

func TestLoadingPagesBuildAndServe(t *testing.T) {
	dir := writeLoadModule(t)
	goCommand(t, dir, "mod", "tidy")
	emitter := NewEmitter()
	emitter.Symbols.ErrorImport = "example.com/app/web"
	emitter.Symbols.ErrorAlias = "web"
	emitter.Symbols.DispatchOperations = "DispatchOperations"
	result, err := GenerateTree(GenerateOptions{
		Config:            Config{Root: filepath.Join(dir, "pages"), ImportBase: "example.com/app/pages"},
		RootPackage:       "pages",
		Emitter:           emitter,
		ServerActionNames: htmlbind.ActionNamesResolved,
		ActionResolver: func(name string) (string, bool) {
			return "/users/{id}", name == "users.retire"
		},
	})
	if err != nil {
		t.Fatalf("GenerateTree: %v", err)
	}
	if err := Write(result.Files); err != nil {
		t.Fatal(err)
	}

	var page Route
	for _, route := range result.Routes {
		if route.Path == "/users/{id}" {
			page = route
		}
	}
	capabilities := page.Capabilities
	var loads []string
	for _, load := range capabilities.Loads {
		loads = append(loads, load.Name+"="+load.ImportPath+"."+load.Function)
	}
	want := []string{
		"site=example.com/app/resources/users.GetSite",
		"user=example.com/app/resources/users.Get",
		"teams=example.com/app/resources/users.Teams",
		"site=example.com/app/resources/users.GetSite",
	}
	if strings.Join(loads, " ") != strings.Join(want, " ") {
		t.Errorf("loads = %v, want %v", loads, want)
	}
	if len(capabilities.Actions) != 1 || capabilities.Actions[0] != "users.retire" {
		t.Errorf("actions = %v", capabilities.Actions)
	}
	if len(capabilities.Forms) != 1 || len(capabilities.Forms[0].Fields) != 2 || !capabilities.Forms[0].Fields[1].Required {
		t.Errorf("forms = %+v", capabilities.Forms)
	}

	goCommand(t, dir, "vet", "./...")
	t.Log(goCommand(t, dir, "test", "-count=1", "-v", "./pages/..."))
}

// A tree that reads data only through load refuses an external taking the
// request's context, and still accepts a formatting helper.
func TestGenerateRefusesAContextExternalWhenAsked(t *testing.T) {
	files := map[string]string{
		"page.tb.html": "external Lookup(): string\nexternal Shout(value: string): string\n\nexport component Page(): html { <p>{Shout(Lookup())}</p> }",
		"externals.go": `package pages

import "context"

func Lookup(ctx context.Context) string { return "" }

func Shout(value string) string { return value }
`,
	}
	options := GenerateOptions{
		Config:                  Config{Root: tree(t, files), ImportBase: "example.com/m/pages"},
		RootPackage:             "pages",
		ExternalsWithoutContext: true,
	}
	_, err := Generate(options)
	if err == nil || !strings.Contains(err.Error(), "external Lookup takes a context.Context") {
		t.Fatalf("error = %v", err)
	}
	files["page.tb.html"] = "external Shout(value: string): string\n\nexport component Page(): html { <p>{Shout(\"hi\")}</p> }"
	options.Config.Root = tree(t, files)
	if _, err := Generate(options); err != nil {
		t.Fatalf("a context-free external was refused: %v", err)
	}
}

// The routetree option keeps an external live, whose Go function always takes
// the context, because load has no live form to rewrite it to.
func TestGenerateKeepsALiveExternalWithoutContext(t *testing.T) {
	files := map[string]string{
		"page.tb.html": "external live MemoCount(): int\n\nexport component Page(): html {\n{await count = MemoCount()}<p>{count} memos</p>{fallback}<p>...</p>{/await}\n}",
		"externals.go": `package pages

import (
	"context"
	"iter"
)

func MemoCount(ctx context.Context) iter.Seq2[int, error] {
	return func(yield func(int, error) bool) {}
}
`,
	}
	options := GenerateOptions{
		Config:                  Config{Root: tree(t, files), ImportBase: "example.com/m/pages"},
		RootPackage:             "pages",
		ExternalsWithoutContext: true,
	}
	if _, err := Generate(options); err != nil {
		t.Fatalf("a live external was refused: %v", err)
	}
}
