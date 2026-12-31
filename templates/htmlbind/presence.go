package htmlbind

import (
	"github.com/shibukawa/tinybind-go/templates/internal/syntax"
)

// presenceTest is an if whose condition tests an optional value for presence
// rather than reading a bool: `{if viewer}`, or `{if not viewer}` for absence.
type presenceTest struct {
	// operand is the optional expression tested.
	operand Expr
	// negated is the `not`/`!` form, true when the value is absent.
	negated bool
	// narrowed is the identifier the branch where the value is present reads as
	// required, or empty when the operand is not a plain name.
	narrowed string
}

// presenceOperand recognizes a presence test. It answers the tested expression
// and whether the test is negated, or nil for any other condition.
func presenceOperand(condition Expr) (Expr, bool) {
	if unary, ok := condition.(*UnaryExpr); ok && (unary.Operator == "!" || unary.Operator == "not") {
		return unary.Operand, true
	}
	return condition, false
}

// testsPresence reports whether a value of type t is tested for presence when
// it stands as a condition. A bool? would be ambiguous between its presence and
// its value, and an html? is a fragment that carries its own absence, so both
// keep the rule that a condition must be bool.
func testsPresence(t valueType) bool {
	if !t.optional || t.async {
		return false
	}
	switch t.kind {
	case kindBool, kindHTML, kindInvalid:
		return false
	}
	return true
}

// analyzeCondition types an if condition. A bool is read as itself; an optional
// value of any other type is tested for presence, and a plain name tested that
// way reads as required in the branch where it is present.
func (c *compiler) analyzeCondition(node *syntax.IfNode, scope map[string]valueType) (*presenceTest, error) {
	operand, negated := presenceOperand(node.Condition)
	if operand != node.Condition {
		// Typed first on its own, so a negated bool still reaches the ordinary
		// rule below with its own diagnostics.
		t, err := c.infer(operand, scope)
		if err != nil {
			return nil, err
		}
		if testsPresence(t) {
			return c.presenceTest(node, operand, negated), nil
		}
	}
	t, err := c.infer(node.Condition, scope)
	if err != nil {
		return nil, err
	}
	if testsPresence(t) {
		return c.presenceTest(node, node.Condition, false), nil
	}
	if t.kind == kindBool && t.optional {
		return nil, c.error(exprPos(node.Condition), "if condition is bool?, which could mean its presence or its value; "+
			"test its presence with x != null, or pass a bool")
	}
	if t.kind != kindBool || t.optional {
		return nil, c.error(exprPos(node.Condition), "if condition must be bool, or an optional value to test for presence")
	}
	return nil, nil
}

func (c *compiler) presenceTest(node *syntax.IfNode, operand Expr, negated bool) *presenceTest {
	test := &presenceTest{operand: operand, negated: negated}
	if identifier, ok := operand.(*IdentifierExpr); ok {
		test.narrowed = identifier.Name
	}
	c.presenceTests[node] = test
	return test
}

// branchScopes are the scopes the two branches of an if are analyzed in: the
// enclosing one, except that a presence test of a name makes it required in the
// branch where it is present.
func (test *presenceTest) branchScopes(scope map[string]valueType) (then, otherwise map[string]valueType) {
	then, otherwise = copyScope(scope), copyScope(scope)
	if test == nil || test.narrowed == "" {
		return then, otherwise
	}
	present := then
	if test.negated {
		present = otherwise
	}
	present[test.narrowed] = scope[test.narrowed].required()
	return then, otherwise
}

// presentGuard is the name a branch is guarded by when the value is known to be
// present there, for ActionRef.Guards, or empty for the other branch.
func (test *presenceTest) presentGuard(thenBranch bool) string {
	if test == nil || test.narrowed == "" || test.negated == thenBranch {
		return ""
	}
	return test.narrowed
}

// analyzeBranch analyzes one branch of an if, with guard, when set, enclosing
// it for the forms it holds.
func (c *compiler) analyzeBranch(nodes []Node, scope map[string]valueType, guard string) error {
	if guard == "" {
		return c.analyzeNodes(nodes, scope)
	}
	c.guards = append(c.guards, guard)
	defer func() { c.guards = c.guards[:len(c.guards)-1] }()
	return c.analyzeNodes(nodes, scope)
}

// presenceHint says how to read an optional name, for the diagnostic refusing a
// field read on it.
func presenceHint(object Expr) string {
	if identifier, ok := object.(*IdentifierExpr); ok {
		return "; read it inside {if " + identifier.Name + "}, where it is present"
	}
	return "; bind it with {val} and test the name with {if}, where it is present"
}
