package htmlbind

import (
	"fmt"
	"strings"

	"github.com/shibukawa/tinybind-go/templates/internal/syntax"
)

// ServerActionAttr is the reserved attribute naming a Go handler instead of a
// URL. It never reaches the output; the compiler replaces it with the attribute
// that carries the handler's endpoint.
//
// See decision:server-action-lowering. The value is a static handler name
// because the symbol has to resolve at generation, and only the caller can
// resolve it: the URL depends on the route the template serves, which the
// compiler cannot see. That is why lowering takes two passes, with [ActionRefs]
// reporting what a module references and GenerateOptions.ServerActions carrying
// the answers back.
const ServerActionAttr = "server-action"

// DefaultActionAttr is the attribute the lowering writes when
// GenerateOptions.ServerActionAttr is empty. A framework driving its own client
// library points it at that library's vocabulary instead.
const DefaultActionAttr = "data-tb-action"

// DefaultActionSelectorField is the hidden field a form carries to say which
// handler a native submit is for. The form posts to its own page, so the URL no
// longer identifies the handler and this does.
const DefaultActionSelectorField = "_action"

// serverActionName returns the handler an element names, if it names one. It is
// what lets a form be recognized as unsafe before the attribute loop runs: the
// generator writes method="post" onto such a form, so the absence of an authored
// method says nothing about whether a token is needed.
func serverActionName(node *ElementNode) (string, bool) {
	for _, attribute := range node.Attributes {
		if attribute.Name != ServerActionAttr {
			continue
		}
		name, static := staticAttributeText(attribute)
		return name, static
	}
	return "", false
}

// ActionNameMode decides what a server-action value may name.
type ActionNameMode uint8

const (
	// ActionNamesGo accepts an exported Go identifier, resolved through
	// ServerActions first and ServerActionResolver second. It is the default.
	ActionNamesGo ActionNameMode = iota
	// ActionNamesResolved also accepts an operation ID: a name of letters,
	// digits, underscores, hyphens, and dots, at most 128 bytes long, that is
	// not an exported Go identifier, such as users.retire. An operation ID is
	// resolved only through ServerActionResolver, and a native submit carries
	// it verbatim as the selector, so the framework that owns the resolver also
	// owns the dispatch.
	ActionNamesResolved
)

// maxOperationID is the longest operation ID accepted, which is the limit MCP
// puts on a tool name.
const maxOperationID = 128

// isOperationID reports the shape of an operation ID.
func isOperationID(name string) bool {
	if name == "" || len(name) > maxOperationID {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}

// isOperation reports whether a server-action value names an operation rather
// than a Go handler.
func (c *compiler) isOperation(name string) bool {
	return c.actionNames == ActionNamesResolved && !isExportedGoIdent(name) && isOperationID(name)
}

// actionSelectorFor is the selector a native submit carries for a name: the
// operation ID itself, or the one the caller supplied for a Go handler.
func (c *compiler) actionSelectorFor(name string) string {
	if c.isOperation(name) {
		return name
	}
	return c.actionSelectors[name]
}

// ActionRef is one server-action reference found in a template.
type ActionRef struct {
	// Component is the declaration the reference appears in.
	Component string
	// Handler is the Go function name the attribute named, or the operation ID
	// when Operation is set.
	Handler string
	// Operation marks a reference naming an operation ID rather than a Go
	// handler, which only [ActionNamesResolved] accepts.
	Operation bool
	// Element is the element carrying the attribute, such as form or button.
	Element string
	// Pos is the attribute position, for a diagnostic that can quote the source.
	Pos Position
	// Fields are the named controls inside a form carrying the attribute, in
	// source order. They are reported so a framework can check a form against
	// what its handler takes; this module checks nothing about them.
	Fields []FormField
	// FieldsIncomplete marks a form whose controls cannot all be read here: it
	// calls a component, renders a slot, or names a control with an expression.
	// Fields is then what could be read, and a check that a required input is
	// present has to allow for the rest.
	FieldsIncomplete bool
	// Guards are the optional names whose presence tests enclose the reference
	// within its component, outermost first: a form inside {if viewer} reports
	// viewer. A test in a component that renders this one is not seen, and nil
	// means no enclosing test.
	Guards []string
}

// FormField is one named control inside a server-action form.
type FormField struct {
	// Name is the control's static name attribute.
	Name string
	// Element is input, select, textarea, or button.
	Element string
	// Type is the static type attribute as written, empty when absent.
	Type string
	// Required reports the required attribute.
	Required bool
	// Conditional marks a control inside an if, for, or await block, which a
	// submit may not carry.
	Conditional bool
	Pos         Position
}

// formControls are the elements whose name a submit carries.
var formControls = map[string]bool{"input": true, "select": true, "textarea": true, "button": true}

// collectFormFields reads the named controls of one form body.
func collectFormFields(nodes []Node) ([]FormField, bool) {
	var fields []FormField
	incomplete := false
	var walk func(nodes []Node, conditional bool)
	walk = func(nodes []Node, conditional bool) {
		for _, node := range nodes {
			switch node := node.(type) {
			case *ElementNode:
				if formControls[node.Name] {
					for _, attribute := range node.Attributes {
						if attribute.Name != "name" {
							continue
						}
						name, static := staticAttributeText(attribute)
						if !static {
							incomplete = true
							break
						}
						field := FormField{Name: name, Element: node.Name, Required: hasAttribute(node, "required"),
							Conditional: conditional, Pos: node.Pos}
						if value, dynamic := staticAttribute(node, "type"); !dynamic {
							field.Type = value
						}
						fields = append(fields, field)
					}
				}
				walk(node.Children, conditional)
			case *ComponentNode, *SlotNode:
				incomplete = true
			case *syntax.IfNode:
				walk(node.Then, true)
				walk(node.Else, true)
			case *syntax.ForNode:
				walk(node.Body, true)
			case *syntax.ValNode:
				walk(node.Body, conditional)
			case *syntax.AwaitNode:
				walk(node.Primary, true)
				walk(node.Fallback, true)
				walk(node.Recover, true)
			}
		}
	}
	walk(nodes, false)
	return fields, incomplete
}

// ActionRefs parses and analyzes a template module and returns every
// server-action reference it makes, in source order.
//
// It is the first of the two passes lowering needs: a caller resolves these
// names against the Go package beside the template, derives an endpoint URL for
// each, and passes the result to [Generate] as GenerateOptions.ServerActions.
//
// Like [Signatures] it runs the same analysis [Generate] does, so a module that
// fails to compile fails here with the same diagnostic rather than yielding a
// partial answer.
func ActionRefs(filename string, source []byte, options ...AnalysisOption) ([]ActionRef, error) {
	module, err := Parse(filename, source)
	if err != nil {
		return nil, err
	}
	bindings, err := applyAnalysisOptions(options)
	if err != nil {
		return nil, err
	}
	compiler := newCompiler(filename, string(source), module, true)
	compiler.bindings = bindings
	compiler.applyAnalysisInputs(options)
	if err := compiler.analyze(); err != nil {
		return nil, err
	}
	return compiler.actions, nil
}

// analyzeServerAction validates one server-action attribute and records the
// reference. element is the element carrying it, which decides what else on
// that element is contradictory.
func (c *compiler) analyzeServerAction(element string, attribute Attribute, siblings []Attribute) error {
	if attribute.Boolean {
		return c.error(attribute.Pos, ServerActionAttr+" must name a Go function, as in "+
			ServerActionAttr+`="Update"`)
	}
	name, static := staticAttributeText(attribute)
	if !static {
		return c.error(attribute.Pos, ServerActionAttr+
			" must be a literal function name; a computed value cannot be resolved at generation")
	}
	operation := c.isOperation(name)
	if !isExportedGoIdent(name) && !operation {
		if c.actionNames == ActionNamesResolved {
			return c.error(attribute.Pos, ServerActionAttr+" value "+quoteName(name)+
				" must be an exported Go function name or an operation ID of letters, digits, '_', '-' and '.', at most 128 bytes")
		}
		return c.error(attribute.Pos, ServerActionAttr+" value "+quoteName(name)+
			" must be an exported Go function name")
	}
	if name == ReservedPageFunc {
		return c.error(attribute.Pos, ServerActionAttr+" cannot name "+ReservedPageFunc+
			", which is the page's own entry point rather than a server action")
	}

	// A form carrying an author-written action would submit somewhere other than
	// the handler it names, and a method other than post cannot reach one at all.
	if element == "form" {
		for _, sibling := range siblings {
			switch sibling.Name {
			case "action":
				return c.error(sibling.Pos, "a form carrying "+ServerActionAttr+
					" cannot also carry action; the generator supplies the target")
			case "method":
				if value, ok := staticAttributeText(sibling); !ok || !strings.EqualFold(value, "post") {
					return c.error(sibling.Pos, "a form carrying "+ServerActionAttr+
						` must use method="post"`)
				}
			}
		}
	}

	component := ""
	if c.current != nil && c.current.decl != nil {
		component = c.current.decl.Name
	}
	c.actions = append(c.actions, ActionRef{
		Component: component,
		Handler:   name,
		Operation: operation,
		Element:   element,
		Pos:       attribute.Pos,
		Guards:    append([]string(nil), c.guards...),
	})
	return nil
}

// attachFormFields records the controls of the form whose server-action was
// just analyzed.
func (c *compiler) attachFormFields(node *ElementNode) {
	if node.Name != "form" || len(c.actions) == 0 {
		return
	}
	ref := &c.actions[len(c.actions)-1]
	ref.Fields, ref.FieldsIncomplete = collectFormFields(node.Children)
}

// ReservedPageFunc is the Go entry point name a route package gives its own
// page, which is therefore never a server action.
const ReservedPageFunc = "Load"

// isExportedGoIdent reports the shape a server action name must have. The check
// is spelled here rather than borrowed from go/token because the value is
// template source at this point, and the diagnostic should name the template
// position rather than a Go parse failure.
func isExportedGoIdent(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			if i == 0 {
				return false
			}
		case r >= 'A' && r <= 'Z':
		case r == '_':
			if i == 0 {
				return false
			}
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return name[0] >= 'A' && name[0] <= 'Z'
}

func quoteName(name string) string { return fmt.Sprintf("%q", name) }
