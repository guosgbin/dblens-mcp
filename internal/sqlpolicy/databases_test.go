package sqlpolicy

import (
	"slices"
	"testing"
)

// Every database a statement names, wherever the name appears.
func TestReferencedDatabases(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{"SELECT * FROM t", nil},
		{"SELECT * FROM otherdb.t", []string{"otherdb"}},
		{"SELECT * FROM shop.orders", []string{"shop"}},
		{"SELECT * FROM `other db`.t", []string{"other db"}},
		{"SELECT * FROM otherdb.订单表", []string{"otherdb"}},
		// The parser keeps the name as written.
		{"SELECT * FROM INFORMATION_SCHEMA.TABLES", []string{"INFORMATION_SCHEMA"}},
		{"SELECT * FROM t WHERE id IN (SELECT id FROM otherdb.s)", []string{"otherdb"}},
		{"WITH c AS (SELECT * FROM otherdb.s) SELECT * FROM c", []string{"otherdb"}},
		{"INSERT INTO shop.a SELECT * FROM otherdb.employees", []string{"otherdb", "shop"}},
		{"CREATE TABLE shop.new LIKE otherdb.src", []string{"otherdb", "shop"}},
		{"CREATE TABLE shop.new (id int, FOREIGN KEY (r) REFERENCES otherdb.p (id))", []string{"otherdb", "shop"}},
		{"SHOW TABLES FROM otherdb", []string{"otherdb"}},
		{"SHOW COLUMNS FROM t IN otherdb", []string{"otherdb"}},
		{"SHOW CREATE TABLE otherdb.t", []string{"otherdb"}},
		{"SHOW CREATE DATABASE otherdb", []string{"otherdb"}},
		{"DESC otherdb.t", []string{"otherdb"}},
		{"SELECT otherdb.f(1)", []string{"otherdb"}},
		{"UPDATE otherdb.t SET a = 1 WHERE id = 1", []string{"otherdb"}},
		{"DELETE FROM otherdb.t WHERE id = 1", []string{"otherdb"}},
		{"DROP TABLE otherdb.t", []string{"otherdb"}},
		{"ALTER TABLE otherdb.t ADD COLUMN a int", []string{"otherdb"}},
		{"CREATE INDEX i ON otherdb.t (a)", []string{"otherdb"}},
		{"TRUNCATE otherdb.t", []string{"otherdb"}},
		{"RENAME TABLE shop.a TO otherdb.b", []string{"otherdb", "shop"}},
		// "table.column" and a CTE name are not databases.
		{"SELECT orders.id FROM orders", nil},
		{"WITH shop AS (SELECT 1) SELECT * FROM shop", nil},
		{"SELECT 1", nil},
	}
	for _, tc := range cases {
		trees := parseTrees(tc.sql)
		if len(trees) == 0 || len(trees[0]) != 1 {
			t.Errorf("%q did not parse into one statement", tc.sql)
			continue
		}
		got := newTreeScan(trees[0][0]).databases
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("newTreeScan(%q).databases = %q, want %q", tc.sql, got, tc.want)
		}
	}
}
