package htmlbind_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
	templatesql "github.com/shibukawa/tinybind-go/templates/sqlbind"
	"github.com/shibukawa/tinybind-go/templates/templatefmt"
)

const usersPath = "example.com/app/resources/users"

func goStruct(name string) htmlbind.GoType {
	return htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: usersPath, Name: name}
}

func scalar(kind htmlbind.GoKind) htmlbind.GoType { return htmlbind.GoType{Kind: kind} }

// usersResolver describes a small resources package: Get(GetInput) UserDetail
// and Teams(TeamsInput) TeamPage.
func usersResolver(importPath, function string) (htmlbind.LoadFunc, error) {
	if importPath != usersPath {
		return htmlbind.LoadFunc{}, errors.New("unknown package")
	}
	structs := map[string]htmlbind.GoStruct{
		goStruct("GetInput").Key(): {Fields: []htmlbind.GoField{
			{Name: "ID", Input: "id", Type: scalar(htmlbind.GoKindInt)},
			{Name: "Since", Input: "since", Type: htmlbind.GoType{Kind: htmlbind.GoKindUnsupported, Spelling: "time.Duration"}},
		}},
		goStruct("UserDetail").Key(): {Fields: []htmlbind.GoField{
			{Name: "Name", Input: "name", Type: scalar(htmlbind.GoKindString)},
			{Name: "Age", Input: "age", Type: htmlbind.GoType{Kind: htmlbind.GoKindUnsupported, Spelling: "int64"}},
		}},
		goStruct("TeamsInput").Key(): {Fields: []htmlbind.GoField{
			{Name: "UserID", Input: "userID", Type: scalar(htmlbind.GoKindInt)},
		}},
		goStruct("Team").Key(): {Fields: []htmlbind.GoField{{Name: "Name", Input: "name", Type: scalar(htmlbind.GoKindString)}}},
		goStruct("TeamPage").Key(): {Fields: []htmlbind.GoField{
			{Name: "Items", Input: "items", Type: htmlbind.GoType{Kind: htmlbind.GoKindSlice, Elem: &htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: usersPath, Name: "Team"}}},
		}},
	}
	switch function {
	case "Get":
		return htmlbind.LoadFunc{Input: goStruct("GetInput"), Output: goStruct("UserDetail"), Structs: structs}, nil
	case "Teams":
		return htmlbind.LoadFunc{Input: goStruct("TeamsInput"), Output: goStruct("TeamPage"), Structs: structs}, nil
	}
	return htmlbind.LoadFunc{}, errors.New("package users declares no " + function)
}

func generateLoads(t *testing.T, source string, options htmlbind.GenerateOptions) (htmlbind.Result, error) {
	t.Helper()
	options.Package = "pages"
	if options.LoadResolver == nil {
		options.LoadResolver = usersResolver
	}
	return htmlbind.GenerateModule("page.tb.html", []byte(source), options)
}

const loadHeader = "import \"example.com/app/resources/users\"\n\n"

func TestLoadLowersToOnePrologue(t *testing.T) {
	result, err := generateLoads(t, loadHeader+`load user = users.Get(id: id)
load teams = users.Teams(userID: id)

component List(): html {
<ul>{for team in teams.Items}<li>{team.Name}</li>{/for}</ul>
}

export component Page(id: int): html {
<h1>{user.Name}</h1><List />
}
`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	for _, want := range []string{
		"func planPageLoad(ctx context.Context, p PageParams) (planPageOpsLoads, error)",
		"htmlbind.Concurrent(ctx,",
		"in := users.GetInput{ID: p.Id}",
		"users.Teams(ctx, in)",
		"tinybindLoadTeams htmlbind.Loaded[users.TeamPage]",
		"renderList(renderListParams{tinybindLoadTeams: p.Teams})",
		"Preload: func(ctx context.Context, p PageParams) error",
		"planPageOps.ValErrCtx(",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source lacks %q\n%s", want, source)
		}
	}
	if len(result.Loads) != 2 || result.Loads[0].Name != "user" || result.Loads[0].ImportPath != usersPath {
		t.Errorf("Loads = %+v", result.Loads)
	}
}

func TestLoadDiagnostics(t *testing.T) {
	for name, tc := range map[string]struct {
		source string
		want   string
	}{
		"no import": {
			`load user = people.Get(id: id)
export component Page(id: int): html { <p>{user.Name}</p> }`,
			"no import is named people",
		},
		"unknown function": {
			loadHeader + `load user = users.Find(id: id)
export component Page(id: int): html { <p>{user.Name}</p> }`,
			"declares no Find",
		},
		"unknown field": {
			loadHeader + `load user = users.Get(userId: id)
export component Page(id: int): html { <p>{user.Name}</p> }`,
			`GetInput has no field set by userId; it takes "id", "since"`,
		},
		"unsettable field": {
			loadHeader + `load user = users.Get(since: id)
export component Page(id: int): html { <p>{user.Name}</p> }`,
			"GetInput.Since cannot be set from a template",
		},
		"wrong type": {
			loadHeader + `load user = users.Get(id: id)
export component Page(id: string): html { <p>{user.Name}</p> }`,
			"id expects int, got string",
		},
		"not a parameter": {
			loadHeader + `load user = users.Get(id: id)
export component Page(): html { <p>{user.Name}</p> }`,
			"load user reads id, which Page does not declare",
		},
		"reads another load": {
			loadHeader + `load user = users.Get(id: 1)
load teams = users.Teams(userID: user.Age)
export component Page(): html { <p>{user.Name}</p>{teams.Items[0].Name} }`,
			"reads user, another load",
		},
		"hidden field": {
			loadHeader + `load user = users.Get(id: 1)
export component Page(): html { <p>{user.Age}</p> }`,
			"field Age of users.UserDetail cannot be read from a template: its Go type is int64",
		},
		"never read": {
			loadHeader + `load user = users.Get(id: 1)
export component Page(): html { <p>hi</p> }`,
			"load user is never read",
		},
		"never evaluated": {
			loadHeader + `load user = users.Get(id: 1)
component Orphan(): html { <p>{user.Name}</p> }
export component Page(): html { <p>hi</p> }`,
			"load user is read only by components no exported component renders",
		},
		"shadowed by a parameter": {
			loadHeader + `load user = users.Get(id: 1)
export component Page(user: string): html { <p>{user}</p> }`,
			"parameter user shadows the load user",
		},
		"shadowed by a loop": {
			loadHeader + `load user = users.Get(id: 1)
export component Page(names: string[]): html { <p>{user.Name}</p>{for user in names}{user}{/for} }`,
			"loop variable user shadows the load user",
		},
		"not exported": {
			loadHeader + `load user = users.get(id: 1)
export component Page(): html { <p>{user.Name}</p> }`,
			"which is not exported",
		},
		"positional argument": {
			loadHeader + `load user = users.Get(1)
export component Page(): html { <p>{user.Name}</p> }`,
			"load arguments are named",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := generateLoads(t, tc.source, htmlbind.GenerateOptions{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestALoadNeedsAResolver(t *testing.T) {
	_, err := htmlbind.GenerateModule("page.tb.html", []byte(loadHeader+`load user = users.Get(id: 1)
export component Page(): html { <p>{user.Name}</p> }`), htmlbind.GenerateOptions{Package: "pages"})
	if err == nil || !strings.Contains(err.Error(), "no load resolver is configured") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRefsNeedNoResolver(t *testing.T) {
	refs, err := htmlbind.LoadRefs("page.tb.html", []byte(loadHeader+`load user = users.Get(id: 1)
export component Page(): html { <p>{user.Name}</p> }`))
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0].ImportPath != usersPath || refs[0].Function != "Get" {
		t.Fatalf("refs = %+v", refs)
	}
}

func TestLoadDeclarationsRoundTripThroughTheFormatter(t *testing.T) {
	source := loadHeader + "load user = users.Get(id:id+1,   )\n\nexport component Page(id: int): html {<p>{user.Name}</p>}\n"
	printed, err := templatefmt.Source("page.tb.html", []byte(source), templatefmt.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(printed), "load user = users.Get(id: id + 1)\n") {
		t.Fatalf("printed:\n%s", printed)
	}
}

func TestSQLTemplatesRefuseLoad(t *testing.T) {
	_, err := templatesql.Generate("query.tb.sql", []byte(loadHeader+"load user = users.Get(id: 1)\n"), templatesql.GenerateOptions{Package: "q", Dialect: "postgres"})
	if err == nil || !strings.Contains(err.Error(), "a SQL template cannot declare one") {
		t.Fatalf("error = %v", err)
	}
}

func TestExternalsWithoutContext(t *testing.T) {
	source := "external Format(value: string): string\nexternal Lookup(id: string): string\n\nexport component Page(id: string): html { <p>{Format(id)}{Lookup(id)}</p> }"
	options := htmlbind.GenerateOptions{Package: "pages", ContextExternals: map[string]bool{"Lookup": true}}
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options); err != nil {
		t.Fatalf("the option is off by default: %v", err)
	}
	options.ExternalsWithoutContext = true
	_, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options)
	if err == nil || !strings.Contains(err.Error(), "page.tb.html:2:1: external Lookup takes a context.Context") {
		t.Fatalf("error = %v", err)
	}
	options.ContextExternals = nil
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options); err != nil {
		t.Fatalf("a context-free external was refused: %v", err)
	}
}

// TestExternalsWithoutContextKeepsLiveExternals: a live feed is not a
// one-shot read a load could replace, so the option leaves it alone, context
// and all, while still refusing a plain context-taking external beside it.
func TestExternalsWithoutContextKeepsLiveExternals(t *testing.T) {
	source := "external live MemoCount(): int\n\nexport component Page(): html {\n{await count = MemoCount()}<p>{count} memos</p>{fallback}<p>...</p>{/await}\n}"
	options := htmlbind.GenerateOptions{Package: "pages", ExternalsWithoutContext: true}
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options); err != nil {
		t.Fatalf("a live external was refused: %v", err)
	}
	options.ContextExternals = map[string]bool{"MemoCount": true}
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options); err != nil {
		t.Fatalf("a live external named in ContextExternals was refused: %v", err)
	}
	source = "external Lookup(id: string): string\n" + source
	options.ContextExternals["Lookup"] = true
	_, err := htmlbind.GenerateModule("page.tb.html", []byte(source), options)
	if err == nil || !strings.Contains(err.Error(), "page.tb.html:1:1: external Lookup takes a context.Context, and this project reads data only through load") {
		t.Fatalf("error = %v", err)
	}
}

const operationForm = `export component Page(id: int): html {
<form server-action="users.retire">
<input type="hidden" name="id" value={id}>
{if id > 0}<textarea name="reason" required></textarea>{/if}
<button name="go" type="submit">Retire</button>
</form>
}`

func TestAnOperationIDNeedsTheResolvedMode(t *testing.T) {
	_, err := htmlbind.GenerateModule("page.tb.html", []byte(operationForm), htmlbind.GenerateOptions{Package: "pages",
		ServerActionResolver: func(string) (string, bool) { return "/x", true }})
	if err == nil || !strings.Contains(err.Error(), "must be an exported Go function name") {
		t.Fatalf("error = %v", err)
	}
}

func TestAnOperationIDResolvesThroughTheResolverAlone(t *testing.T) {
	options := htmlbind.GenerateOptions{
		Package:           "pages",
		ServerActionNames: htmlbind.ActionNamesResolved,
		// A map entry or refusal of the same spelling is not consulted.
		ServerActions:        map[string]string{"users.retire": "/wrong"},
		ServerActionRefusals: map[string]string{"users.retire": "refused"},
		ServerActionResolver: func(name string) (string, bool) { return "/users/7", name == "users.retire" },
	}
	result, err := htmlbind.GenerateModule("page.tb.html", []byte(operationForm), options)
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	for _, want := range []string{`data-tb-action=\"/users/7\" method=\"post\"`, `name=\"_action\" value=\"users.retire\"`, `CSRFField(`} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source lacks %s\n%s", want, source)
		}
	}
	if len(result.ActionRefs) != 1 {
		t.Fatalf("refs = %+v", result.ActionRefs)
	}
	ref := result.ActionRefs[0]
	if !ref.Operation || ref.Handler != "users.retire" || ref.FieldsIncomplete {
		t.Errorf("ref = %+v", ref)
	}
	got := []string{}
	for _, field := range ref.Fields {
		got = append(got, field.Element+":"+field.Name+":"+field.Type+":"+map[bool]string{true: "required", false: "optional"}[field.Required]+
			map[bool]string{true: ":conditional", false: ""}[field.Conditional])
	}
	want := "input:id:hidden:optional textarea:reason::required:conditional button:go:submit:optional"
	if strings.Join(got, " ") != want {
		t.Errorf("fields = %s, want %s", strings.Join(got, " "), want)
	}

	options.ServerActionResolver = func(string) (string, bool) { return "", false }
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(operationForm), options); err == nil || !strings.Contains(err.Error(), `no operation "users.retire" was resolved`) {
		t.Fatalf("error = %v", err)
	}
	options.ServerActionResolver = nil
	if _, err := htmlbind.GenerateModule("page.tb.html", []byte(operationForm), options); err == nil || !strings.Contains(err.Error(), "only ServerActionResolver can resolve") {
		t.Fatalf("error = %v", err)
	}
}

func TestAGoHandlerKeepsItsRulesInTheResolvedMode(t *testing.T) {
	source := `export component Page(): html { <form server-action="Rename"><input name="title"></form> }`
	result, err := htmlbind.GenerateModule("page.tb.html", []byte(source), htmlbind.GenerateOptions{
		Package:               "pages",
		ServerActionNames:     htmlbind.ActionNamesResolved,
		ServerActions:         map[string]string{"Rename": "/_action/abc/Rename"},
		ServerActionSelectors: map[string]string{"Rename": "abc/Rename"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.GoSource), `value=\"abc/Rename\"`) || result.ActionRefs[0].Operation {
		t.Errorf("a Go handler lost its selector or was reported as an operation\n%s", result.GoSource)
	}
}

// A required async parameter is still checked by the plan, before anything is
// written, when the body runs inside the load prologue's scope.
func TestALoadingComponentKeepsItsParameterChecks(t *testing.T) {
	result, err := generateLoads(t, loadHeader+`load user = users.Get(id: id)
type Order { title: string }
export component Page(id: int, orders: async Order[]): html {
<h1>{user.Name}</h1>
{await list = orders}{for order in list}<p>{order.title}</p>{/for}{fallback}<p>…</p>{/await}
}`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	if !strings.Contains(source, "Check: func(p PageParams) error {") || !strings.Contains(source, "if !p.Orders.IsSet() {") {
		t.Errorf("the plan check was lost inside the load scope\n%s", source)
	}
}
