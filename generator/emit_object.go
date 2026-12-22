package generator

import (
	"bytes"
	"fmt"
)

// emitObjectBinder writes BindObject<Type>: the JSON arm of the type's request
// binder, run over an object the caller already holds rather than a request
// body.
//
// It is that arm and not the jsonbind decoder because the two read different
// names. The decoder reads json names, which describe the document a type
// encodes to; the binder reads input and payload names, which describe the
// argument a caller sends. A tool's arguments are the second, and they are
// validated and defaulted the way a bound body is, which the decoder never is.
//
// The exported function maps the error the way httpbind.Bind does, so a caller
// switching on *HTTPError sees the value Bind would have returned for the same
// body. The unexported half returns the raw error, mirroring bind<Type>.
func emitObjectBinder(b *bytes.Buffer, t TypePlan, types map[string]TypePlan) {
	name := ObjectBindFuncName(t.Name)
	fmt.Fprintf(b, "// %s binds an already-parsed JSON object into %s, by input\n", name, t.Name)
	b.WriteString("// and payload names, applying default and check. A blank object binds as {}.\n")
	fmt.Fprintf(b, "func %s(data []byte) (%s, error) {\n", name, t.Name)
	fmt.Fprintf(b, "\tout, err := bindObject%s(data)\n", t.Name)
	fmt.Fprintf(b, "\tif err != nil {\n\t\treturn %s{}, httpbind.MapBindError(err)\n\t}\n", t.Name)
	b.WriteString("\treturn out, nil\n}\n\n")

	fmt.Fprintf(b, "func bindObject%s(data []byte) (%s, error) {\n", t.Name, t.Name)
	fmt.Fprintf(b, "\tvar out %s\n", t.Name)
	hasChecks := false
	for _, f := range t.Fields {
		if f.NeedsPresence() {
			hasChecks = true
			fmt.Fprintf(b, "\tvar present%s bool\n", f.Name)
		}
	}
	// A rest map is non-nil whatever arrived, as it is after a bound JSON body.
	for _, f := range t.Fields {
		if f.IsRest() {
			fmt.Fprintf(b, "\tout.%s = %s{}\n", f.Name, f.GoType())
		}
	}
	b.WriteString("\tif !jsonbind.IsBlank(data) {\n")
	in := "\t\t"
	fmt.Fprintf(b, "%svar objectParser jsonbind.Parser\n", in)
	fmt.Fprintf(b, "%sobjectParser.Reset(data)\n", in)
	fmt.Fprintf(b, "%sp := &objectParser\n", in)
	fmt.Fprintf(b, "%snull, err := p.ObjectStart()\n", in)
	fmt.Fprintf(b, "%sif err != nil {\n%s\treturn out, httpbind.JSONBodyError(err)\n%s}\n", in, in, in)
	fmt.Fprintf(b, "%sif null {\n%s\treturn out, httpbind.JSONBodyNotObject()\n%s}\n", in, in, in)
	var members []FieldPlan
	for _, f := range t.Fields {
		// checkObjectBindable admitted input and payload fields alone, and no
		// file, so every remaining field but the rest map is a member.
		if f.IsRest() || f.Wire == "" || f.Wire == "*" {
			continue
		}
		members = append(members, f)
	}
	names := make([]string, len(members))
	for i, f := range members {
		names[i] = f.Wire
	}
	emitMemberWalk(b, in, memberWalk{
		names: names,
		fail:  func(err string) string { return "return out, httpbind.JSONBodyError(" + err + ")" },
		end:   "break",
		assign: func(i int, arm string) {
			f := members[i]
			if f.NeedsPresence() {
				fmt.Fprintf(b, "%spresent%s = true\n", arm, f.Name)
			}
			emitBinderStreamAssign(b, f, types, arm, "out."+f.Name)
		},
		defaultArm: func(prefix string) { emitBinderRestDefault(b, t, prefix) },
	})
	fmt.Fprintf(b, "%sp.Release()\n", in)
	fmt.Fprintf(b, "%sif err := p.End(); err != nil {\n%s\treturn out, httpbind.JSONBodyError(err)\n%s}\n", in, in, in)
	b.WriteString("\t}\n")
	if hasChecks {
		emitValidate(b, t)
		emitDefaults(b, t)
	}
	b.WriteString("\treturn out, nil\n}\n\n")
}
