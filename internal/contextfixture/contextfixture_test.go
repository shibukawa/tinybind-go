// Package contextfixture is a route tree whose directories carry contexts,
// generated end to end and served both as pages and as fragments.
package contextfixture

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/httpbind"
	"github.com/shibukawa/tinybind-go/internal/contextfixture/pages"
	"github.com/shibukawa/tinybind-go/internal/contextfixture/site"
	"github.com/shibukawa/tinybind-go/routetree"
)

func options() routetree.GenerateOptions {
	return routetree.GenerateOptions{
		Config:      routetree.Config{Root: "pages", ImportBase: "github.com/shibukawa/tinybind-go/internal/contextfixture/pages"},
		RootPackage: "pages",
	}
}

// TestGeneratedFilesAreUpToDate keeps the committed output honest. Set REGEN=1
// to rewrite it after an intentional change.
func TestGeneratedFilesAreUpToDate(t *testing.T) {
	result, err := routetree.GenerateTree(options())
	if err != nil {
		t.Fatalf("GenerateTree: %v", err)
	}
	if os.Getenv("REGEN") != "" {
		if err := routetree.Write(result.Files); err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, file := range result.Files {
		committed, err := os.ReadFile(file.Path)
		if err != nil {
			t.Errorf("%s: %v", file.Path, err)
			continue
		}
		if string(committed) != string(file.Source) {
			t.Errorf("%s is stale; rerun with REGEN=1.\n--- emitted ---\n%s", file.Path, file.Source)
		}
	}
}

func TestRoutesReportTheirContexts(t *testing.T) {
	result, err := routetree.GenerateTree(options())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, route := range result.Routes {
		var dirs []string
		for _, c := range route.Contexts {
			dirs = append(dirs, "/"+c.RelDir)
		}
		got[route.Path] = strings.Join(dirs, " ")
	}
	want := map[string]string{
		"/":                    "/",
		"/about":               "/",
		"/orgs/{org}/projects": "/ /orgs/org_",
		"/raw":                 "/",
	}
	for path, dirs := range want {
		if got[path] != dirs {
			t.Errorf("%s: contexts %q, want %q", path, got[path], dirs)
		}
	}
}

// serve stands in for an authenticating middleware in front of the mux.
func serve(t *testing.T, user, target string) (*httptest.ResponseRecorder, *site.Trace) {
	t.Helper()
	trace := &site.Trace{}
	request := httptest.NewRequest(http.MethodGet, target, nil)
	ctx := site.WithTrace(request.Context(), trace)
	if user != "" {
		ctx = site.WithUser(ctx, user)
	}
	rec := httptest.NewRecorder()
	pages.NewServeMux().ServeHTTP(rec, request.WithContext(ctx))
	return rec, trace
}

func TestPageAndLayoutsReadTheirContexts(t *testing.T) {
	rec, trace := serve(t, "ann", "/orgs/acme/projects?q=open")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<header>signed in as ann</header>",
		"<nav>ACME for ann</nav>",
		"<h1>projects of acme</h1>",
		`<p class="greeting">welcome to ACME, ann</p>`,
		`<p class="query">open</p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	if got := strings.Join(trace.Steps, ", "); got != "context /, context orgs/org_, load greeting" {
		t.Errorf("order = %s", got)
	}
}

func TestAPageReadsTheNearestContextAbove(t *testing.T) {
	rec, _ := serve(t, "root", "/about")
	if !strings.Contains(rec.Body.String(), "<p>admin</p>") {
		t.Errorf("the root context did not reach /about:\n%s", rec.Body)
	}
}

func TestAContextErrorEndsTheRenderBeforeAnyByte(t *testing.T) {
	rec, trace := serve(t, "ann", "/orgs/missing/projects")
	if rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<header>") {
		t.Errorf("a layout rendered after its context failed:\n%s", rec.Body)
	}
	for _, step := range trace.Steps {
		if step == "load greeting" {
			t.Error("a load ran after a context failed")
		}
	}
	if rec, _ := serve(t, "mallory", "/"); rec.Code != http.StatusForbidden {
		t.Errorf("root context refusal: status %d", rec.Code)
	}
}

func TestAContextRedirectIsARedirect(t *testing.T) {
	rec, _ := serve(t, "", "/about")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	rec, _ = serve(t, "ann", "/orgs/old/projects")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/orgs/new/projects" {
		t.Errorf("status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestARouteWithItsOwnHandlerRunsNoContext(t *testing.T) {
	rec, trace := serve(t, "", "/raw")
	if rec.Code != http.StatusOK || rec.Body.String() != "raw" || len(trace.Steps) != 0 {
		t.Errorf("status %d, body %q, trace %v", rec.Code, rec.Body, trace.Steps)
	}
}

func fragment(user, path string) (string, *site.Trace, error) {
	trace := &site.Trace{}
	ctx := site.WithUser(site.WithTrace(context.Background(), trace), user)
	var buf bytes.Buffer
	err := pages.RenderFragment(ctx, &buf, path)
	return buf.String(), trace, err
}

func TestRenderFragmentIsThePageAlone(t *testing.T) {
	body, trace, err := fragment("ann", "/orgs/acme/projects?q=open")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<h1>projects of acme</h1>", `<p class="greeting">welcome to ACME, ann</p>`, `<p class="query">open</p>`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	for _, chrome := range []string{"<header>", "<nav>", "<html", "<!DOCTYPE", "<section>"} {
		if strings.Contains(body, chrome) {
			t.Errorf("a fragment carries layout chrome %q:\n%s", chrome, body)
		}
	}
	if got := strings.Join(trace.Steps, ", "); got != "context /, context orgs/org_, load greeting" {
		t.Errorf("order = %s", got)
	}
}

func TestRenderFragmentErrors(t *testing.T) {
	statusOf := func(err error) int {
		if httpErr, ok := httpbind.AsHTTPError(err); ok {
			return httpErr.Status
		}
		return 0
	}
	if _, _, err := fragment("ann", "/nowhere"); statusOf(err) != http.StatusNotFound {
		t.Errorf("unknown path: %v", err)
	}
	body, _, err := fragment("ann", "/orgs/missing/projects")
	if statusOf(err) != http.StatusNotFound || body != "" {
		t.Errorf("context failure: %v, wrote %q", err, body)
	}
	if _, _, err := fragment("", "/"); err == nil {
		t.Error("a context redirect did not end the fragment")
	} else if httpErr, ok := httpbind.AsHTTPError(err); !ok || httpErr.Location != "/login" {
		t.Errorf("redirect: %v", err)
	}
	if _, _, err := fragment("ann", "/raw"); !errors.Is(err, httpbind.ErrNoFragment) {
		t.Errorf("handler route: %v", err)
	}
}
