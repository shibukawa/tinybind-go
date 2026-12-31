package routetree

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// optionalLoadModule is a top page that works signed in and signed out: it
// reads a public list and, through an optional load, the visitor, whose
// resource refuses a signed-out caller.
var optionalLoadModule = map[string]string{
	"resources/me/me.go": `package me

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/shibukawa/tinybind-go/httpbind"
)

// ErrSignInRequired is what a refusal signing in would lift wraps.
var ErrSignInRequired = errors.New("sign in required")

// SignedIn is the visitor's state, and Calls counts Get.
var (
	SignedIn atomic.Bool
	Calls    atomic.Int32
)

type Viewer struct {
	DisplayName string
	Nickname    *string
}

type GetInput struct{}

type RoomsInput struct{}

type Rooms struct{ Items []string }

type RoomInput struct {
	ID int ` + "`input:\"id\"`" + `
}

type RoomDetail struct{ Title string }

func Get(ctx context.Context, in GetInput) (Viewer, error) {
	Calls.Add(1)
	if !SignedIn.Load() {
		return Viewer{}, httpbind.Unauthorized(httpbind.Problem{Code: "sign_in"}, ErrSignInRequired)
	}
	nickname := "countess"
	return Viewer{DisplayName: "ada", Nickname: &nickname}, nil
}

// Prefs refuses a signed-out caller itself, which is what a resource re-checking
// its caller does; no hook stands in front of it in the tests.
func Prefs(ctx context.Context, in GetInput) (*Viewer, error) {
	if !SignedIn.Load() {
		return nil, httpbind.Unauthorized(httpbind.Problem{Code: "sign_in"}, ErrSignInRequired)
	}
	return &Viewer{DisplayName: "prefs"}, nil
}

func List(ctx context.Context, in RoomsInput) (Rooms, error) {
	return Rooms{Items: []string{"red", "blue"}}, nil
}

// Room is missing for id 404, and broken for id 500, whoever asks.
func Room(ctx context.Context, in RoomInput) (RoomDetail, error) {
	switch in.ID {
	case 404:
		return RoomDetail{}, httpbind.NotFound(httpbind.Problem{Code: "no_room"})
	case 500:
		return RoomDetail{}, errors.New("database down")
	}
	return RoomDetail{Title: "lobby"}, nil
}
`,
	"pages/layout.tb.html": `import "example.com/app/resources/me"

load viewer? = me.Get()

export component Layout(children: html): html {
<html><body><header>{if viewer}<b class="layout-who">{viewer.DisplayName}</b>{else}<a href="/login">Sign in</a>{/if}</header><slot required /></body></html>
}
`,
	"pages/page.tb.html": `import "example.com/app/resources/me"

load viewer? = me.Get()
load prefs?  = me.Prefs()
load list    = me.List()

component Who(who: me.Viewer?): html {
{if who}<p class="who">{who.DisplayName}</p>{if who.Nickname}<i class="nick">nicknamed</i>{/if}{else}<p class="who">nobody</p>{/if}
}

@cache(ttl: "1m")
component Greeting(): html {
{if viewer}<p class="greet">hi {viewer.DisplayName}</p>{else}<p class="greet">hello stranger</p>{/if}
}

export component Page(): html {
<Who who={viewer} />
<ul>{for room in list.Items}<li>{room}</li>{/for}</ul>
{if not viewer}<p class="out">signed out</p>{/if}
{if prefs}<p class="prefs">{prefs.DisplayName}</p>{/if}
<Greeting />
{if viewer}
<form server-action="rooms.create"><input name="title"><button>Create</button></form>
{/if}
<form server-action="rooms.search"><input name="q"><button>Search</button></form>
}
`,
	"pages/rooms/id_/page.tb.html": `import "example.com/app/resources/me"

load room? = me.Room(id: id)

export component Page(id: int): html {
{if room}<h1>{room.Title}</h1>{/if}
}
`,
	"pages/strict/page.tb.html": `import "example.com/app/resources/me"

load viewer = me.Get()

export component Page(): html { <p>{viewer.DisplayName}</p> }
`,
	"web/web.go": `package web

import (
	"net/http"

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

func DispatchOperations(w http.ResponseWriter, r *http.Request, operations ...string) {
	WriteError(w, r, BadRequest(Problem{Code: "unknown_operation"}))
}
`,
	"pages/server_test.go": `package pages

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/app/resources/me"
	"github.com/shibukawa/tinybind-go/htmlbind"
)

var cache = htmlbind.NewMemoryCache(64)

func signInRequired(ctx context.Context, callee string, err error) bool {
	return errors.Is(err, me.ErrSignInRequired)
}

func get(target string, options ...htmlbind.Option) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	// One cache scope for every visitor, so only the key can keep a signed-in
	// rendering from a signed-out one.
	options = append([]htmlbind.Option{htmlbind.WithCSRFToken("token"), htmlbind.WithCache(cache), htmlbind.WithCacheScope("everyone")}, options...)
	NewServeMux(options...).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func expect(t *testing.T, body string, present []string, absent []string) {
	t.Helper()
	for _, want := range present {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	for _, unwanted := range absent {
		if strings.Contains(body, unwanted) {
			t.Errorf("body has %q:\n%s", unwanted, body)
		}
	}
}

func TestTheTopPageServesBothVisitors(t *testing.T) {
	// Signed in first, so a stored greeting would reach the signed-out render
	// if absence did not change the key.
	me.SignedIn.Store(true)
	me.Calls.Store(0)
	rec := get("/", htmlbind.WithAbsentLoad(signInRequired))
	if rec.Code != http.StatusOK {
		t.Fatalf("signed in: status = %d, body = %s", rec.Code, rec.Body)
	}
	expect(t, rec.Body.String(),
		[]string{` + "`<b class=\"layout-who\">ada</b>`, `<p class=\"who\">ada</p><i class=\"nick\">nicknamed</i>`, `<li>red</li><li>blue</li>`, `<p class=\"prefs\">prefs</p>`, `<p class=\"greet\">hi ada</p>`, `value=\"rooms.create\"`" + `},
		[]string{"signed out", "Sign in", "stranger"})
	// The layout and the page load the visitor once between them.
	if got := me.Calls.Load(); got != 1 {
		t.Errorf("Get called %d times, want 1", got)
	}

	me.SignedIn.Store(false)
	me.Calls.Store(0)
	rec = get("/", htmlbind.WithAbsentLoad(signInRequired))
	if rec.Code != http.StatusOK {
		t.Fatalf("signed out: status = %d, body = %s", rec.Code, rec.Body)
	}
	expect(t, rec.Body.String(),
		[]string{` + "`<a href=\"/login\">Sign in</a>`, `<p class=\"who\">nobody</p>`, `<li>red</li><li>blue</li>`, `<p class=\"out\">signed out</p>`, `<p class=\"greet\">hello stranger</p>`, `value=\"rooms.search\"`" + `},
		[]string{"ada", "prefs", "rooms.create"})
	if got := me.Calls.Load(); got != 1 {
		t.Errorf("an absent Get was called %d times, want 1", got)
	}
}

func TestWithoutARuleNothingIsAbsent(t *testing.T) {
	me.SignedIn.Store(false)
	rec := get("/")
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "<html>") {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestAPlainLoadStillFails(t *testing.T) {
	me.SignedIn.Store(false)
	rec := get("/strict", htmlbind.WithAbsentLoad(signInRequired))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestAFailureTheRuleRefusesStillChoosesTheResponse(t *testing.T) {
	if rec := get("/rooms/1", htmlbind.WithAbsentLoad(signInRequired)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<h1>lobby</h1>") {
		t.Errorf("present: status = %d, body = %s", rec.Code, rec.Body)
	}
	if rec := get("/rooms/404", htmlbind.WithAbsentLoad(signInRequired)); rec.Code != http.StatusNotFound {
		t.Errorf("missing: status = %d, body = %s", rec.Code, rec.Body)
	}
	if rec := get("/rooms/500", htmlbind.WithAbsentLoad(signInRequired)); rec.Code != http.StatusInternalServerError {
		t.Errorf("broken: status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestTheRuleSeesTheHooksRefusal(t *testing.T) {
	me.SignedIn.Store(true)
	refuse := htmlbind.WithLoadHook(func(ctx context.Context, callee string) error {
		if callee == "example.com/app/resources/me.Get" {
			return me.ErrSignInRequired
		}
		return nil
	})
	rec := get("/", refuse, htmlbind.WithAbsentLoad(signInRequired))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	expect(t, rec.Body.String(), []string{` + "`<p class=\"who\">nobody</p>`, `<p class=\"prefs\">prefs</p>`" + `}, []string{"rooms.create"})
}
`,
}

func TestOptionalLoadsServeSignedInAndSignedOut(t *testing.T) {
	saved := loadModule
	loadModule = optionalLoadModule
	dir := writeLoadModule(t)
	loadModule = saved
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
			return "/rooms", strings.HasPrefix(name, "rooms.")
		},
	})
	if err != nil {
		t.Fatalf("GenerateTree: %v", err)
	}
	if err := Write(result.Files); err != nil {
		t.Fatal(err)
	}

	var top Route
	for _, route := range result.Routes {
		if route.Path == "/" {
			top = route
		}
	}
	var loads []string
	for _, load := range top.Capabilities.Loads {
		entry := load.Name
		if load.Optional {
			entry += "?"
		}
		loads = append(loads, entry)
	}
	if got, want := strings.Join(loads, " "), "viewer? viewer? prefs? list"; got != want {
		t.Errorf("loads = %s, want %s", got, want)
	}
	guards := map[string]string{}
	for _, form := range top.Capabilities.Forms {
		guards[form.Handler] = strings.Join(form.Guards, ",")
	}
	if guards["rooms.create"] != "viewer" || guards["rooms.search"] != "" {
		t.Errorf("guards = %v", guards)
	}

	goCommand(t, dir, "vet", "./...")
	t.Log(goCommand(t, dir, "test", "-count=1", "-v", "./pages/..."))
}
