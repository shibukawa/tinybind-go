// Package checktag reads the check and enum struct tags, and words their
// failures. The request binders the generator writes and the template loads the
// HTML compiler writes both enforce these tags, so a page and an MCP client
// sending the same input are refused for the same reason, in the same words.
//
// Which rules a field's Go type admits is the caller's to decide: the two
// readers see different sets of types.
package checktag

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Rules is the structured form of a field's check tag.
type Rules struct {
	Required bool
	Min      *float64
	Max      *float64
	MinLen   *int
	MaxLen   *int
	Len      *int
	Pattern  string
	Email    bool
	UUID     bool
	Date     bool
	Time     bool
	DateTime bool
}

// HasValidation reports whether the rules can reject a value. Every check rule
// can; defaults live in their own tag precisely because they cannot.
func (c Rules) HasValidation() bool {
	return c.Required || c.HasValueRules()
}

// HasValueRules reports whether any rule constrains a present value, which is
// every rule but required.
func (c Rules) HasValueRules() bool {
	return c.Min != nil || c.Max != nil ||
		c.MinLen != nil || c.MaxLen != nil || c.Len != nil ||
		c.Pattern != "" ||
		c.Email || c.UUID || c.Date || c.Time || c.DateTime
}

// HasNumberRules reports whether a rule applies only to a number.
func (c Rules) HasNumberRules() bool { return c.Min != nil || c.Max != nil }

// HasStringRules reports whether a rule applies only to a string.
func (c Rules) HasStringRules() bool {
	return c.MinLen != nil || c.MaxLen != nil || c.Len != nil || c.HasFormatRules()
}

// HasFormatRules reports whether a rule checks a string's format, which is
// skipped for an empty string.
func (c Rules) HasFormatRules() bool {
	return c.Pattern != "" || c.Email || c.UUID || c.Date || c.Time || c.DateTime
}

// Parse reads a check tag value. Invalid syntax, unknown rules and invalid
// patterns fail here; whether a rule suits the field's type does not.
func Parse(raw string) (Rules, error) {
	var c Rules
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return c, nil
	}
	rest := raw
	if i := indexPatternToken(raw); i >= 0 {
		// pattern= must be the last token; its value may contain commas.
		c.Pattern = raw[i+len("pattern="):]
		if c.Pattern == "" {
			return c, fmt.Errorf("check: empty pattern")
		}
		if _, err := regexp.Compile(c.Pattern); err != nil {
			return c, fmt.Errorf("check: invalid pattern: %w", err)
		}
		rest = strings.TrimSpace(strings.TrimSuffix(raw[:i], ","))
	}
	if rest != "" {
		for _, tok := range strings.Split(rest, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			if err := applyToken(&c, tok); err != nil {
				return Rules{}, err
			}
		}
	}
	return c, nil
}

func indexPatternToken(s string) int {
	if strings.HasPrefix(s, "pattern=") {
		return 0
	}
	if i := strings.Index(s, ",pattern="); i >= 0 {
		return i + 1 // point at 'p'
	}
	return -1
}

func applyToken(c *Rules, tok string) error {
	if key, val, ok := strings.Cut(tok, "="); ok {
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "min":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return fmt.Errorf("check: invalid min %q", val)
			}
			c.Min = &n
		case "max":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return fmt.Errorf("check: invalid max %q", val)
			}
			c.Max = &n
		case "minlen":
			n, err := strconv.Atoi(val)
			if err != nil {
				return fmt.Errorf("check: invalid minlen %q", val)
			}
			c.MinLen = &n
		case "maxlen":
			n, err := strconv.Atoi(val)
			if err != nil {
				return fmt.Errorf("check: invalid maxlen %q", val)
			}
			c.MaxLen = &n
		case "len":
			n, err := strconv.Atoi(val)
			if err != nil {
				return fmt.Errorf("check: invalid len %q", val)
			}
			c.Len = &n
		case "enum":
			return fmt.Errorf("check: enum is not a check rule; use the struct tag enum:%q instead", strings.ReplaceAll(val, "|", ","))
		case "default":
			return fmt.Errorf("check: default is not a check rule; use the struct tag default:%q instead", val)
		case "pattern":
			return fmt.Errorf("check: pattern= must be the last rule")
		default:
			return fmt.Errorf("check: unknown rule %q", key)
		}
		return nil
	}
	switch tok {
	case "required":
		c.Required = true
	case "email":
		c.Email = true
	case "uuid":
		c.UUID = true
	case "date":
		c.Date = true
	case "time":
		c.Time = true
	case "datetime":
		c.DateTime = true
	default:
		return fmt.Errorf("check: unknown rule %q", tok)
	}
	return nil
}

// SplitEnum reads an enum tag value into its values, which the caller still
// has to parse as the field's type.
func SplitEnum(raw string) ([]string, error) {
	if raw == "" {
		return nil, fmt.Errorf("enum: empty enum")
	}
	var values []string
	for _, v := range strings.Split(raw, ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil, fmt.Errorf("enum: empty enum value in %q", raw)
		}
		values = append(values, v)
	}
	return values, nil
}

// The failure messages, one per rule.
const (
	RequiredMessage = "required"
	EmailMessage    = "must be a valid email"
	UUIDMessage     = "must be a valid uuid"
	DateMessage     = "must be ISO date"
	TimeMessage     = "must be ISO time"
	DateTimeMessage = "must be RFC3339 datetime"
	PatternMessage  = "must match pattern"
)

// MinMessage is the failure of min=n.
func MinMessage(n float64) string { return fmt.Sprintf("must be >= %v", number(n)) }

// MaxMessage is the failure of max=n.
func MaxMessage(n float64) string { return fmt.Sprintf("must be <= %v", number(n)) }

// MinLenMessage is the failure of minlen=n.
func MinLenMessage(n int) string { return fmt.Sprintf("length must be >= %d", n) }

// MaxLenMessage is the failure of maxlen=n.
func MaxLenMessage(n int) string { return fmt.Sprintf("length must be <= %d", n) }

// LenMessage is the failure of len=n.
func LenMessage(n int) string { return fmt.Sprintf("length must be %d", n) }

// EnumMessage is the failure of an enum tag.
func EnumMessage(values []string) string { return "must be one of: " + strings.Join(values, ", ") }

// number prints a whole bound without a fraction, so min=1 reads as 1.
func number(f float64) any {
	if f == float64(int64(f)) {
		return int64(f)
	}
	return f
}
