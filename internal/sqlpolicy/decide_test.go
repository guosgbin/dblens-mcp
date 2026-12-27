package sqlpolicy

import "testing"

const (
	unsupported = "unsupported" // read_only_violation with the "no capability allows this" message
	fileAccess  = "file"        // invalid_input with the server-file message
)

// assertDecision compares a decision with a cell of the matrix. An empty cell
// means the tool may run the statement.
func assertDecision(t *testing.T, sql, tool string, d Decision, want string) {
	t.Helper()
	got := ""
	if d.Reject != nil {
		got = d.Reject.Category
		if (want == unsupported && d.Reject.Message != msgUnsupported) ||
			(want == fileAccess && d.Reject.Message != msgFile) {
			t.Errorf("%s via %s: message %q does not match outcome %q", sql, tool, d.Reject.Message, want)
		}
	}
	// The two markers name a category together with its message.
	wantCategory := map[string]string{unsupported: ReadOnlyViolation, fileAccess: InvalidInput}[want]
	if wantCategory == "" {
		wantCategory = want
	}
	if got != wantCategory {
		state := "allowed"
		if d.Reject != nil {
			state = "rejected with " + got + " (" + d.Reject.Message + ")"
		}
		t.Errorf("%s via %s: %s, want %q", sql, tool, state, want)
	}
}

// The permission matrix of the spec's FR-10, one row per statement kind. Each
// row goes through query, explain and execute under both write settings.
func TestToolMatrix(t *testing.T) {
	const (
		rov = ReadOnlyViolation
		dwr = DangerousWriteRejected
	)
	write := Policy{}
	full := Policy{DangerousWrite: true}
	rows := []struct {
		sql                         string
		query, explain, write, full string
	}{
		// Read-only statements.
		{"SELECT 1", "", "", rov, rov},
		{"SHOW TABLES", "", "", rov, rov},
		{"DESC t", "", "", rov, rov},
		{"EXPLAIN SELECT 1", "", rov, rov, rov},
		{"EXPLAIN ANALYZE SELECT 1", rov, rov, rov, rov},
		{"TABLE t", "", "", rov, rov},
		// High-risk locking statements.
		{"SELECT * FROM t FOR UPDATE", rov, rov, dwr, ""},
		{"SELECT GET_LOCK('a', 1)", rov, rov, dwr, ""},
		// Ordinary writes.
		{"INSERT INTO t VALUES (1)", rov, rov, "", ""},
		{"INSERT INTO t SET a = 1", rov, rov, "", ""},
		{"UPDATE t SET a = 1 WHERE id = 1", rov, rov, "", ""},
		{"DELETE FROM t WHERE id = 1", rov, rov, "", ""},
		// High-risk writes.
		{"UPDATE t SET a = 1", rov, rov, dwr, ""},
		{"UPDATE t SET a = 1 WHERE 1 = 1", rov, rov, dwr, ""},
		{"UPDATE t1 JOIN t2 ON t1.id = t2.id SET t1.a = 1 WHERE t1.id = 1", rov, rov, dwr, ""},
		{"DELETE FROM t", rov, rov, dwr, ""},
		{"REPLACE INTO t VALUES (1)", rov, rov, dwr, ""},
		{"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 2", rov, rov, dwr, ""},
		{"INSERT INTO t SELECT * FROM s", rov, rov, dwr, ""},
		{"CREATE TABLE t (id int)", rov, rov, dwr, ""},
		{"ALTER TABLE t ADD COLUMN a int", rov, rov, dwr, ""},
		{"DROP TABLE t", rov, rov, dwr, ""},
		{"DROP VIEW v", rov, rov, dwr, ""},
		{"CREATE INDEX i ON t (a)", rov, rov, dwr, ""},
		{"TRUNCATE TABLE t", rov, rov, dwr, ""},
		{"RENAME TABLE a TO b", rov, rov, dwr, ""},
		// Statement types no capability allows.
		{"USE mysql", rov, rov, unsupported, unsupported},
		{"BEGIN", rov, rov, unsupported, unsupported},
		{"COMMIT", rov, rov, unsupported, unsupported},
		{"SET @x = 1", rov, rov, unsupported, unsupported},
		{"CALL p()", rov, rov, unsupported, unsupported},
		{"CREATE DATABASE d", rov, rov, unsupported, unsupported},
		{"GRANT ALL ON *.* TO 'a'@'%'", rov, rov, unsupported, unsupported},
		{"SELECT @x := MAX(id) FROM t", rov, rov, unsupported, unsupported},
		// Server file access.
		{"SELECT LOAD_FILE('/etc/passwd')", rov, rov, fileAccess, fileAccess},
		{"SELECT * FROM t INTO OUTFILE '/tmp/x'", rov, rov, fileAccess, fileAccess},
		{"INSERT INTO t VALUES (LOAD_FILE('/etc/passwd'))", rov, rov, fileAccess, fileAccess},
		// Input refused before it is classified.
		{"SELECT 1; DROP TABLE t", MultiStatementRejected, MultiStatementRejected, MultiStatementRejected, MultiStatementRejected},
		{"SELCT 1", UnparseableSQL, UnparseableSQL, UnparseableSQL, UnparseableSQL},
		{"SELECT 1 /*! x */", "", "", rov, rov},
		{"SELECT 1 /*!50000 , 2 */", "", "", rov, rov},
	}
	for _, row := range rows {
		assertDecision(t, row.sql, Query, write.Decide(Query, row.sql), row.query)
		assertDecision(t, row.sql, Explain, write.Decide(Explain, row.sql), row.explain)
		assertDecision(t, row.sql, Execute+" (write)", write.Decide(Execute, row.sql), row.write)
		assertDecision(t, row.sql, Execute+" (write+dangerous)", full.Decide(Execute, row.sql), row.full)
	}
}

// The explain tool adds its own EXPLAIN ANALYZE, so it refuses input that is
// already an EXPLAIN.
func TestExplainRefusesExplainInput(t *testing.T) {
	for _, sql := range []string{"EXPLAIN SELECT 1", "EXPLAIN ANALYZE SELECT 1"} {
		d := Policy{}.Decide(Explain, sql)
		if d.Reject == nil || d.Reject.Message != msgNoExplain {
			t.Errorf("explain with %q: got %+v, want the no-own-EXPLAIN rejection", sql, d.Reject)
		}
	}
}

// No switch and no tool lets these run.
func TestNeverAllowed(t *testing.T) {
	policies := []Policy{
		{},
		{DangerousWrite: true},
		{DangerousWrite: true, CrossDatabase: true},
	}
	statements := []string{
		"USE mysql",
		"START TRANSACTION",
		"SET autocommit = 0",
		"SET @x = (SELECT 1)",
		"SELECT @x := 1",
		"CALL p()",
		"PREPARE s FROM 'SELECT 1'",
		"CREATE USER 'a'@'%'",
		"DROP DATABASE d",
		"SELECT LOAD_FILE('/etc/passwd')",
		"SELECT * FROM t INTO OUTFILE '/tmp/x'",
		// The default parse keeps the string open across the quote; the
		// NO_BACKSLASH_ESCAPES parse turns the rest of the text into live SQL.
		`SELECT 'a\' , LOAD_FILE('/etc/passwd') AS leak`,
		`SELECT 'a\' INTO OUTFILE '/tmp/pwn'`,
		`SELECT "a\" , LOAD_FILE('/etc/passwd')`,
		`SELECT 'a\'; DROP TABLE t`,
	}
	for _, p := range policies {
		for _, sql := range statements {
			for _, tool := range []string{Query, Explain, Execute} {
				if d := p.Decide(tool, sql); d.Reject == nil {
					t.Errorf("%q via %s with %+v was allowed", sql, tool, p)
				}
			}
		}
	}
}

// With cross_database off, only the configured database may be named.
// information_schema is exempt and is matched without regard to case.
func TestCrossDatabase(t *testing.T) {
	closed := Policy{Database: "Shop", DangerousWrite: true}
	open := Policy{Database: "Shop", DangerousWrite: true, CrossDatabase: true}
	cases := []struct {
		sql   string
		cross bool // names a database other than the configured one
	}{
		{"SELECT * FROM Shop.orders", false},
		{"SELECT * FROM orders", false},
		{"SELECT orders.id FROM orders", false},
		{"WITH shop AS (SELECT 1) SELECT * FROM shop", false},
		{"SHOW DATABASES", false},
		{"SELECT * FROM information_schema.TABLES", false},
		{"SELECT * FROM INFORMATION_SCHEMA.TABLES", false},
		// The configured name is compared with regard to case.
		{"SELECT * FROM shop.orders", true},
		{"SELECT * FROM otherdb.orders", true},
		{"SELECT * FROM otherdb.orders WHERE x IN (SELECT y FROM Shop.a)", true},
		{"INSERT INTO Shop.a SELECT * FROM hr.employees", true},
		{"CREATE TABLE Shop.n LIKE hr.src", true},
		{"SHOW TABLES FROM otherdb", true},
		{"SHOW COLUMNS FROM t IN otherdb", true},
		{"DESC otherdb.t", true},
		{"SELECT hr.f(1)", true},
		{"DELETE FROM otherdb.orders", true},
		// Only information_schema is exempt; other system databases are not.
		{"SELECT * FROM mysql.user", true},
		{"SELECT * FROM performance_schema.threads", true},
		{"SELECT * FROM sys.version", true},
	}
	for _, tc := range cases {
		for _, tool := range []string{Query, Execute} {
			d := closed.Decide(tool, tc.sql)
			if tc.cross {
				if rejectCategory(d) != CrossDatabaseRejected {
					t.Errorf("%q via %s: got %+v, want a cross-database rejection", tc.sql, tool, d.Reject)
				}
			} else if rejectCategory(d) == CrossDatabaseRejected {
				t.Errorf("%q via %s was rejected as cross-database", tc.sql, tool)
			}
			if d := open.Decide(tool, tc.sql); rejectCategory(d) == CrossDatabaseRejected {
				t.Errorf("%q via %s was rejected as cross-database with cross_database on", tc.sql, tool)
			}
		}
	}
}

func TestRejectionMessages(t *testing.T) {
	p := Policy{Database: "appdb"}
	cases := []struct {
		d    Decision
		want string
	}{
		{p.Decide(Query, "SELECT * FROM hr.t"), "statement accesses a database other than the configured one; enable cross_database to allow it"},
		{Policy{}.Decide(Execute, "DROP TABLE t"), "statement is high-risk and requires capabilities.dangerous_write = true"},
		{Policy{}.Decide(Execute, "SELECT 1"), "execute accepts write statements only"},
		{Policy{}.Decide(Query, "DELETE FROM t"), "only read-only statements are accepted"},
	}
	for _, tc := range cases {
		if tc.d.Reject == nil || tc.d.Reject.Message != tc.want {
			t.Errorf("message = %+v, want %q", tc.d.Reject, tc.want)
		}
	}
}

// A statement keeps its risk level when it is refused for a reason other than
// its type: the audit log records both.
func TestRiskIsKeptWhenRefused(t *testing.T) {
	d := Policy{}.Decide(Execute, "DROP TABLE t")
	if d.Risk != RiskDangerous || d.Operation != "DROP" || rejectCategory(d) != DangerousWriteRejected {
		t.Errorf("got %+v, want DROP with risk dangerous and a dangerous-write rejection", d)
	}
	locking := Policy{}.Decide(Query, "SELECT * FROM t FOR UPDATE")
	if locking.Risk != RiskDangerous {
		t.Errorf("locking read: risk = %q, want dangerous", locking.Risk)
	}
}

// Every input the keyword-based policy refused is still refused, and the
// refusal comes from the policy, so it happens before any database access.
// The switches are as permissive as they can be.
func TestFormerlyRefusedInputIsStillRefused(t *testing.T) {
	open := Policy{DangerousWrite: true, CrossDatabase: true}
	tools := []string{Query, Explain, Execute}
	readTools := []string{Query, Explain}
	cases := []struct {
		tools []string
		sql   []string
	}{
		{tools, []string{
			"SELECT 1 /*!50000 LOAD_FILE('/etc/passwd') */",
			"SELECT 1 /*! INTO OUTFILE '/tmp/x' */",
			"SELECT 1 /*!50000 ; DROP TABLE t */",
			"SELECT 1 INTO/*x*/OUTFILE '/tmp/x'",
			"SELECT 1 INTO/*!50000*/OUTFILE '/tmp/x'",
			"SELECT * FROM t INTO OUTFILE '/tmp/x'",
			"SELECT LOAD_FILE('/etc/passwd')",
			"SELECT 1; DROP TABLE t",
			"SELECT 1 --x; DROP TABLE t",
		}},
		{readTools, []string{
			"UPDATE t SET a=1",
			"DROP TABLE t",
			"EXPLAIN ANALYZE SELECT 1",
			"/* hint */ EXPLAIN ANALYZE SELECT 1",
			"SELECT 1 --1 INTO OUTFILE '/tmp/x'",
			"SELECT 1 INTO\nOUTFILE '/tmp/x'",
		}},
	}
	for _, tc := range cases {
		for _, sql := range tc.sql {
			for _, tool := range tc.tools {
				if d := open.Decide(tool, sql); d.Reject == nil {
					t.Errorf("%q via %s was allowed", sql, tool)
				}
			}
		}
	}
}
