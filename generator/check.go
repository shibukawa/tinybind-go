package generator

import (
	"fmt"
	"strconv"

	"github.com/shibukawa/tinybind-go/internal/checktag"
)

// CheckRules is the structured form of a field's check tag (codegen only).
type CheckRules = checktag.Rules

// ParseCheckTag parses a check tag value for a field of the given Go kind.
// Invalid syntax, unknown rules, type mismatches, and invalid patterns fail here.
func ParseCheckTag(raw, kind string) (CheckRules, error) {
	c, err := checktag.Parse(raw)
	if err != nil {
		return CheckRules{}, err
	}
	if err := validateCheckAgainstKind(c, kind); err != nil {
		return CheckRules{}, err
	}
	return c, nil
}

func validateCheckAgainstKind(c CheckRules, kind string) error {
	isNum := kind == "int" || kind == "int64" || kind == "float64"
	isString := kind == "string"
	isFile := kind == "file"
	isRest := kind == KindRestAny || kind == KindRestRaw
	isComposite := kind == KindStruct || kind == KindSlice || kind == KindArray || kind == KindBytes || kind == KindMap || kind == KindAny || kind == KindPtr
	if isFile || isRest || isComposite {
		// Nested/file/rest content rules deferred; only required is allowed for now.
		if c.Min != nil || c.Max != nil || c.MinLen != nil || c.MaxLen != nil || c.Len != nil ||
			c.Pattern != "" ||
			c.Email || c.UUID || c.Date || c.Time || c.DateTime {
			what := "file"
			if isRest {
				what = "rest map"
			} else if isComposite {
				what = "nested " + kind
			}
			return fmt.Errorf("check: only required is supported for %s fields in v1", what)
		}
		return nil
	}
	if c.Min != nil || c.Max != nil {
		if !isNum {
			return fmt.Errorf("check: min/max only apply to numeric types, not %s", kind)
		}
	}
	if c.MinLen != nil || c.MaxLen != nil || c.Len != nil {
		if !isString {
			return fmt.Errorf("check: minlen/maxlen/len only apply to string, not %s", kind)
		}
	}
	if c.Email || c.UUID || c.Date || c.Time || c.DateTime || c.Pattern != "" {
		if !isString {
			return fmt.Errorf("check: format/pattern rules only apply to string, not %s", kind)
		}
	}
	return nil
}

// defaultGoLiteral returns a Go source literal for a default/enum value of kind.
func defaultGoLiteral(kind, val string) (string, error) {
	switch kind {
	case "string":
		return strconv.Quote(val), nil
	case "int":
		n, err := strconv.Atoi(val)
		if err != nil {
			return "", err
		}
		return strconv.Itoa(n), nil
	case "int64":
		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("int64(%d)", n), nil
	case "bool":
		b, err := strconv.ParseBool(val)
		if err != nil {
			return "", err
		}
		return strconv.FormatBool(b), nil
	case "float64":
		n, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return "", err
		}
		return strconv.FormatFloat(n, 'g', -1, 64), nil
	default:
		if bits, unsigned, ok := intKindBits(kind); ok {
			// An untyped constant, so a named integer field takes it without a
			// conversion, which is what the int arm above already relies on.
			if bits == 0 {
				bits = 64
			}
			if unsigned {
				n, err := strconv.ParseUint(val, 10, bits)
				if err != nil {
					return "", err
				}
				return strconv.FormatUint(n, 10), nil
			}
			n, err := strconv.ParseInt(val, 10, bits)
			if err != nil {
				return "", err
			}
			return strconv.FormatInt(n, 10), nil
		}
		return "", fmt.Errorf("unsupported kind %s", kind)
	}
}

// checkLocation maps a field source to a validation Field location string.
func checkLocation(src FieldSource) string {
	switch src {
	case SourceInput:
		return "input"
	case SourceQuery:
		return "query"
	case SourcePayload:
		return "payload"
	case SourcePath:
		return "path"
	case SourceHeader:
		return "header"
	case SourceCookie:
		return "cookie"
	case SourceMethod:
		return "method"
	default:
		return string(src)
	}
}
