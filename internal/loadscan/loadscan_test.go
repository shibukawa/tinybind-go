package loadscan

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/templates/htmlbind"
)

const usersSource = `package users

import (
	"context"
	"time"
)

type GetInput struct {
	ID     int    ` + "`input:\"id\"`" + `
	Filter string ` + "`query:\"q\"`" + `
	Limit  int
	hidden int
}

type Page[T any] struct {
	Items []T
	Next  *string
	At    time.Time
	Raw   []byte
	Big   int64
	Self  *Page[T]
}

type User struct{ Name string }

func Get(ctx context.Context, in GetInput) (Page[User], error) { return Page[User]{}, nil }

func Positional(ctx context.Context, id int) (User, error) { return User{}, nil }

func NoContext(in GetInput) (User, error) { return User{}, nil }
`

func check(t *testing.T) *types.Package {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "users.go", usersSource, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{Importer: importer.ForCompiler(fset, "source", nil)}).Check("example.com/app/resources/users", fset, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

func TestDescribeReadsTheInputAndOutput(t *testing.T) {
	fn, err := Describe(check(t), "Get")
	if err != nil {
		t.Fatal(err)
	}
	input := fn.Structs[fn.Input.Key()]
	var names []string
	for _, field := range input.Fields {
		names = append(names, field.Name+"="+field.Input)
	}
	if got := strings.Join(names, " "); got != "ID=id Filter=q Limit=limit" {
		t.Errorf("input fields = %s", got)
	}
	if fn.Output.Kind != htmlbind.GoKindStruct || fn.Output.Name != "Page" || len(fn.Output.Args) != 1 || fn.Output.Args[0].Name != "User" {
		t.Fatalf("output = %+v", fn.Output)
	}
	kinds := map[string]htmlbind.GoKind{}
	for _, field := range fn.Structs[fn.Output.Key()].Fields {
		kinds[field.Name] = field.Type.Kind
	}
	want := map[string]htmlbind.GoKind{"Items": htmlbind.GoKindSlice, "Next": htmlbind.GoKindPointer, "At": htmlbind.GoKindTime,
		"Raw": htmlbind.GoKindBytes, "Big": htmlbind.GoKindUnsupported, "Self": htmlbind.GoKindPointer}
	for name, kind := range want {
		if kinds[name] != kind {
			t.Errorf("%s is %s, want %s", name, kinds[name], kind)
		}
	}
}

func TestDescribeRefusesAnotherShape(t *testing.T) {
	pkg := check(t)
	for name, want := range map[string]string{
		"Positional": "a load's input must be a named struct",
		"NoContext":  "a load calls a function of the shape",
		"Missing":    "declares no Missing",
		"User":       "is not a function",
	} {
		if _, err := Describe(pkg, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", name, err, want)
		}
	}
}

func TestDescribeCarriesEachFieldsTag(t *testing.T) {
	fn, err := Describe(check(t), "Get")
	if err != nil {
		t.Fatal(err)
	}
	fields := fn.Structs[fn.Input.Key()].Fields
	if len(fields) == 0 || fields[0].Name != "ID" || fields[0].Tag != `input:"id"` {
		t.Fatalf("fields = %+v", fields)
	}
}

func TestDescribeTypeReadsANamedStruct(t *testing.T) {
	pkg := check(t)
	described, structs, err := DescribeType(pkg, "User")
	if err != nil {
		t.Fatal(err)
	}
	if described.Kind != htmlbind.GoKindStruct || described.Name != "User" || len(structs[described.Key()].Fields) != 1 {
		t.Fatalf("type = %+v, structs = %+v", described, structs)
	}
	if _, _, err := DescribeType(pkg, "Page"); err == nil || !strings.Contains(err.Error(), "is generic") {
		t.Errorf("generic type: err = %v", err)
	}
	if _, _, err := DescribeType(pkg, "Get"); err == nil || !strings.Contains(err.Error(), "declares no type Get") {
		t.Errorf("a function: err = %v", err)
	}
}
