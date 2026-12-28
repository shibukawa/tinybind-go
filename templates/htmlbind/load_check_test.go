package htmlbind_test

import (
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// checkedResolver describes users.Search, whose input carries check and enum
// tags the way a resource shared with MCP does.
func checkedResolver(tags map[string]string) htmlbind.LoadResolver {
	return func(importPath, function string) (htmlbind.LoadFunc, error) {
		field := func(name, input string, kind htmlbind.GoKind) htmlbind.GoField {
			return htmlbind.GoField{Name: name, Input: input, Type: scalar(kind), Tag: tags[name]}
		}
		structs := map[string]htmlbind.GoStruct{
			goStruct("SearchInput").Key(): {Fields: []htmlbind.GoField{
				field("ID", "id", htmlbind.GoKindInt),
				field("Query", "q", htmlbind.GoKindString),
				field("Sort", "sort", htmlbind.GoKindString),
				{Name: "Cursor", Input: "cursor", Type: htmlbind.GoType{Kind: htmlbind.GoKindPointer, Elem: &htmlbind.GoType{Kind: htmlbind.GoKindString}}, Tag: tags["Cursor"]},
			}},
			goStruct("UserDetail").Key(): {Fields: []htmlbind.GoField{{Name: "Name", Input: "name", Type: scalar(htmlbind.GoKindString)}}},
		}
		return htmlbind.LoadFunc{Input: goStruct("SearchInput"), Output: goStruct("UserDetail"), Structs: structs}, nil
	}
}

func generateChecked(t *testing.T, load string, tags map[string]string) (string, error) {
	t.Helper()
	result, err := generateLoads(t, loadHeader+load+`

export component Page(id: int, q: string, cursor: string?): html {
<h1>{user.Name}</h1>
}
`, htmlbind.GenerateOptions{LoadResolver: checkedResolver(tags)})
	return string(result.GoSource), err
}

func TestALoadChecksItsInputBeforeCallingIt(t *testing.T) {
	source, err := generateChecked(t, `load user = users.Search(id: id, q: q, sort: "asc", cursor: cursor)`, map[string]string{
		"ID":     `check:"min=1,max=100"`,
		"Query":  `check:"required,minlen=2,email,pattern=^[a-z@.]+$"`,
		"Sort":   `enum:"asc,desc"`,
		"Cursor": `check:"required"`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"regexp"`,
		`var tinybindLoadPatternUserQuery = regexp.MustCompile("^[a-z@.]+$")`,
		`if float64(in.ID) < 1 {`,
		`htmlbind.InputField("id", "must be >= 1")`,
		`if float64(in.ID) > 100 {`,
		`if in.Query == "" {`,
		`htmlbind.InputField("q", "required")`,
		`if len(in.Query) < 2 {`,
		`if !htmlbind.CheckEmail(in.Query) {`,
		`if !tinybindLoadPatternUserQuery.MatchString(in.Query) {`,
		`if in.Cursor == nil {`,
		`if err = htmlbind.InvalidLoadInput("user", "example.com/app/resources/users.Search", invalid); err == nil {`,
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source lacks %q:\n%s", want, source)
		}
	}
	// A literal is checked once, at generation, not on every render.
	if strings.Contains(source, `in.Sort !=`) {
		t.Errorf("a literal argument was checked at run time:\n%s", source)
	}
	if strings.Index(source, "InvalidLoadInput") > strings.Index(source, "htmlbind.Load(") {
		t.Errorf("the callee is reached before its input is checked:\n%s", source)
	}
}

func TestALoadWithoutCheckedFieldsGeneratesNoCheck(t *testing.T) {
	source, err := generateChecked(t, `load user = users.Search(id: id)`, map[string]string{"Query": `check:"minlen=2"`})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(source, "invalid") || strings.Contains(source, `"regexp"`) {
		t.Errorf("an unset field without required was checked:\n%s", source)
	}
}

func TestALoadInputCheckRefusesAtGeneration(t *testing.T) {
	cases := []struct {
		name, load string
		tags       map[string]string
		want       string
	}{
		{"literal below min", `load user = users.Search(id: 0)`, map[string]string{"ID": `check:"min=1"`},
			"load user: id must be >= 1; SearchInput.ID refuses the value written here"},
		{"literal outside enum", `load user = users.Search(sort: "up")`, map[string]string{"Sort": `enum:"asc,desc"`},
			"load user: sort must be one of: asc, desc; SearchInput.Sort refuses the value written here"},
		{"empty required literal", `load user = users.Search(q: "")`, map[string]string{"Query": `check:"required"`},
			"load user: q required"},
		{"null required pointer", `load user = users.Search(cursor: null)`, map[string]string{"Cursor": `check:"required"`},
			"load user: cursor required"},
		{"required field left unset", `load user = users.Search(id: id)`, map[string]string{"Query": `check:"required"`},
			`load user: SearchInput.Query is required (check:"required"), so the load must set q`},
		{"rule for another type", `load user = users.Search(id: id)`, map[string]string{"ID": `check:"minlen=1"`},
			"load user: SearchInput.ID: check: minlen/maxlen/len only apply to string, not int"},
		{"value rule on a pointer", `load user = users.Search(id: id)`, map[string]string{"Cursor": `check:"minlen=1"`},
			"load user: SearchInput.Cursor: check: only required applies to a *string field"},
		{"enum value of the wrong type", `load user = users.Search(id: id)`, map[string]string{"ID": `enum:"one"`},
			`load user: SearchInput.ID: enum: invalid value "one" for int`},
		{"unknown rule", `load user = users.Search(id: id)`, map[string]string{"ID": `check:"positive"`},
			`load user: SearchInput.ID: check: unknown rule "positive"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := generateChecked(t, tc.load, tc.tags)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// usersTypes answers the structs usersResolver describes by name, which is
// what a TypeResolver reads from the package.
func usersTypes(importPath, name string) (htmlbind.GoType, map[string]htmlbind.GoStruct, error) {
	fn, err := usersResolver(importPath, "Get")
	if err != nil {
		return htmlbind.GoType{}, nil, err
	}
	if _, ok := fn.Structs[goStruct(name).Key()]; !ok {
		return htmlbind.GoType{}, nil, errorString("package users declares no type " + name)
	}
	return goStruct(name), fn.Structs, nil
}

type errorString string

func (e errorString) Error() string { return string(e) }

const liveOfImportedType = loadHeader + `external live Watch(id: int): users.UserDetail

export component Page(id: int): html {
{await user = Watch(id)}<p>{user.Name}</p>{fallback}<p>waiting</p>{/await}
}
`

func TestALiveExternalYieldsAnImportedType(t *testing.T) {
	result, err := generateLoads(t, liveOfImportedType, htmlbind.GenerateOptions{TypeResolver: usersTypes})
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	for _, want := range []string{`users "example.com/app/resources/users"`, "User  users.UserDetail", "return p.User.Name"} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source lacks %q:\n%s", want, source)
		}
	}
}

func TestAnImportedTypeNeedsATypeResolver(t *testing.T) {
	_, err := generateLoads(t, liveOfImportedType, htmlbind.GenerateOptions{})
	if err == nil || !strings.Contains(err.Error(), "type users.UserDetail: no type resolver is configured") {
		t.Fatalf("error = %v", err)
	}
	_, err = generateLoads(t, strings.Replace(liveOfImportedType, "users.UserDetail", "users.Missing", 1), htmlbind.GenerateOptions{TypeResolver: usersTypes})
	if err == nil || !strings.Contains(err.Error(), "type users.Missing: package users declares no type Missing") {
		t.Fatalf("error = %v", err)
	}
	// An alias nothing imports is not asked about at all.
	_, err = generateLoads(t, strings.Replace(liveOfImportedType, "users.UserDetail", "teams.Team", 1), htmlbind.GenerateOptions{TypeResolver: usersTypes})
	if err == nil || !strings.Contains(err.Error(), "unknown type teams.Team") {
		t.Fatalf("error = %v", err)
	}
}

func TestAnImportedTypeNamesItsFieldsInParametersAndExternals(t *testing.T) {
	result, err := generateLoads(t, loadHeader+`external Lookup(id: int): users.TeamPage
external Label(team: users.Team): string

component Row(team: users.Team): html { <li>{Label(team)}</li> }

export component Page(id: int): html {
{val page = Lookup(id)}
<ul>{for team in page.Items}<Row team={team} />{/for}</ul>
}
`, htmlbind.GenerateOptions{TypeResolver: usersTypes})
	if err != nil {
		t.Fatal(err)
	}
	if source := string(result.GoSource); !strings.Contains(source, "Team users.Team") {
		t.Errorf("the parameter is not typed by the imported struct:\n%s", source)
	}
}

func TestAURLExternalImportsOnlyWhatItSpells(t *testing.T) {
	result, err := generateLoads(t, `external Link(id: int): url
external Show(link: url): string

export component Page(id: int): html { <p>{Show(Link(id))}</p> }
`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if source := string(result.GoSource); strings.Contains(source, `"net/url"`) {
		t.Errorf("net/url is imported though nothing spells it:\n%s", source)
	}
	result, err = generateLoads(t, `external Link(id: int): url

export component Page(id: int): html { <a href={Link(id)}>x</a> }
`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	// String has a pointer receiver, so a call result is copied to a variable.
	if !strings.Contains(source, "func(u url.URL) string { return u.String() }(Link(p.Id))") || !strings.Contains(source, `"net/url"`) {
		t.Errorf("a url result is not rendered through a variable:\n%s", source)
	}
}
