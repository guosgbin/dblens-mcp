package sqlpolicy

import (
	"fmt"
	"strings"
	"testing"
)

func rejectCategory(d Decision) string {
	if d.Reject == nil {
		return ""
	}
	return d.Reject.Category
}

// shortSQL keeps a 1 MiB test input out of the failure output.
func shortSQL(sql string) string {
	if len(sql) > 60 {
		return "\"" + sql[:40] + fmt.Sprintf("...(%d bytes)", len(sql))
	}
	return fmt.Sprintf("%q", sql)
}

// The input checks run before the statement is classified.
func TestInspectRejectsBadInput(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		category string
		message  string
	}{
		{"empty", "", InvalidInput, "sql is required"},
		{"whitespace only", "  \n\t ", UnparseableSQL, ""},
		{"comment only", "/* nothing here */", UnparseableSQL, ""},
		{"semicolon only", ";;;", UnparseableSQL, ""},
		{"syntax error", "SELCT 1", UnparseableSQL, "statement is not valid MySQL syntax or is not supported"},
		{"two statements", "SELECT 1; DROP TABLE t", MultiStatementRejected, "only one statement is allowed"},
		{"three statements", "SELECT 1; SELECT 2; SELECT 3", MultiStatementRejected, ""},
		{"too large", "SELECT '" + strings.Repeat("x", MaxTextBytes) + "'", UnparseableSQL, "statement exceeds the supported size limit"},
		// The default parse keeps the string open across the quote; the NO_BACKSLASH_ESCAPES
		// parse does not, so the same text is two statements there.
		{"escape hides a second statement", `SELECT 'a\'; DROP TABLE t`, MultiStatementRejected, ""},
		// Under NO_BACKSLASH_ESCAPES this is one statement with an alias; the default
		// parse fails, and a mode that cannot parse the text cannot run it either.
		{"valid only without backslash escapes", `SELECT 'a\' AS b`, "", ""},
	}
	for _, tc := range cases {
		d := Inspect(tc.sql)
		if got := rejectCategory(d); got != tc.category {
			t.Errorf("%s: Inspect(%s).Reject.Category = %q, want %q", tc.name, shortSQL(tc.sql), got, tc.category)
		}
		if tc.message != "" && (d.Reject == nil || d.Reject.Message != tc.message) {
			t.Errorf("%s: message = %+v, want %q", tc.name, d.Reject, tc.message)
		}
		if tc.category != "" && tc.category != InvalidInput && d.Risk != "" {
			t.Errorf("%s: Risk = %q, want empty for input rejected before classification", tc.name, d.Risk)
		}
	}
}

func TestInspectAcceptsWellFormedInput(t *testing.T) {
	atLimit := "SELECT 1 --" + strings.Repeat("x", MaxTextBytes-len("SELECT 1 --"))
	cases := []struct {
		name string
		sql  string
	}{
		{"simple", "SELECT 1"},
		{"trailing semicolon", "SELECT 1;"},
		{"comment then statement", "-- ; comment\nSELECT 1;"},
		{"semicolon inside a string", "SELECT 'a;b';"},
		{"size exactly at the limit", atLimit},
		{"backslash in a string", `SELECT 'C:\path'`},
		{"escaped quote", `SELECT 'it''s;'`},
		{"escaped quote with backslash", `SELECT 'it\'s; fine'`},
		{"executable comment", "SELECT 1 /*!50000 , 2 */"},
		{"executable comment with version gate", "/*!40101 SET @OLD_CHARACTER_SET_CLIENT=@@CHARACTER_SET_CLIENT */"},
	}
	for _, tc := range cases {
		if d := Inspect(tc.sql); d.Reject != nil {
			t.Errorf("%s: Inspect(%s) rejected with %+v", tc.name, shortSQL(tc.sql), d.Reject)
		}
	}
}

func TestInspectOperationOfRejectedInput(t *testing.T) {
	if d := Inspect(""); d.Operation != "" {
		t.Errorf("empty input: Operation = %q, want empty", d.Operation)
	}
	for _, sql := range []string{"SELCT 1", "SELECT 1; DROP TABLE t"} {
		if d := Inspect(sql); d.Operation != "OTHER" {
			t.Errorf("Inspect(%q).Operation = %q, want OTHER", sql, d.Operation)
		}
	}
}
