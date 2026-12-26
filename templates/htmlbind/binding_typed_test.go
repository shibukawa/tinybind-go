package htmlbind_test

import (
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

// sessionBinding is a typed binding carrying a struct of another package, the
// shape a route tree's directory context hands its templates.
func sessionBinding(refusal string) htmlbind.ImplicitBinding {
	session := htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: "example.com/app/site", Name: "Session"}
	return htmlbind.ImplicitBinding{
		Name: "context",
		Value: &htmlbind.BindingValue{
			Key:  "users",
			Type: session,
			Structs: map[string]htmlbind.GoStruct{
				session.Key(): {Fields: []htmlbind.GoField{
					{Name: "UserID", Type: htmlbind.GoType{Kind: htmlbind.GoKindString}},
					{Name: "Admin", Type: htmlbind.GoType{Kind: htmlbind.GoKindBool}},
					{Name: "Raw", Type: htmlbind.GoType{Kind: htmlbind.GoKindUnsupported, Spelling: "map[string]int"}},
				}},
			},
			Refusal: refusal,
		},
	}
}

func TestTypedBindingReadsAField(t *testing.T) {
	t.Parallel()
	out, err := htmlbind.Generate("p.tb.html",
		[]byte(`export component Page(): html {<p>{context.UserID}</p>{if context.Admin}<b>admin</b>{/if}}`),
		htmlbind.GenerateOptions{ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("")}})
	if err != nil {
		t.Fatalf("generate failed: %v", err)
	}
	source := string(out)
	if !strings.Contains(source, `htmlbind.BindingValue[site.Session](ctx, "users").UserID`) {
		t.Fatalf("the field read does not lower to the binding value:\n%s", source)
	}
	if !strings.Contains(source, `"example.com/app/site"`) {
		t.Fatalf("the value's package was not imported:\n%s", source)
	}
}

func TestTypedBindingOfTheOwnPackageIsSpelledBare(t *testing.T) {
	t.Parallel()
	binding := sessionBinding("")
	out, err := htmlbind.Generate("p.tb.html",
		[]byte(`export component Page(): html {<p>{context.UserID}</p>}`),
		htmlbind.GenerateOptions{Package: "site", ImportPath: "example.com/app/site", ImplicitBindings: []htmlbind.ImplicitBinding{binding}})
	if err != nil {
		t.Fatalf("generate failed: %v", err)
	}
	source := string(out)
	if !strings.Contains(source, `htmlbind.BindingValue[Session](ctx, "users")`) {
		t.Fatalf("a type of the generated package was qualified:\n%s", source)
	}
	if strings.Contains(source, `"example.com/app/site"`) {
		t.Fatalf("the generated package imports itself:\n%s", source)
	}
}

func TestTypedBindingReportsWhatItReads(t *testing.T) {
	t.Parallel()
	options := htmlbind.GenerateOptions{ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("")}}
	read, err := htmlbind.GenerateModule("p.tb.html", []byte(`export component Page(): html {<p>{context.UserID}</p>}`), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Bindings) != 1 || read.Bindings[0] != "context" {
		t.Errorf("Bindings = %v, want [context]", read.Bindings)
	}
	unread, err := htmlbind.GenerateModule("p.tb.html", []byte(`export component Page(): html {<p>hi</p>}`), options)
	if err != nil {
		t.Fatal(err)
	}
	if len(unread.Bindings) != 0 {
		t.Errorf("Bindings = %v for a template reading none", unread.Bindings)
	}
}

func TestTypedBindingHidesAnUnsupportedField(t *testing.T) {
	t.Parallel()
	_, err := htmlbind.Generate("p.tb.html", []byte(`export component Page(): html {<p>{context.Raw}</p>}`),
		htmlbind.GenerateOptions{ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("")}})
	if err == nil || !strings.Contains(err.Error(), "map[string]int") {
		t.Fatalf("err = %v, want the unsupported field's Go type named", err)
	}
}

func TestTypedBindingRefusalIsReportedAtTheRead(t *testing.T) {
	t.Parallel()
	options := htmlbind.GenerateOptions{ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("declare Session elsewhere")}}
	_, err := htmlbind.Generate("p.tb.html", []byte(`export component Page(): html {<p>{context.UserID}</p>}`), options)
	if err == nil || !strings.Contains(err.Error(), "declare Session elsewhere") {
		t.Fatalf("err = %v, want the refusal", err)
	}
	out, err := htmlbind.Generate("p.tb.html", []byte(`export component Page(): html {<p>hi</p>}`), options)
	if err != nil {
		t.Fatalf("a template not reading a refused binding failed: %v", err)
	}
	if strings.Contains(string(out), "example.com/app/site") {
		t.Fatalf("a refused binding still imported its package:\n%s", out)
	}
}

func TestTypedBindingCannotBeWrittenWhole(t *testing.T) {
	t.Parallel()
	_, err := htmlbind.Generate("p.tb.html", []byte(`export component Page(): html {<p>{context}</p>}`),
		htmlbind.GenerateOptions{ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("")}})
	if err == nil {
		t.Fatal("a record binding was interpolated into markup")
	}
}

func TestTypedBindingFeedsALoadArgument(t *testing.T) {
	t.Parallel()
	source := `import "example.com/app/users"

load user = users.Get(id: context.UserID)

export component Page(): html {<p>{user.Name}</p>}`
	out, err := htmlbind.Generate("p.tb.html", []byte(source), htmlbind.GenerateOptions{
		LoadResolver: func(importPath, function string) (htmlbind.LoadFunc, error) {
			in := htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: importPath, Name: "GetInput"}
			outType := htmlbind.GoType{Kind: htmlbind.GoKindStruct, Package: importPath, Name: "User"}
			return htmlbind.LoadFunc{Input: in, Output: outType, Structs: map[string]htmlbind.GoStruct{
				in.Key():      {Fields: []htmlbind.GoField{{Name: "ID", Input: "id", Type: htmlbind.GoType{Kind: htmlbind.GoKindString}}}},
				outType.Key(): {Fields: []htmlbind.GoField{{Name: "Name", Type: htmlbind.GoType{Kind: htmlbind.GoKindString}}}},
			}}, nil
		},
		ImplicitBindings: []htmlbind.ImplicitBinding{sessionBinding("")},
	})
	if err != nil {
		t.Fatalf("generate failed: %v", err)
	}
	if !strings.Contains(string(out), `ID: htmlbind.BindingValue[site.Session](ctx, "users").UserID`) {
		t.Fatalf("the load argument does not read the binding:\n%s", out)
	}
}
