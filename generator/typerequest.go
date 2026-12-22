package generator

import (
	"fmt"
	"sort"
	"strings"
)

// Want selects what a TypeRequest generates for its type.
type Want uint32

const (
	// WantEncode registers the type's JSON encoder with jsonbind, exactly as a
	// call site encoding the type does.
	WantEncode Want = 1 << iota
	// WantDecode registers the type's JSON decoder with jsonbind, exactly as a
	// call site decoding the type does.
	WantDecode
	// WantDecodeObject emits BindObject<Type>, which binds an already-parsed
	// JSON object into the type the way httpbind.Bind binds a JSON body: by
	// input and payload names, applying default and check, and failing with
	// the error Bind returns.
	WantDecodeObject
	// WantSchema emits <Type>Schema, a standalone JSON Schema 2020-12 document
	// for the type, into an ArtifactTypeSchema artifact.
	WantSchema
	// WantFormBind registers the type's request binder with httpbind, exactly
	// as a call site binding the type does, so a page's form can submit to it.
	WantFormBind

	wantAll = WantEncode | WantDecode | WantDecodeObject | WantSchema | WantFormBind
)

// TypeRequest asks for artifacts for one named type without a call site naming
// it. Name is a struct type declared in the package being generated.
//
// The codec and binder halves feed the same usage a call site does, so a type
// reached both ways is generated once, into the binding artifact of the file
// that declares it.
type TypeRequest struct {
	Name string `json:"name"`
	Want Want   `json:"want"`
}

// ObjectBindFuncName is the function WantDecodeObject emits for a type.
func ObjectBindFuncName(typeName string) string { return "BindObject" + typeName }

// SchemaConstName is the constant WantSchema emits for a type.
func SchemaConstName(typeName string) string { return typeName + "Schema" }

// mergedTypeRequests folds requests naming one type into one, so a caller
// asking twice gets the union rather than whichever came last.
func mergedTypeRequests(requests []TypeRequest) (map[string]Want, error) {
	merged := make(map[string]Want, len(requests))
	for _, request := range requests {
		if request.Name == "" {
			return nil, fmt.Errorf("type request: empty type name")
		}
		if strings.ContainsAny(request.Name, ".[*") {
			return nil, fmt.Errorf("type request %s: name a struct type declared in the package, unqualified", request.Name)
		}
		if request.Want == 0 {
			return nil, fmt.Errorf("type request %s: Want is empty", request.Name)
		}
		if request.Want&^wantAll != 0 {
			return nil, fmt.Errorf("type request %s: unknown Want bits %#x", request.Name, uint32(request.Want&^wantAll))
		}
		merged[request.Name] |= request.Want
	}
	return merged, nil
}

// usage is the mapping usage a request stands in for. WantSchema has none: the
// schema is written by its own phase and needs no emitted code.
func (w Want) usage() Usage {
	var u Usage
	if w&WantEncode != 0 {
		u |= UsageEncodeJSON
	}
	if w&WantDecode != 0 {
		u |= UsageDecodeJSON
	}
	if w&WantDecodeObject != 0 {
		u |= UsageBindObject
	}
	if w&WantFormBind != 0 {
		u |= UsageBind
	}
	return u
}

// applyTypeRequests records requested usage beside what call sites discovered,
// before usage is settled, so everything downstream of discovery treats a
// requested type exactly as it treats a called one.
//
// A request naming a type this package cannot plan is refused here, with the
// reason when the type exists but cannot be mapped: a registry calling a
// function nothing emitted is a compile error in a file the author never wrote.
func applyTypeRequests(plan *PackagePlan, requests []TypeRequest, discovered map[string]Usage, unmappable map[string]error) error {
	if len(requests) == 0 {
		return nil
	}
	merged, err := mergedTypeRequests(requests)
	if err != nil {
		return err
	}
	planned := make(map[string]int, len(plan.Types))
	for i, t := range plan.Types {
		planned[t.Name] = i
	}
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		want := merged[name]
		if err, ok := unmappable[name]; ok {
			return fmt.Errorf("type request %s: %w", name, err)
		}
		i, ok := planned[name]
		if !ok {
			return fmt.Errorf("type request %s: no struct type %s is declared in package %s", name, name, plan.PackagePath)
		}
		if want&WantDecodeObject != 0 {
			if err := checkObjectBindable(plan.Types[i]); err != nil {
				return fmt.Errorf("type request %s: %w", name, err)
			}
		}
		discovered[name] |= want.usage()
	}
	return nil
}

// checkObjectBindable refuses a field a JSON object cannot carry. An object
// argument has no path, query, header, cookie or method beside it, and no
// multipart part to hold a file, so such a field would bind to nothing on
// every call - and a check on it would fail every call.
func checkObjectBindable(t TypePlan) error {
	for _, f := range t.Fields {
		switch {
		case f.Kind == "file":
			return fmt.Errorf("field %s: a file cannot be bound from a JSON object", f.Name)
		case f.Source != SourceInput && f.Source != SourcePayload:
			return fmt.Errorf("field %s: a %s field cannot be bound from a JSON object; tag it input or payload", f.Name, f.Source)
		}
	}
	return nil
}
