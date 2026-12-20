package sqlguard

import "testing"

func TestOperation(t *testing.T) {
	for _, tc := range []struct {
		sql, operation        string
		read, write, multiple bool
	}{
		{" /* comment */ seLect ';';", "SELECT", true, false, false},
		{"# header\nSHOW TABLES", "SHOW", true, false, false},
		{"DESC t", "DESCRIBE", true, false, false},
		{"DESCRIBE t", "DESCRIBE", true, false, false},
		{"EXPLAIN SELECT analyze FROM t", "EXPLAIN", true, false, false},
		{"EXPLAIN /* gap */ ANALYZE SELECT 1", "EXPLAIN_ANALYZE", false, false, false},
		{"INSERT INTO t VALUES (1)", "INSERT", false, true, false},
		{"UPDATE t SET x=1", "UPDATE", false, true, false},
		{"DELETE FROM t", "DELETE", false, true, false},
		{"REPLACE INTO t VALUES (1)", "REPLACE", false, true, false},
		{"CREATE TABLE t (x int)", "CREATE", false, true, false},
		{"ALTER TABLE t ADD x int", "ALTER", false, true, false},
		{"DROP TABLE t", "DROP", false, true, false},
		{"TRUNCATE TABLE t", "TRUNCATE", false, true, false},
		{"RENAME TABLE a TO b", "RENAME", false, true, false},
		{"WITH a AS (SELECT 1), b AS (SELECT * FROM a) SELECT * FROM b", "OTHER", true, false, false},
		{"SELECT 1; DELETE FROM t", "OTHER", true, false, true},
		{"/*!50000 SELECT 1 */", "OTHER", false, false, false},
		{"SENSITIVE_UNKNOWN data", "OTHER", false, false, false},
		{"SELECT 'a\\'; DELETE FROM t", "OTHER", true, false, false},
		{"UPDATE t SET x=LOAD_FILE('fixture')", "UPDATE", false, true, false},
		{"`SELECT` value", "OTHER", true, false, false},
		{"SELECT(1)", "SELECT", false, false, false},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			a := Analyze(tc.sql)
			if got := a.Operation(); got != tc.operation {
				t.Errorf("operation = %q, want %q", got, tc.operation)
			}
			if a.IsReadOnly() != tc.read || a.IsWrite() != tc.write || a.HasMultipleStatements() != tc.multiple {
				t.Fatal("SQL policy changed")
			}
		})
	}
}
