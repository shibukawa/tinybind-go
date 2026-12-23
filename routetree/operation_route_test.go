package routetree

import (
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// operationPage is /users/{id} whose layout and page name operations: the
// layout's form names users.rename, the page's forms name users.retire and
// users.rename again, and a bare button names users.ban.
func operationPage() (Route, Analysis) {
	users, analysis := templateOnly("/users/{id}", "users/id_", "id_", "example.com/m/pages/users/id_",
		[]Segment{{Name: "id"}}, []Value{{Name: "id", Type: "string"}})
	users.Capabilities = PageCapabilities{
		Actions: []string{"users.rename", "users.retire", "users.ban"},
		Forms: []htmlbind.ActionRef{
			{Handler: "users.rename", Operation: true, Element: "form"},
			{Handler: "users.retire", Operation: true, Element: "form"},
			{Handler: "users.rename", Operation: true, Element: "form"},
			{Handler: "users.ban", Operation: true, Element: "button"},
		},
	}
	return users, analysis
}

func operationEmitter() *Emitter {
	e := NewEmitter()
	e.Symbols.DispatchOperations = "DispatchOperations"
	return e
}

func TestRegistryCollectsTheFormOperationsOfARoute(t *testing.T) {
	users, analysis := operationPage()
	model, err := NewEmitter().registryModel(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	route := model.Routes[0]
	// Deduplicated, in capability order, and without the button: it has no
	// native submit for the page POST to serve.
	if got := strings.Join(route.Operations, " "); got != "users.rename users.retire" {
		t.Errorf("Operations = %q", got)
	}
	if route.PostPattern != "POST /users/{id}" {
		t.Errorf("PostPattern = %q", route.PostPattern)
	}
}

func TestRegistrySendsAnOperationSelectorToDispatchOperations(t *testing.T) {
	users, analysis := operationPage()
	actions := []Action{{
		Name: "Retire", RelDir: "users/id_", Package: "id_",
		ImportPath: "example.com/m/pages/users/id_",
		Hash:       "d71506d06c1e", Path: "/_action/d71506d06c1e/Retire",
		NativeForm: true,
	}}
	source, err := operationEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, actions)
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}
	out := string(source)
	// One POST serves the Go handler form and the operation forms together.
	if n := strings.Count(out, `mux.HandleFunc("POST /users/{id}"`); n != 1 {
		t.Errorf("the page POST is registered %d times:\n%s", n, out)
	}
	mustContain(t, out,
		`case "d71506d06c1e/Retire":`,
		"httpbind.DispatchAction(w, r, id_.Retire)",
		`httpbind.DispatchOperations(w, r, "users.rename", "users.retire")`,
	)
	if strings.Contains(out, "unknown_action") {
		t.Errorf("an operation page kept the unknown_action default:\n%s", out)
	}
}

func TestRegistryRoutesAnOperationOnlyPage(t *testing.T) {
	users, analysis := operationPage()
	source, err := operationEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, nil)
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}
	out := string(source)
	mustContain(t, out,
		`mux.HandleFunc("POST /users/{id}"`,
		`httpbind.DispatchOperations(w, r, "users.rename", "users.retire")`,
	)
}

func TestRegistryKeepsUnknownActionWithoutDispatchOperations(t *testing.T) {
	// A framework that does not set the symbol still gets the page POST, which
	// now answers unknown_action where it answered 405, and nothing else moves.
	users, analysis := operationPage()
	source, err := NewEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, nil)
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}
	out := string(source)
	mustContain(t, out, `mux.HandleFunc("POST /users/{id}"`, `Code: "unknown_action"`)
	if strings.Contains(out, "DispatchOperations") {
		t.Errorf("an unset symbol was emitted:\n%s", out)
	}
}

func TestRegistryKeepsUnknownActionOnAPageWithoutOperations(t *testing.T) {
	// The symbol only changes pages whose forms name operations, so a Go-handler
	// page regenerates unchanged when a framework sets it.
	users, analysis := templateOnly("/users/{id}", "users/id_", "id_", "example.com/m/pages/users/id_",
		[]Segment{{Name: "id"}}, []Value{{Name: "id", Type: "string"}})
	actions := []Action{{
		Name: "Rename", RelDir: "users/id_", Package: "id_",
		ImportPath: "example.com/m/pages/users/id_",
		Hash:       "00369cf962b6", Path: "/_action/00369cf962b6/Rename",
		NativeForm: true,
	}}
	with, err := operationEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, actions)
	if err != nil {
		t.Fatal(err)
	}
	without, err := NewEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, actions)
	if err != nil {
		t.Fatal(err)
	}
	if string(with) != string(without) {
		t.Errorf("setting DispatchOperations changed a page naming no operation:\n%s", with)
	}
}

func TestRegistryLeavesAButtonOnlyOperationWithNoPagePost(t *testing.T) {
	users, analysis := templateOnly("/users/{id}", "users/id_", "id_", "example.com/m/pages/users/id_",
		[]Segment{{Name: "id"}}, []Value{{Name: "id", Type: "string"}})
	users.Capabilities = PageCapabilities{
		Actions: []string{"users.ban"},
		Forms:   []htmlbind.ActionRef{{Handler: "users.ban", Operation: true, Element: "button"}},
	}
	source, err := operationEmitter().Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := string(source); strings.Contains(out, `mux.HandleFunc("POST /users/{id}"`) {
		t.Errorf("a button-only operation claimed the page pattern:\n%s", out)
	}
}

func TestFastHTTPRegistryPassesOperationsAfterTheContext(t *testing.T) {
	users, analysis := operationPage()
	e := NewFastHTTPEmitter("")
	e.Symbols.DispatchOperations = "DispatchOperations"
	source, err := e.Registry(&Tree{Routes: []Route{users}}, "pages", []Analysis{analysis}, nil, nil)
	if err != nil {
		t.Fatalf("Registry: %v", err)
	}
	mustContain(t, string(source), `httpbind.DispatchOperations(ctx, "users.rename", "users.retire")`)
}
