package sqlpolicy

import (
	"fmt"
	"testing"
)

// Each condition is placed in an UPDATE and in a DELETE. A condition that
// plainly matches every row, or might, makes the statement high-risk.
func TestWhereValidity(t *testing.T) {
	cases := []struct {
		where string
		valid bool
	}{
		// No column reference: the condition is the same for every row.
		{"1 = 1", false},
		{"TRUE", false},
		{"1 = 0", false},
		{"0", false},
		{"'x'", false},
		{"1 < 2", false},
		{"NOW()", false},
		{"NULL IS NULL", false},
		// A subquery: its result cannot be read from the statement alone.
		{"id IN (SELECT id FROM s)", false},
		{"EXISTS (SELECT 1)", false},
		{"id = (SELECT MAX(id) FROM s)", false},
		// Comparing an expression with itself.
		{"a = a", false},
		{"a >= a", false},
		{"a <=> a", false},
		// A LIKE pattern made only of wildcards.
		{"a LIKE '%%'", false},
		{"a LIKE '%'", false},
		// Two OR branches that together cover every row.
		{"a = 1 OR a <> 1", false},
		{"a = 1 OR a != 1", false},
		{"a IS NULL OR a IS NOT NULL", false},
		{"a IN (1, 2) OR a NOT IN (1, 2)", false},
		{"a IN (2, 1) OR a NOT IN (1, 1, 2)", false},
		{"a BETWEEN 1 AND 5 OR a NOT BETWEEN 1 AND 5", false},
		// An OR branch that is an AND group can be built to cover every row.
		{"a = 1 AND b = 2 OR c = 3", false},
		{"a = 1 OR (b = 2 AND c = 3)", false},
		// Negation of something that is plainly false.
		{"NOT (1 = 0)", false},
		{"NOT (1 > 2)", false},
		{"NOT (a <> a)", false},
		{"NOT 0", false},
		{"NOT FALSE", false},
		{"NOT NULL", false},
		{"NOT (0 IS FALSE)", false},
		{"NOT (1 IS NOT TRUE)", false},
		{"NOT (1 = 0 AND b = 2)", false},
		{"NOT (FALSE AND b = 2)", false},
		{"a = 1 OR NOT (a = 1)", false},
		// One OR branch alone matches every row.
		{"a = 1 OR 1 = 1", false},
		// Conditions that do limit rows.
		{"a = 1", true},
		{"t.a = 1", true},
		{"a > 1 AND b < 5", true},
		{"(a = 1 OR a = 2) AND b = 3", true},
		{"a = 1 AND 1 = 1", true},
		{"a BETWEEN 1 AND 10", true},
		{"a IN (1, 2)", true},
		{"a LIKE 'abc%'", true},
		{"a NOT LIKE 'abc%'", true},
		{"a LIKE '%%' AND b = 1", true},
		{"NOT (a = 1)", true},
		{"NOT (1 = 0 OR b = 2)", true},
		{"NOT (a IS FALSE)", true},
		{"a IS NULL", true},
		{"a IS NOT NULL", true},
		{"a IS TRUE", true},
		{"created_at > NOW() - INTERVAL 1 DAY", true},
		{"COALESCE(a, 1) = 1", true},
		{"a = 1 OR b = 2", true},
		{"a > a", true},
	}
	for _, tc := range cases {
		for _, tmpl := range []string{"UPDATE t SET x = 1 WHERE %s", "DELETE FROM t WHERE %s"} {
			sql := fmt.Sprintf(tmpl, tc.where)
			want := RiskDangerous
			if tc.valid {
				want = RiskWrite
			}
			if d := Inspect(sql); d.Risk != want {
				t.Errorf("Inspect(%q).Risk = %q, want %q", sql, d.Risk, want)
			}
		}
	}
}
