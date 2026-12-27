package sqlpolicy

import "testing"

// Each row is one statement with the risk level and audit label its syntax
// tree must produce.
func TestClassification(t *testing.T) {
	cases := []struct {
		sql  string
		risk string
		op   string
	}{
		// Read-only statements.
		{"SELECT 1", RiskReadOnly, "SELECT"},
		{"select * from t where a = 1", RiskReadOnly, "SELECT"},
		{"SELECT * FROM a JOIN b ON a.id = b.id", RiskReadOnly, "SELECT"},
		{"SELECT 1 UNION ALL SELECT 2", RiskReadOnly, "SELECT"},
		{"WITH c AS (SELECT 1) SELECT * FROM c", RiskReadOnly, "SELECT"},
		{"TABLE t", RiskReadOnly, "SELECT"},
		{"VALUES ROW(1), ROW(2)", RiskReadOnly, "SELECT"},
		{"SHOW TABLES", RiskReadOnly, "SHOW"},
		{"SHOW CREATE TABLE t", RiskReadOnly, "SHOW"},
		{"DESC t", RiskReadOnly, "DESCRIBE"},
		{"DESCRIBE t", RiskReadOnly, "DESCRIBE"},
		{"EXPLAIN SELECT 1", RiskReadOnly, "EXPLAIN"},
		{"EXPLAIN FORMAT=JSON SELECT 1", RiskReadOnly, "EXPLAIN"},
		{"EXPLAIN SELECT analyze_count FROM t", RiskReadOnly, "EXPLAIN"},
		{"SELECT @x", RiskReadOnly, "SELECT"},
		{"SELECT @@version", RiskReadOnly, "SELECT"},
		// Locking words that are data or names, not clauses.
		{"SELECT lock_in_share_mode FROM t", RiskReadOnly, "SELECT"},
		{"SELECT 'LOCK IN SHARE MODE'", RiskReadOnly, "SELECT"},
		{"SELECT * FROM t WHERE note = 'FOR UPDATE'", RiskReadOnly, "SELECT"},
		{"SELECT 'INTO OUTFILE'", RiskReadOnly, "SELECT"},
		{"SELECT 1 -- INTO OUTFILE '/tmp/x'", RiskReadOnly, "SELECT"},
		{"SELECT 1 /* note: INTO OUTFILE */", RiskReadOnly, "SELECT"},
		{"SELECT IS_FREE_LOCK('a')", RiskReadOnly, "SELECT"},
		// Locking reads are high-risk wherever the clause appears.
		{"SELECT * FROM t FOR UPDATE", RiskDangerous, "SELECT"},
		{"SELECT * FROM t FOR SHARE", RiskDangerous, "SELECT"},
		{"SELECT * FROM t LOCK IN SHARE MODE", RiskDangerous, "SELECT"},
		{"SELECT * FROM t FOR UPDATE OF t SKIP LOCKED", RiskDangerous, "SELECT"},
		{"SELECT * FROM t WHERE id IN (SELECT id FROM s FOR UPDATE)", RiskDangerous, "SELECT"},
		{"WITH c AS (SELECT * FROM s FOR UPDATE) SELECT * FROM c", RiskDangerous, "SELECT"},
		{"SELECT GET_LOCK('a', 10)", RiskDangerous, "SELECT"},
		{"SELECT RELEASE_LOCK('a')", RiskDangerous, "SELECT"},
		{"SELECT RELEASE_ALL_LOCKS()", RiskDangerous, "SELECT"},
		// EXPLAIN ANALYZE really runs the inner statement, so it takes that statement's risk.
		{"EXPLAIN ANALYZE SELECT 1", RiskReadOnly, "EXPLAIN_ANALYZE"},
		{"EXPLAIN ANALYZE FORMAT=TREE SELECT 1", RiskReadOnly, "EXPLAIN_ANALYZE"},
		{"EXPLAIN ANALYZE DELETE FROM t", RiskDangerous, "EXPLAIN_ANALYZE"},
		// Ordinary writes.
		{"INSERT INTO t VALUES (1), (2)", RiskWrite, "INSERT"},
		{"INSERT INTO t (a) VALUES (1)", RiskWrite, "INSERT"},
		{"INSERT INTO t SET a = 1", RiskWrite, "INSERT"},
		{"INSERT IGNORE INTO t VALUES (1)", RiskWrite, "INSERT"},
		{"UPDATE t SET a = 1 WHERE id = 1", RiskWrite, "UPDATE"},
		{"DELETE FROM t WHERE id = 1", RiskWrite, "DELETE"},
		// High-risk writes.
		{"REPLACE INTO t VALUES (1)", RiskDangerous, "REPLACE"},
		{"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 2", RiskDangerous, "INSERT"},
		{"INSERT INTO t SELECT * FROM s", RiskDangerous, "INSERT"},
		{"INSERT INTO t (a) SELECT a FROM s WHERE a < 5", RiskDangerous, "INSERT"},
		{"UPDATE t SET a = 1", RiskDangerous, "UPDATE"},
		{"UPDATE t SET a = 1 ORDER BY id LIMIT 10", RiskDangerous, "UPDATE"},
		{"UPDATE t1 JOIN t2 ON t1.id = t2.id SET t1.a = 1 WHERE t1.id = 1", RiskDangerous, "UPDATE"},
		{"UPDATE t1, t2 SET t1.a = 1 WHERE t1.id = 1", RiskDangerous, "UPDATE"},
		{"UPDATE t1 t, (SELECT id FROM s) x SET t.a = 1 WHERE t.id = x.id", RiskDangerous, "UPDATE"},
		{"DELETE FROM t", RiskDangerous, "DELETE"},
		{"DELETE FROM t LIMIT 10", RiskDangerous, "DELETE"},
		{"DELETE t1 FROM t1 JOIN t2 ON t1.id = t2.id WHERE t2.x = 1", RiskDangerous, "DELETE"},
		{"DELETE FROM t1 USING t1 JOIN t2 ON t1.id = t2.id WHERE t2.x = 1", RiskDangerous, "DELETE"},
		// Structure changes.
		{"CREATE TABLE t (id int)", RiskDangerous, "CREATE"},
		{"CREATE TABLE n LIKE otherdb.src", RiskDangerous, "CREATE"},
		{"CREATE INDEX i ON t (a)", RiskDangerous, "CREATE"},
		{"CREATE VIEW v AS SELECT 1", RiskDangerous, "CREATE"},
		{"ALTER TABLE t ADD COLUMN note varchar(20)", RiskDangerous, "ALTER"},
		{"DROP TABLE t", RiskDangerous, "DROP"},
		{"DROP VIEW v", RiskDangerous, "DROP"},
		{"DROP INDEX i ON t", RiskDangerous, "DROP"},
		{"TRUNCATE TABLE t", RiskDangerous, "TRUNCATE"},
		{"RENAME TABLE a TO b", RiskDangerous, "RENAME"},
		// Server file access and user-variable assignment: no risk level, never allowed.
		{"SELECT LOAD_FILE('/etc/passwd')", "", "SELECT"},
		{"SELECT * FROM t INTO OUTFILE '/tmp/x'", "", "SELECT"},
		{"SELECT 1 INTO/*x*/OUTFILE '/tmp/x'", "", "SELECT"},
		{"SELECT 1 --1 INTO OUTFILE '/tmp/x'", "", "SELECT"},
		{"SELECT 1 INTO\nOUTFILE '/tmp/x'", "", "SELECT"},
		{"EXPLAIN SELECT LOAD_FILE('/etc/passwd')", "", "EXPLAIN"},
		{"INSERT INTO t VALUES (LOAD_FILE('/etc/passwd'))", "", "INSERT"},
		{"SELECT @x := MAX(id) FROM t", "", "SELECT"},
		{"UPDATE t SET a = (@x := 1) WHERE id = 1", "", "UPDATE"},
		// Statement types that no capability allows.
		{"USE mysql", "", "OTHER"},
		{"BEGIN", "", "OTHER"},
		{"START TRANSACTION", "", "OTHER"},
		{"COMMIT", "", "OTHER"},
		{"ROLLBACK", "", "OTHER"},
		{"SET @x = 1", "", "OTHER"},
		{"SET NAMES utf8mb4", "", "OTHER"},
		{"SET autocommit = 0", "", "OTHER"},
		{"CALL p()", "", "OTHER"},
		{"PREPARE s FROM 'SELECT 1'", "", "OTHER"},
		{"EXECUTE s", "", "OTHER"},
		{"DEALLOCATE PREPARE s", "", "OTHER"},
		{"CREATE DATABASE d", "", "OTHER"},
		{"DROP DATABASE d", "", "OTHER"},
		{"CREATE USER 'a'@'%'", "", "OTHER"},
		{"GRANT SELECT ON *.* TO 'a'@'%'", "", "OTHER"},
		{"DROP USER 'a'@'%'", "", "OTHER"},
		{"DROP PROCEDURE p", "", "OTHER"},
		{"LOAD DATA INFILE '/etc/passwd' INTO TABLE t", "", "OTHER"},
		{"ANALYZE TABLE t", "", "OTHER"},
		{"OPTIMIZE TABLE t", "", "OTHER"},
		{"FLUSH TABLES", "", "OTHER"},
		{"KILL 1", "", "OTHER"},
		{"LOCK TABLES t WRITE", "", "OTHER"},
		{"DO SLEEP(1)", "", "OTHER"},
	}
	for _, tc := range cases {
		d := Inspect(tc.sql)
		if d.Reject != nil {
			t.Errorf("Inspect(%q) rejected with %+v, want a classified statement", tc.sql, d.Reject)
			continue
		}
		if d.Risk != tc.risk || d.Operation != tc.op {
			t.Errorf("Inspect(%q) = (%s, %q), want (%s, %q)", tc.sql, d.Operation, d.Risk, tc.op, tc.risk)
		}
	}
}

// The parser does not know these forms, so they are refused as unparseable
// instead of being classified. Either way they never run.
func TestUnparsedFormsAreRejected(t *testing.T) {
	for _, sql := range []string{
		"SELECT 1 INTO @x",
		"DROP FUNCTION f",
		"DROP TRIGGER trg",
		"SELECT * FROM t INTO DUMPFILE '/tmp/x'",
	} {
		if d := Inspect(sql); d.Reject == nil || d.Risk != "" {
			t.Errorf("Inspect(%q) = %+v, want a rejection without a risk level", sql, d)
		}
	}
}
