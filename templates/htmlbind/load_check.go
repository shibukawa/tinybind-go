package htmlbind

import (
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/shibukawa/tinybind-go/internal/bindcore/bindlite"
	"github.com/shibukawa/tinybind-go/internal/checktag"
)

// inputCheck is what one input field's check and enum tags require of the
// value a load sets it to. These are the rules BindObject enforces on the same
// field, so a page cannot hand a resource an input an MCP client could not.
type inputCheck struct {
	rules checktag.Rules
	// enum holds the allowed values as Go literals of the field's type, and
	// enumText the tag's own spelling of them, for the failure message.
	enum     []string
	enumText []string
}

func (c inputCheck) any() bool { return c.rules.HasValidation() || len(c.enum) > 0 }

// readInputCheck parses a field's check and enum tags against its Go type.
func readInputCheck(field GoField) (inputCheck, error) {
	tag := reflect.StructTag(field.Tag)
	var check inputCheck
	if raw, ok := tag.Lookup("check"); ok {
		rules, err := checktag.Parse(raw)
		if err != nil {
			return inputCheck{}, err
		}
		check.rules = rules
	}
	kind := field.Type.Kind
	scalar := kind == GoKindString || kind == GoKindInt || kind == GoKindFloat || kind == GoKindBool
	what := field.Type.describe()
	if !scalar && check.rules.HasValueRules() {
		return inputCheck{}, fmt.Errorf("check: only required applies to a %s field", what)
	}
	if check.rules.HasNumberRules() && kind != GoKindInt && kind != GoKindFloat {
		return inputCheck{}, fmt.Errorf("check: min/max only apply to numeric types, not %s", what)
	}
	if check.rules.HasStringRules() && kind != GoKindString {
		if check.rules.HasFormatRules() {
			return inputCheck{}, fmt.Errorf("check: format/pattern rules only apply to string, not %s", what)
		}
		return inputCheck{}, fmt.Errorf("check: minlen/maxlen/len only apply to string, not %s", what)
	}
	if raw, ok := tag.Lookup("enum"); ok {
		if !scalar {
			return inputCheck{}, fmt.Errorf("enum: only scalar fields support enums, not %s", what)
		}
		values, err := checktag.SplitEnum(raw)
		if err != nil {
			return inputCheck{}, err
		}
		for _, value := range values {
			literal, err := enumLiteral(kind, value)
			if err != nil {
				return inputCheck{}, fmt.Errorf("enum: invalid value %q for %s: %w", value, what, err)
			}
			check.enum = append(check.enum, literal)
		}
		check.enumText = values
	}
	return check, nil
}

func enumLiteral(kind GoKind, value string) (string, error) {
	switch kind {
	case GoKindString:
		return strconv.Quote(value), nil
	case GoKindInt:
		n, err := strconv.Atoi(value)
		return strconv.Itoa(n), err
	case GoKindFloat:
		n, err := strconv.ParseFloat(value, 64)
		return strconv.FormatFloat(n, 'g', -1, 64), err
	case GoKindBool:
		b, err := strconv.ParseBool(value)
		return strconv.FormatBool(b), err
	}
	return "", fmt.Errorf("no enum for %s", kind)
}

// checkLoadInput refuses, at generation, what no render could pass: a required
// field the load leaves unset, and a literal argument breaking its field's
// rules. Every other argument is checked when it is evaluated.
func (c *compiler) checkLoadInput(info *loadInfo, input string) error {
	named := map[string]LoadArg{}
	for _, arg := range info.decl.Args {
		named[arg.Name] = arg
	}
	for _, name := range info.inputOrder {
		field := info.inputFields[name]
		arg, set := named[name]
		if field.check.rules.Required && !set {
			return c.error(info.decl.CallPos, "load "+info.decl.Name+": "+input+"."+field.goName+
				" is required (check:\"required\"), so the load must set "+name)
		}
		if !set {
			continue
		}
		literal, ok := arg.Value.(*LiteralExpr)
		if !ok {
			continue
		}
		if messages := literalViolations(field, literal); len(messages) > 0 {
			return c.error(literal.Pos, "load "+info.decl.Name+": "+name+" "+strings.Join(messages, ", ")+
				"; "+input+"."+field.goName+" refuses the value written here")
		}
	}
	return nil
}

// literalViolations evaluates a field's rules against a literal, in the words
// the runtime check would use.
func literalViolations(field inputField, literal *LiteralExpr) []string {
	rules := field.check.rules
	var out []string
	switch literal.ValueKind {
	case "null":
		if rules.Required {
			out = append(out, checktag.RequiredMessage)
		}
	case "string":
		s, _ := literal.Value.(string)
		if rules.Required && s == "" {
			out = append(out, checktag.RequiredMessage)
		}
		out = append(out, stringViolations(rules, s)...)
		if len(field.check.enum) > 0 && !contains(field.check.enum, strconv.Quote(s)) {
			out = append(out, checktag.EnumMessage(field.check.enumText))
		}
	case "number":
		text, _ := literal.Value.(string)
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil
		}
		if rules.Min != nil && n < *rules.Min {
			out = append(out, checktag.MinMessage(*rules.Min))
		}
		if rules.Max != nil && n > *rules.Max {
			out = append(out, checktag.MaxMessage(*rules.Max))
		}
		if len(field.check.enum) > 0 {
			found := false
			for _, value := range field.check.enum {
				if v, err := strconv.ParseFloat(value, 64); err == nil && v == n {
					found = true
				}
			}
			if !found {
				out = append(out, checktag.EnumMessage(field.check.enumText))
			}
		}
	case "bool":
		b, _ := literal.Value.(bool)
		if len(field.check.enum) > 0 && !contains(field.check.enum, strconv.FormatBool(b)) {
			out = append(out, checktag.EnumMessage(field.check.enumText))
		}
	}
	return out
}

func stringViolations(rules checktag.Rules, s string) []string {
	var out []string
	if rules.MinLen != nil && len(s) < *rules.MinLen {
		out = append(out, checktag.MinLenMessage(*rules.MinLen))
	}
	if rules.MaxLen != nil && len(s) > *rules.MaxLen {
		out = append(out, checktag.MaxLenMessage(*rules.MaxLen))
	}
	if rules.Len != nil && len(s) != *rules.Len {
		out = append(out, checktag.LenMessage(*rules.Len))
	}
	if s == "" {
		return out
	}
	if rules.Email && !bindlite.CheckEmail(s) {
		out = append(out, checktag.EmailMessage)
	}
	if rules.UUID && !bindlite.CheckUUID(s) {
		out = append(out, checktag.UUIDMessage)
	}
	if rules.Date && !bindlite.CheckDate(s) {
		out = append(out, checktag.DateMessage)
	}
	if rules.Time && !bindlite.CheckTime(s) {
		out = append(out, checktag.TimeMessage)
	}
	if rules.DateTime && !bindlite.CheckDateTime(s) {
		out = append(out, checktag.DateTimeMessage)
	}
	if rules.Pattern != "" && !regexp.MustCompile(rules.Pattern).MatchString(s) {
		out = append(out, checktag.PatternMessage)
	}
	return out
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// loadInputPattern names the package variable holding a load input field's
// compiled pattern. It begins with a lowercase letter, so it cannot collide
// with a declared name.
func loadInputPattern(load, field string) string {
	return "tinybindLoadPattern" + goPublicName(load) + field
}

// usesLoadPatterns reports whether any evaluated load checks a pattern at run
// time, which is what pulls regexp in.
func (c *compiler) usesLoadPatterns() bool {
	for _, info := range c.loads {
		for _, arg := range info.decl.Args {
			if _, literal := arg.Value.(*LiteralExpr); literal {
				continue
			}
			if info.inputFields[arg.Name].check.rules.Pattern != "" {
				return true
			}
		}
	}
	return false
}

// loadInputChecks writes the run-time half of a load's input check: one test
// per rule of every argument whose value is not already known, each appending
// to invalid. It returns "" when nothing is left to check.
func (e *goEmitter) loadInputChecks(load *loadInfo) string {
	var b strings.Builder
	fail := func(indent, wire, message string) {
		fmt.Fprintf(&b, "%s\tinvalid = append(invalid, htmlbind.InputField(%s, %s))\n%s}\n", indent, strconv.Quote(wire), strconv.Quote(message), indent)
	}
	for _, arg := range load.decl.Args {
		if _, literal := arg.Value.(*LiteralExpr); literal {
			continue
		}
		field := load.inputFields[arg.Name]
		if !field.check.any() {
			continue
		}
		rules := field.check.rules
		value := "in." + field.goName
		switch field.goKind {
		case GoKindString:
			if rules.Required {
				fmt.Fprintf(&b, "if %s == \"\" {\n", value)
				fail("", arg.Name, checktag.RequiredMessage)
			}
			if rules.MinLen != nil {
				fmt.Fprintf(&b, "if len(%s) < %d {\n", value, *rules.MinLen)
				fail("", arg.Name, checktag.MinLenMessage(*rules.MinLen))
			}
			if rules.MaxLen != nil {
				fmt.Fprintf(&b, "if len(%s) > %d {\n", value, *rules.MaxLen)
				fail("", arg.Name, checktag.MaxLenMessage(*rules.MaxLen))
			}
			if rules.Len != nil {
				fmt.Fprintf(&b, "if len(%s) != %d {\n", value, *rules.Len)
				fail("", arg.Name, checktag.LenMessage(*rules.Len))
			}
			if rules.HasFormatRules() {
				fmt.Fprintf(&b, "if %s != \"\" {\n", value)
				for _, format := range []struct {
					on      bool
					fn, msg string
				}{
					{rules.Email, "htmlbind.CheckEmail", checktag.EmailMessage},
					{rules.UUID, "htmlbind.CheckUUID", checktag.UUIDMessage},
					{rules.Date, "htmlbind.CheckDate", checktag.DateMessage},
					{rules.Time, "htmlbind.CheckTime", checktag.TimeMessage},
					{rules.DateTime, "htmlbind.CheckDateTime", checktag.DateTimeMessage},
				} {
					if format.on {
						fmt.Fprintf(&b, "\tif !%s(%s) {\n", format.fn, value)
						fail("\t", arg.Name, format.msg)
					}
				}
				if rules.Pattern != "" {
					fmt.Fprintf(&b, "\tif !%s.MatchString(%s) {\n", loadInputPattern(load.decl.Name, field.goName), value)
					fail("\t", arg.Name, checktag.PatternMessage)
				}
				b.WriteString("}\n")
			}
		case GoKindInt, GoKindFloat:
			number := value
			if field.goKind == GoKindInt {
				number = "float64(" + value + ")"
			}
			if rules.Min != nil {
				fmt.Fprintf(&b, "if %s < %s {\n", number, strconv.FormatFloat(*rules.Min, 'g', -1, 64))
				fail("", arg.Name, checktag.MinMessage(*rules.Min))
			}
			if rules.Max != nil {
				fmt.Fprintf(&b, "if %s > %s {\n", number, strconv.FormatFloat(*rules.Max, 'g', -1, 64))
				fail("", arg.Name, checktag.MaxMessage(*rules.Max))
			}
		case GoKindPointer:
			if rules.Required {
				fmt.Fprintf(&b, "if %s == nil {\n", value)
				fail("", arg.Name, checktag.RequiredMessage)
			}
		}
		if len(field.check.enum) > 0 {
			tests := make([]string, len(field.check.enum))
			for i, literal := range field.check.enum {
				tests[i] = value + " != " + literal
			}
			fmt.Fprintf(&b, "if %s {\n", strings.Join(tests, " && "))
			fail("", arg.Name, checktag.EnumMessage(field.check.enumText))
		}
	}
	return b.String()
}

// emitLoadPatterns declares the compiled pattern of every load input field
// checked at run time, once per module.
func (e *goEmitter) emitLoadPatterns() {
	for _, name := range e.c.loadOrder {
		load := e.c.loads[name]
		for _, arg := range load.decl.Args {
			if _, literal := arg.Value.(*LiteralExpr); literal {
				continue
			}
			field := load.inputFields[arg.Name]
			if field.check.rules.Pattern == "" {
				continue
			}
			fmt.Fprintf(&e.declarations, "var %s = regexp.MustCompile(%s)\n\n",
				loadInputPattern(name, field.goName), strconv.Quote(field.check.rules.Pattern))
		}
	}
}
