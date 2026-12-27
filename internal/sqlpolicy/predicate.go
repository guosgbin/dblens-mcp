package sqlpolicy

import (
	"slices"
	"strings"

	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/format"
	"github.com/pingcap/tidb/pkg/parser/opcode"
	driver "github.com/pingcap/tidb/pkg/parser/test_driver"
)

// validPredicate reports whether a WHERE clause can limit the rows an UPDATE
// or DELETE touches. It is a structural reading only: a clause that passes is
// not a promise about the number of affected rows.
func validPredicate(where ast.ExprNode) bool {
	return !unbounded(where)
}

// unbounded reports whether a condition plainly matches every row, or might.
func unbounded(e ast.ExprNode) bool {
	// A subquery's result cannot be read from the statement, and a condition
	// without a column is the same for every row.
	if containsNode(e, isSubquery) || !containsNode(e, isColumn) {
		return true
	}
	switch x := strip(e).(type) {
	case *ast.UnaryOperationExpr:
		return x.Op == opcode.Not && obviouslyFalse(x.V)
	case *ast.BinaryOperationExpr:
		switch x.Op {
		case opcode.LogicAnd:
			return unbounded(x.L) && unbounded(x.R)
		case opcode.LogicOr:
			return orHasConjunctiveBranch(x) ||
				orHasComplementary(x, comparisonKey) ||
				orHasComplementary(x, inListKey) ||
				orHasComplementary(x, betweenKey) ||
				orHasComplementary(x, nullKey) ||
				unbounded(x.L) || unbounded(x.R)
		}
		return sameExpr(x.L, x.R) && (x.Op == opcode.EQ || x.Op == opcode.GE || x.Op == opcode.LE || x.Op == opcode.NullEQ)
	case *ast.IsTruthExpr:
		// IS TRUE and IS NOT FALSE keep every row whose expression is plainly true.
		return x.Not == (x.True == 0) && unbounded(x.Expr)
	case *ast.PatternLikeOrIlikeExpr:
		return !x.Not && !x.EscapeExplicit && likeMatchesAll(x.Pattern)
	}
	return false
}

// obviouslyFalse reports whether a condition plainly matches no row, so that
// its negation matches every row.
func obviouslyFalse(e ast.ExprNode) bool {
	switch x := strip(e).(type) {
	case *driver.ValueExpr:
		truth, ok := constantTruth(x)
		return ok && !truth
	case *ast.UnaryOperationExpr:
		return x.Op == opcode.Not && unbounded(x.V)
	case *ast.BinaryOperationExpr:
		switch x.Op {
		case opcode.LogicAnd:
			return obviouslyFalse(x.L) || obviouslyFalse(x.R)
		case opcode.LogicOr:
			return obviouslyFalse(x.L) && obviouslyFalse(x.R)
		}
		if truth, ok := constantComparison(x.L, x.Op, x.R); ok {
			return !truth
		}
		return sameExpr(x.L, x.R) && (x.Op == opcode.NE || x.Op == opcode.GT || x.Op == opcode.LT)
	case *ast.IsTruthExpr:
		// IS FALSE and IS NOT TRUE keep no row whose expression is plainly true.
		return x.Not == (x.True == 1) && unbounded(x.Expr)
	}
	return false
}

// OR branches

// orHasConjunctiveBranch reports whether any branch of the OR chain holds an
// AND group. Such a branch can be written to cover what the others miss.
func orHasConjunctiveBranch(e ast.ExprNode) bool {
	found := false
	orBranches(e, func(branch ast.ExprNode) {
		if group, ok := strip(branch).(*ast.BinaryOperationExpr); ok && group.Op == opcode.LogicAnd {
			found = true
		}
	})
	return found
}

// branchKey identifies one OR branch so that two branches can be recognized
// as opposites. negated is flipped for each NOT on the way.
type branchKey struct {
	text    string
	negated bool
}

// orHasComplementary reports whether two branches of the OR chain are the
// same check and its negation.
func orHasComplementary(e ast.ExprNode, key func(ast.ExprNode) (branchKey, bool)) bool {
	var keys []branchKey
	orBranches(e, func(branch ast.ExprNode) {
		if k, ok := key(branch); ok {
			keys = append(keys, k)
		}
	})
	for i, k := range keys {
		for _, other := range keys[i+1:] {
			if k.text == other.text && k.negated != other.negated {
				return true
			}
		}
	}
	return false
}

// orBranches calls visit for every branch of an OR chain.
func orBranches(e ast.ExprNode, visit func(ast.ExprNode)) {
	e = strip(e)
	if or, ok := e.(*ast.BinaryOperationExpr); ok && or.Op == opcode.LogicOr {
		orBranches(or.L, visit)
		orBranches(or.R, visit)
		return
	}
	visit(e)
}

// unnegate strips parentheses and one leading NOT, reporting the NOT.
func unnegate(e ast.ExprNode) (inner ast.ExprNode, not bool) {
	e = strip(e)
	if neg, ok := e.(*ast.UnaryOperationExpr); ok && neg.Op == opcode.Not {
		return strip(neg.V), true
	}
	return e, false
}

func comparisonKey(branch ast.ExprNode) (branchKey, bool) {
	e, not := unnegate(branch)
	cmp, ok := e.(*ast.BinaryOperationExpr)
	if !ok || !isComparison(cmp.Op) || !containsNode(cmp, isColumn) {
		return branchKey{}, false
	}
	op := cmp.Op
	left, right := text(cmp.L), text(cmp.R)
	if left > right {
		left, right = right, left
		op = reversed[op]
	}
	// Each comparison is written as one of three base forms, optionally negated,
	// so that "a = 1" and "a <> 1" get the same text and opposite flags.
	base := comparisonBase[op]
	return branchKey{left + base.op.String() + right, base.negated != not}, true
}

var comparisonBase = map[opcode.Op]struct {
	op      opcode.Op
	negated bool
}{
	opcode.EQ: {opcode.EQ, false}, opcode.NE: {opcode.EQ, true},
	opcode.GT: {opcode.GT, false}, opcode.LE: {opcode.GT, true},
	opcode.GE: {opcode.GE, false}, opcode.LT: {opcode.GE, true},
	opcode.NullEQ: {opcode.NullEQ, false},
}

var reversed = map[opcode.Op]opcode.Op{
	opcode.GT: opcode.LT, opcode.LT: opcode.GT,
	opcode.GE: opcode.LE, opcode.LE: opcode.GE,
	opcode.EQ: opcode.EQ, opcode.NE: opcode.NE, opcode.NullEQ: opcode.NullEQ,
}

func inListKey(branch ast.ExprNode) (branchKey, bool) {
	e, not := unnegate(branch)
	in, ok := e.(*ast.PatternInExpr)
	if !ok || in.Sel != nil || len(in.List) == 0 || !containsNode(in.Expr, isColumn) {
		return branchKey{}, false
	}
	items := make([]string, len(in.List))
	constant := true
	for i, item := range in.List {
		value, isValue := strip(item).(*driver.ValueExpr)
		items[i] = text(item)
		constant = constant && isValue && value != nil
	}
	if constant {
		// The order of literals does not change the list.
		slices.Sort(items)
		items = slices.Compact(items)
	}
	return branchKey{text(in.Expr) + " IN " + strings.Join(items, ","), in.Not != not}, true
}

func betweenKey(branch ast.ExprNode) (branchKey, bool) {
	e, not := unnegate(branch)
	between, ok := e.(*ast.BetweenExpr)
	if !ok || !containsNode(between.Expr, isColumn) {
		return branchKey{}, false
	}
	key := text(between.Expr) + " BETWEEN " + text(between.Left) + " AND " + text(between.Right)
	return branchKey{key, between.Not != not}, true
}

func nullKey(branch ast.ExprNode) (branchKey, bool) {
	e, not := unnegate(branch)
	isNull, ok := e.(*ast.IsNullExpr)
	if !ok {
		return branchKey{}, false
	}
	return branchKey{text(isNull.Expr), isNull.Not != not}, true
}

// Constants

func isComparison(op opcode.Op) bool {
	_, isOrdering := reversed[op]
	return isOrdering || op == opcode.EQ || op == opcode.NE || op == opcode.NullEQ
}

// constantComparison evaluates a comparison between two literals.
func constantComparison(l ast.ExprNode, op opcode.Op, r ast.ExprNode) (truth, ok bool) {
	lv, lok := strip(l).(*driver.ValueExpr)
	rv, rok := strip(r).(*driver.ValueExpr)
	if !lok || !rok || lv == nil || rv == nil {
		return false, false
	}
	switch op {
	case opcode.EQ, opcode.NullEQ:
		return sameConstant(lv, rv), true
	case opcode.NE:
		return !sameConstant(lv, rv), true
	}
	left, lok := constantNumber(lv)
	right, rok := constantNumber(rv)
	if !lok || !rok {
		return false, false
	}
	switch op {
	case opcode.GT:
		return left > right, true
	case opcode.LT:
		return left < right, true
	case opcode.GE:
		return left >= right, true
	case opcode.LE:
		return left <= right, true
	}
	return false, false
}

func sameConstant(a, b *driver.ValueExpr) bool {
	an, aok := constantNumber(a)
	bn, bok := constantNumber(b)
	if aok && bok {
		return an == bn
	}
	return text(a) == text(b)
}

// constantNumber reads a literal as a number. TRUE and FALSE count as 1 and 0.
func constantNumber(v *driver.ValueExpr) (float64, bool) {
	switch n := v.GetValue().(type) {
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

// constantTruth reads a literal as MySQL does in a condition: NULL and 0 are
// false, every other number and TRUE are true.
func constantTruth(v *driver.ValueExpr) (truth, ok bool) {
	if v.GetValue() == nil {
		return false, true
	}
	n, ok := constantNumber(v)
	return n != 0, ok
}

func likeMatchesAll(pattern ast.ExprNode) bool {
	value, ok := strip(pattern).(*driver.ValueExpr)
	if !ok || value == nil {
		return false
	}
	s, ok := value.GetValue().(string)
	return ok && s != "" && strings.Trim(s, "%") == ""
}

// Tree helpers

// finder stops an AST walk at the first node that matches.
type finder struct {
	match func(ast.Node) bool
	found bool
}

// Enter returns true to skip the children once the node is found.
func (f *finder) Enter(n ast.Node) bool {
	f.found = f.match(n)
	return f.found
}

func (f *finder) Leave(ast.Node) bool { return !f.found }

func containsNode(e ast.Node, match func(ast.Node) bool) bool {
	f := &finder{match: match}
	ast.Walk(e, f)
	return f.found
}

func isColumn(n ast.Node) bool {
	_, ok := n.(*ast.ColumnNameExpr)
	return ok
}

func isSubquery(n ast.Node) bool {
	_, ok := n.(*ast.SubqueryExpr)
	return ok
}

// strip removes the parentheses around an expression.
func strip(e ast.ExprNode) ast.ExprNode {
	for {
		paren, ok := e.(*ast.ParenthesesExpr)
		if !ok || paren == nil {
			return e
		}
		e = paren.Expr
	}
}

// sameExpr compares two expressions by their restored text.
func sameExpr(a, b ast.ExprNode) bool {
	return text(strip(a)) == text(strip(b))
}

func text(n ast.Node) string {
	var sb strings.Builder
	_ = n.Restore(format.NewRestoreCtx(format.DefaultRestoreFlags, &sb))
	return sb.String()
}
