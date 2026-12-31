package htmlbind_test

import (
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
	"github.com/shibukawa/tinybind-go/templates/templatefmt"
)

func TestAnOptionalLoadNarrowsInsideItsPresenceTest(t *testing.T) {
	result, err := generateLoads(t, loadHeader+`load user? = users.Get(id: id)

component Who(): html {
{if not user}<a href="/login">Sign in</a>{else}<b>{user.Name}</b>{/if}
}

export component Page(id: int): html {
{if user}<h1>{user.Name}</h1>{/if}<Who />
}
`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	source := string(result.GoSource)
	for _, want := range []string{
		"value.User, err = htmlbind.LoadOptional(ctx, \"user\", \"example.com/app/resources/users.Get\"",
		"func(ctx context.Context) (users.UserDetail, error)",
		"User htmlbind.Loaded[*users.UserDetail]",
		"return p.User.Value != nil",
		"return p.tinybindLoadUser.Value == nil",
		"return *p.tinybindLoadUser.Value",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated source lacks %q\n%s", want, source)
		}
	}
	if len(result.Loads) != 1 || !result.Loads[0].Optional {
		t.Errorf("Loads = %+v", result.Loads)
	}
}

func TestAPresenceTestWorksForAnyOptionalValue(t *testing.T) {
	_, err := htmlbind.GenerateModule("page.tb.html", []byte(`type User { name: string, nickname: string? }

component Card(user: User?): html {
{if user}<p>{user.name}</p>{if user.nickname}<i>nicknamed</i>{/if}{/if}
}

export component Page(user: User?): html { <Card user={user} /> }
`), htmlbind.GenerateOptions{Package: "pages"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOptionalLoadDiagnostics(t *testing.T) {
	for name, tc := range map[string]struct {
		source string
		want   string
	}{
		"read outside the test": {
			loadHeader + `load user? = users.Get(id: 1)
export component Page(): html { <p>{user.Name}</p> }`,
			"member access on optional users.UserDetail?; read it inside {if user}, where it is present",
		},
		"read in the absent branch": {
			loadHeader + `load user? = users.Get(id: 1)
export component Page(): html { {if user}<p>hi</p>{else}<p>{user.Name}</p>{/if} }`,
			"member access on optional users.UserDetail?",
		},
		"a bool? condition": {
			`export component Page(flag: bool?): html { {if flag}<p>on</p>{/if} }`,
			"if condition is bool?",
		},
		"a non-bool condition": {
			`export component Page(count: int): html { {if count}<p>on</p>{/if} }`,
			"if condition must be bool, or an optional value to test for presence",
		},
		"a storing component evaluating it": {
			loadHeader + `load user? = users.Get(id: 1)
@cache(ttl: "1m")
export component Page(): html { {if user}<p>{user.Name}</p>{/if} }`,
			"@cache component Page evaluates the optional load user",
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

func TestAStoringComponentHandedAnOptionalLoadKeysOnIt(t *testing.T) {
	result, err := generateLoads(t, loadHeader+`load user? = users.Get(id: 1)

@cache(ttl: "1m")
component Badge(): html { {if user}<b>{user.Name}</b>{/if} }

export component Page(): html { <Badge /> }
`, htmlbind.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.GoSource), "htmlbind.KeyString(p.tinybindLoadUser.Key)") {
		t.Errorf("the cached component does not key on the load:\n%s", result.GoSource)
	}
}

func TestOptionalLoadRefsAndFormatting(t *testing.T) {
	source := loadHeader + "load user ? = users.Get(id: 1)\n\nexport component Page(): html {{if user}<p>{user.Name}</p>{/if}}\n"
	refs, err := htmlbind.LoadRefs("page.tb.html", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || !refs[0].Optional {
		t.Fatalf("refs = %+v", refs)
	}
	printed, err := templatefmt.Source("page.tb.html", []byte(source), templatefmt.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(printed), "load user? = users.Get(id: 1)\n") {
		t.Fatalf("printed:\n%s", printed)
	}
}

func TestAFormReportsThePresenceTestsAroundIt(t *testing.T) {
	refs, err := htmlbind.ActionRefs("page.tb.html", []byte(loadHeader+`load user? = users.Get(id: 1)

export component Page(): html {
{if user}{if user.Name == ""}<p>x</p>{/if}<form server-action="Retire" method="post"><button>go</button></form>{/if}
{if not user}{else}<form server-action="Rename" method="post"><button>go</button></form>{/if}
<form server-action="Search" method="post"><button>go</button></form>
}
`), htmlbind.WithAnalysisLoads(usersResolver))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, ref := range refs {
		got[ref.Handler] = strings.Join(ref.Guards, ",")
	}
	if got["Retire"] != "user" || got["Rename"] != "user" || got["Search"] != "" {
		t.Fatalf("guards = %v", got)
	}
}
