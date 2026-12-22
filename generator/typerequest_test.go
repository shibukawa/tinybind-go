package generator_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/generator"
)

// typeRequestRetire is a tool file as the MCP-first tree lays it out: an
// operation, its argument type, and no call site naming either.
const typeRequestRetire = `package main

import "context"

// Retire marks a user as retired.
func Retire(ctx context.Context, in RetireInput) (UserDetail, error) {
	return UserDetail{ID: in.ID, Name: "ada", Status: "retired"}, nil
}

// RetireInput says which user to retire.
type RetireInput struct {
	// The user to retire.
	ID int ` + "`input:\"id\" check:\"min=1\"`" + `
	// Why. Kept in the audit log.
	Reason string ` + "`input:\"reason\" check:\"required,maxlen=200\"`" + `
	// How loudly to say it.
	Notify string ` + "`input:\"notify\" enum:\"none,email\" default:\"none\"`" + `
	Tags []string ` + "`payload:\"tags\"`" + `
}

func main() {}
`

const typeRequestDetail = `package main

// UserDetail is one user as a tool returns it.
type UserDetail struct {
	// The user's ID.
	ID     int      ` + "`json:\"id\"`" + `
	Name   string   ` + "`json:\"name\"`" + `
	Status string   ` + "`json:\"status\"`" + `
	Home   *Address ` + "`json:\"home,omitempty\"`" + `
	Avatar []byte   ` + "`json:\"avatar,omitempty\"`" + `
}

// Address is where a user lives.
type Address struct {
	City string ` + "`json:\"city\"`" + `
}
`

func writeTypeRequestModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTempModule(t, dir)
	for name, body := range map[string]string{"retire.go": typeRequestRetire, "detail.go": typeRequestDetail} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tidyTempModule(t, dir)
	return dir
}

func typeRequests() []generator.TypeRequest {
	return []generator.TypeRequest{
		{Name: "RetireInput", Want: generator.WantDecodeObject | generator.WantSchema | generator.WantFormBind},
		{Name: "UserDetail", Want: generator.WantEncode | generator.WantSchema},
	}
}

func artifactsOfKind(artifacts []generator.Artifact, kind generator.ArtifactKind) []generator.Artifact {
	var out []generator.Artifact
	for _, a := range artifacts {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

func TestTypeRequestEmitsCodecBindersAndSchemas(t *testing.T) {
	dir := writeTypeRequestModule(t)
	artifacts, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	var binding strings.Builder
	for _, a := range artifactsOfKind(artifacts, generator.ArtifactBinding) {
		binding.Write(a.Content)
	}
	mustContainAll(t, binding.String(),
		"func BindObjectRetireInput(data []byte) (RetireInput, error)",
		"httpbind.RegisterBind[RetireInput](bindRetireInput)",
		"jsonbind.RegisterEncode[UserDetail](encodeUserDetail)",
		// Nested types get the codec their parent needs and no registration.
		"func appendAddressJSON(",
	)
	if strings.Contains(binding.String(), "RegisterEncode[Address]") {
		t.Fatal("a nested type is registered although nothing asked for it")
	}

	schemas := artifactsOfKind(artifacts, generator.ArtifactTypeSchema)
	if len(schemas) != 2 {
		t.Fatalf("want one schema artifact per declaring file, got %d", len(schemas))
	}
	for _, a := range schemas {
		if a.OutputBase != "retire" && a.OutputBase != "detail" {
			t.Fatalf("schema artifact base %q", a.OutputBase)
		}
	}

	// Every artifact written beside the sources has to build, and the
	// generated functions have to behave.
	for _, a := range artifacts {
		name := a.OutputBase + "_" + string(a.Kind) + "_gen.go"
		if err := os.WriteFile(filepath.Join(dir, name), a.Content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "probe_test.go"), []byte(typeRequestProbe), 0o644); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "test", "./...")
	command.Dir = dir
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if output, err := command.CombinedOutput(); err != nil {
		var all strings.Builder
		for _, a := range artifacts {
			all.Write(a.Content)
		}
		t.Fatalf("generated package fails: %v\n%s\n%s", err, output, all.String())
	}
}

const typeRequestProbe = `package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shibukawa/tinybind-go/httpbind"
	"github.com/shibukawa/tinybind-go/jsonbind"
)

func TestBindObject(t *testing.T) {
	in, err := BindObjectRetireInput([]byte(` + "`" + `{"id":7,"reason":"left","tags":["a"],"other":1}` + "`" + `))
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != 7 || in.Reason != "left" || in.Notify != "none" || len(in.Tags) != 1 {
		t.Fatalf("bound %+v", in)
	}
}

func TestBindObjectFailsLikeBind(t *testing.T) {
	cases := map[string]string{
		"blank":      "",
		"validation": ` + "`" + `{"id":0,"notify":"sms"}` + "`" + `,
		"type":       ` + "`" + `{"id":"x","reason":"r"}` + "`" + `,
		"syntax":     ` + "`" + `{"id":` + "`" + `,
		"not object": "[]",
	}
	for name, body := range cases {
		_, objectErr := BindObjectRetireInput([]byte(body))
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		_, bindErr := httpbind.Bind[RetireInput](r)
		if objectErr == nil || bindErr == nil {
			t.Fatalf("%s: object err %v, bind err %v", name, objectErr, bindErr)
		}
		a, ok := httpbind.AsHTTPError(objectErr)
		b, _ := httpbind.AsHTTPError(bindErr)
		if !ok || a.Status != b.Status || a.Problem != b.Problem || len(a.Fields) != len(b.Fields) {
			t.Fatalf("%s: object err %#v, bind err %#v", name, objectErr, bindErr)
		}
		for i := range a.Fields {
			if a.Fields[i] != b.Fields[i] {
				t.Fatalf("%s: field %d: %#v vs %#v", name, i, a.Fields[i], b.Fields[i])
			}
		}
	}
}

func TestFormBind(t *testing.T) {
	form := url.Values{"id": {"3"}, "reason": {"r"}}
	r := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	in, err := httpbind.Bind[RetireInput](r)
	if err != nil || in.ID != 3 || in.Notify != "none" {
		t.Fatalf("bound %+v, %v", in, err)
	}
}

func TestEncode(t *testing.T) {
	var out bytes.Buffer
	if err := jsonbind.EncodeJSON(&out, UserDetail{ID: 1, Name: "ada", Home: &Address{City: "x"}}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != ` + "`" + `{"id":1,"name":"ada","status":"","home":{"city":"x"}}` + "`" + ` {
		t.Fatalf("encoded %s", got)
	}
}

func TestSchemasAreJSON(t *testing.T) {
	for _, s := range []string{RetireInputSchema, UserDetailSchema} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(s), &doc); err != nil {
			t.Fatalf("%v\n%s", err, s)
		}
	}
}
`

func schemaConst(t *testing.T, artifacts []generator.Artifact, name string) map[string]any {
	t.Helper()
	prefix := "const " + generator.SchemaConstName(name) + " = `"
	for _, a := range artifactsOfKind(artifacts, generator.ArtifactTypeSchema) {
		body := string(a.Content)
		start := strings.Index(body, prefix)
		if start < 0 {
			continue
		}
		rest := body[start+len(prefix):]
		raw := rest[:strings.Index(rest, "`")]
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, raw)
		}
		return doc
	}
	t.Fatalf("no schema constant for %s", name)
	return nil
}

func TestTypeRequestSchemaIsStandalone2020(t *testing.T) {
	dir := writeTypeRequestModule(t)
	artifacts, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	input := schemaConst(t, artifacts, "RetireInput")
	wantInput := map[string]any{
		"$schema":     "https://json-schema.org/draft/2020-12/schema",
		"type":        "object",
		"description": "RetireInput says which user to retire.",
		"required":    []any{"reason"},
		"properties": map[string]any{
			"id":     map[string]any{"type": "integer", "minimum": 1.0, "description": "The user to retire."},
			"reason": map[string]any{"type": "string", "maxLength": 200.0, "description": "Why. Kept in the audit log."},
			"notify": map[string]any{"type": "string", "enum": []any{"none", "email"}, "default": "none", "description": "How loudly to say it."},
			"tags":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	}
	if !reflect.DeepEqual(input, wantInput) {
		got, _ := json.MarshalIndent(input, "", "  ")
		t.Fatalf("input schema:\n%s", got)
	}

	output := schemaConst(t, artifacts, "UserDetail")
	props := output["properties"].(map[string]any)
	if output["description"] != "UserDetail is one user as a tool returns it." {
		t.Fatalf("type doc: %#v", output["description"])
	}
	if props["id"].(map[string]any)["description"] != "The user's ID." {
		t.Fatalf("field doc: %#v", props["id"])
	}
	// A pointer is a null alternative, not the OpenAPI 3.0 nullable keyword,
	// and the nested type is a $defs entry rather than a component reference.
	wantHome := map[string]any{"anyOf": []any{map[string]any{"$ref": "#/$defs/Address"}, map[string]any{"type": "null"}}}
	if !reflect.DeepEqual(props["home"], wantHome) {
		t.Fatalf("home: %#v", props["home"])
	}
	if !reflect.DeepEqual(props["avatar"], map[string]any{"type": "string", "contentEncoding": "base64"}) {
		t.Fatalf("avatar: %#v", props["avatar"])
	}
	defs := output["$defs"].(map[string]any)
	if _, ok := defs["Address"]; !ok || len(defs) != 1 {
		t.Fatalf("$defs: %#v", defs)
	}
	if strings.Contains(mustJSON(t, output), "components") || strings.Contains(mustJSON(t, output), "nullable") {
		t.Fatalf("OpenAPI spelling left in a 2020-12 document: %s", mustJSON(t, output))
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTypeRequestSharesTheCodecWithACallSite(t *testing.T) {
	dir := writeTypeRequestModule(t)
	if err := os.WriteFile(filepath.Join(dir, "call.go"), []byte(`package main

import (
	"io"

	"github.com/shibukawa/tinybind-go/jsonbind"
)

func write(w io.Writer, v UserDetail) error { return jsonbind.EncodeJSON(w, v) }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	artifacts, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	count := 0
	for _, a := range artifactsOfKind(artifacts, generator.ArtifactBinding) {
		count += strings.Count(string(a.Content), "func encodeUserDetail(")
	}
	if count != 1 {
		t.Fatalf("encoder emitted %d times", count)
	}
}

func TestTypeRequestRefusals(t *testing.T) {
	dir := writeTypeRequestModule(t)
	if err := os.WriteFile(filepath.Join(dir, "get.go"), []byte(`package main

type GetInput struct {
	ID int `+"`path:\"id\"`"+`
}

type Renamed struct {
	Name string `+"`input:\"name\" json:\"full_name\"`"+`
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		request generator.TypeRequest
		want    string
	}{
		{generator.TypeRequest{Name: "Missing", Want: generator.WantSchema}, "no struct type Missing"},
		{generator.TypeRequest{Name: "UserDetail"}, "Want is empty"},
		{generator.TypeRequest{Name: "GetInput", Want: generator.WantDecodeObject}, "a path field cannot be bound from a JSON object"},
		{generator.TypeRequest{Name: "Renamed", Want: generator.WantDecodeObject | generator.WantEncode | generator.WantSchema}, "differs from the schema"},
	}
	for _, c := range cases {
		_, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
			Dir:   dir,
			Types: []generator.TypeRequest{c.request},
		})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: want an error containing %q, got %v", c.request.Name, c.want, err)
		}
	}
	// The path type still has a schema of its own; only the object binder
	// is out of reach.
	if _, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: []generator.TypeRequest{{Name: "GetInput", Want: generator.WantFormBind | generator.WantSchema}},
	}); err != nil {
		t.Fatalf("GetInput form bind: %v", err)
	}
	if _, err := generator.New(generator.DefaultOptions()).GeneratePackage(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	}); err == nil {
		t.Fatal("GeneratePackage accepted Types it cannot write")
	}
}

// The object binder is emitted into the fasthttp copy of the binders too, so
// either build of the package has it, under the same name.
func TestTypeRequestBuildsOnTheFasthttpBackend(t *testing.T) {
	dir := writeTypeRequestModule(t)
	transform := generator.DefaultTransformOptions()
	options := generator.DefaultOptions()
	options.Transform = &transform
	artifacts, err := generator.New(options).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	fast := artifactsOfKind(artifacts, generator.ArtifactTransportBinding)
	if len(fast) != 1 {
		t.Fatalf("want one fasthttp binder artifact, got %d", len(fast))
	}
	mustContainAll(t, string(fast[0].Content),
		`httpbind "github.com/shibukawa/tinybind-go/fasthttpbind"`,
		"func BindObjectRetireInput(data []byte) (RetireInput, error)",
	)
	for _, a := range append(fast, artifactsOfKind(artifacts, generator.ArtifactTypeSchema)...) {
		name := a.OutputBase + "_" + string(a.Kind) + "_gen.go"
		if err := os.WriteFile(filepath.Join(dir, name), a.Content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("go", "vet", "-tags", "fasthttp", "./...")
	command.Dir = dir
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("fasthttp build fails: %v\n%s\n%s", err, output, fast[0].Content)
	}
}

// A type holding itself is the document's root, so it refers to # rather
// than to a copy of itself under $defs.
func TestTypeRequestSchemaOfARecursiveType(t *testing.T) {
	dir := writeTypeRequestModule(t)
	if err := os.WriteFile(filepath.Join(dir, "node.go"), []byte(`package main

type Node struct {
	Name     string `+"`json:\"name\"`"+`
	Children []Node `+"`json:\"children\"`"+`
	Parent   *Node  `+"`json:\"parent\"`"+`
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	artifacts, err := generator.New(generator.DefaultOptions()).GenerateArtifacts(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: []generator.TypeRequest{{Name: "Node", Want: generator.WantEncode | generator.WantSchema}},
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	doc := schemaConst(t, artifacts, "Node")
	if _, ok := doc["$defs"]; ok {
		t.Fatalf("a recursive root copied into $defs: %s", mustJSON(t, doc))
	}
	props := doc["properties"].(map[string]any)
	if !reflect.DeepEqual(props["children"], map[string]any{"type": "array", "items": map[string]any{"$ref": "#"}}) {
		t.Fatalf("children: %s", mustJSON(t, props["children"]))
	}
	wantParent := map[string]any{"anyOf": []any{map[string]any{"$ref": "#"}, map[string]any{"type": "null"}}}
	if !reflect.DeepEqual(props["parent"], wantParent) {
		t.Fatalf("parent: %s", mustJSON(t, props["parent"]))
	}
}

// pw generate reaches generation through GenerateArtifactsWithRoutes, so the
// request has to be honoured there exactly as GenerateArtifacts honours it.
func TestTypeRequestThroughGenerateArtifactsWithRoutes(t *testing.T) {
	dir := writeTypeRequestModule(t)
	artifacts, routes, err := generator.New(generator.DefaultOptions()).GenerateArtifactsWithRoutes(context.Background(), generator.GenerateRequest{
		Dir:   dir,
		Types: typeRequests(),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if routes == nil {
		t.Fatal("no route analysis returned")
	}
	if len(artifactsOfKind(artifacts, generator.ArtifactTypeSchema)) != 2 {
		t.Fatal("schemas missing")
	}
	var binding strings.Builder
	for _, a := range artifactsOfKind(artifacts, generator.ArtifactBinding) {
		binding.Write(a.Content)
	}
	mustContainAll(t, binding.String(),
		"func BindObjectRetireInput(data []byte) (RetireInput, error)",
		"httpbind.RegisterBind[RetireInput](bindRetireInput)",
		"jsonbind.RegisterEncode[UserDetail](encodeUserDetail)",
	)
}
