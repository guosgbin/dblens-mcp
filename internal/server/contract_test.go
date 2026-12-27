package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TestAuditContract drives one full stdio session through the SDK transport and
// pins the audit scope: every call that reaches the tool handler yields exactly
// one v2 record; calls rejected before the handler (unknown tool, disabled tool,
// bad request id) yield none.
type expected struct {
	tool, operation, code string
	rows                  int64
	truncated             *bool
	risk                  string // sql_risk, when the record carries one
}

func TestAuditContract(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := legacyConfig(t)
	cfg.Capabilities.Write = true
	cfg.Capabilities.ExplainAnalyze = true
	st := &store.Store{DB: db, MaxRows: 1000, Timeout: time.Second}

	rec, dir := testAuditDir(t)
	s := NewServer(cfg, st, "contract", rec)

	var want []expected

	// Park the SELECT 4 call in a middleware until its cancel notification has
	// been processed, so the cancelled-path assertions are deterministic.
	s.Use(func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if sql, _ := req.GetArguments()["sql"].(string); sql == "SELECT 4" {
				<-ctx.Done()
			}
			return next(ctx, req)
		}
	})

	w := openAuditWire(t, s, rec)

	w.send(t, initializeFrame(1, "contract"))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal(string(reply.Error))
	}

	nextID := 2
	call := func(name, args string, row expected) fixtureReply {
		t.Helper()
		want = append(want, row)
		w.send(t, rpcCall(nextID, name, args))
		reply := w.read(t)
		nextID++
		if reply.Result != nil {
			var result struct{ IsError bool }
			if err := json.Unmarshal(reply.Result, &result); err != nil || result.IsError != (row.code != "") {
				t.Fatalf("%s: %s %v", name, reply.Result, err)
			}
		} else if row.code == "" {
			t.Fatalf("%s: %s", name, reply.Error)
		}
		return reply
	}
	read := func(sql string, rows *sqlmock.Rows, args ...driver.Value) {
		mock.ExpectBegin()
		q := mock.ExpectQuery(sql)
		if len(args) != 0 {
			q.WithArgs(args...)
		}
		q.WillReturnRows(rows)
		mock.ExpectCommit()
	}

	// Success paths.
	for _, n := range []int{1000, 1001} {
		rows := sqlmock.NewRows([]string{"n"})
		for i := range n {
			rows.AddRow(i)
		}
		read("SELECT 1", rows)
		truncated := n > 1000
		reply := call("query", `{"sql":"SELECT 1"}`, expected{"query", "SELECT", "", 1000, &truncated, "read_only"})
		var result struct {
			Content []struct{ Text string }
			Payload struct {
				Rows      []map[string]int
				RowCount  int  `json:"row_count"`
				Truncated bool `json:"truncated"`
			}
		}
		if json.Unmarshal(reply.Result, &result) != nil || len(result.Content) != 1 ||
			json.Unmarshal([]byte(result.Content[0].Text), &result.Payload) != nil ||
			len(result.Payload.Rows) != 1000 || result.Payload.RowCount != 1000 ||
			result.Payload.Truncated != truncated {
			t.Fatalf("unexpected query result for %d rows", n)
		}
	}
	const affected int64 = 1<<54 + 1
	mock.ExpectExec("UPDATE t SET n=1 WHERE id=1").WillReturnResult(sqlmock.NewResult(0, affected))
	call("execute", `{"sql":"UPDATE t SET n=1 WHERE id=1"}`, expected{"execute", "UPDATE", "", affected, nil, "write"})
	checkText := func(r fixtureReply, want string) {
		t.Helper()
		if got := toolText(t, r, false); got != want {
			t.Errorf("got %s; want %s", got, want)
		}
	}
	read("EXPLAIN ANALYZE SELECT 1", sqlmock.NewRows([]string{"plan"}).AddRow("fixture"))
	checkText(call("explain", `{"sql":"SELECT 1"}`, expected{"explain", "EXPLAIN_ANALYZE", "", 1, nil, "read_only"}), `{"plan":[{"plan":"fixture"}]}`)
	read("SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin > ? ORDER BY TABLE_NAME LIMIT ?", sqlmock.NewRows([]string{"TABLE_NAME", "TABLE_TYPE", "TABLE_COMMENT"}).AddRow("a", "BASE TABLE", "A表").AddRow("b", "VIEW", ""), "", 2)
	checkText(call("list_tables", `{"limit":1}`, expected{"list_tables", "", "", 1, nil, ""}), `{"tables":[{"name":"a","type":"BASE TABLE","comment":"A表"}],"next_cursor":"a","has_more":true,"comment_budget_exhausted":false}`)
	read("SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ? ORDER BY ORDINAL_POSITION", sqlmock.NewRows([]string{"COLUMN_NAME", "COLUMN_TYPE", "IS_NULLABLE", "COLUMN_DEFAULT", "COLUMN_KEY", "EXTRA", "COLUMN_COMMENT"}).AddRow("n", "int", "NO", nil, "PRI", "", ""), "t")
	read("SELECT INDEX_NAME, NON_UNIQUE, SEQ_IN_INDEX, COLUMN_NAME FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX", sqlmock.NewRows([]string{"INDEX_NAME", "COLUMN_NAME", "NON_UNIQUE"}).AddRow("i", "n", 0), "t")
	read("SELECT CONSTRAINT_NAME, COLUMN_NAME, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ? AND REFERENCED_TABLE_NAME IS NOT NULL ORDER BY CONSTRAINT_NAME, ORDINAL_POSITION", sqlmock.NewRows([]string{"CONSTRAINT_NAME", "COLUMN_NAME", "REFERENCED_TABLE_NAME", "REFERENCED_COLUMN_NAME"}), "t")
	read("SELECT TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ?", sqlmock.NewRows([]string{"TABLE_COMMENT"}), "t")
	checkText(call("describe_table", `{"table":"t"}`, expected{"describe_table", "", "", 1, nil, ""}), `{"columns":[{"name":"n","type":"int","nullable":false,"default":null,"key":"PRI","extra":"","comment":""}],"indexes":[{"name":"i","unique":true,"columns":["n"]}],"table_comment":"","foreign_keys":[],"comment_budget_exhausted":false}`)
	// A missing table stays not_found in the audit instead of being recorded as internal_error.
	read("SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ? ORDER BY ORDINAL_POSITION", sqlmock.NewRows([]string{"COLUMN_NAME", "COLUMN_TYPE", "IS_NULLABLE", "COLUMN_DEFAULT", "COLUMN_KEY", "EXTRA", "COLUMN_COMMENT"}), "nope")
	call("describe_table", `{"table":"nope"}`, expected{"describe_table", "", "not_found", 0, nil, ""})
	read("SELECT TABLE_NAME, NULL AS COLUMN_NAME, 'table_name' AS hit_class, TABLE_NAME AS matched_text FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) LIKE CONCAT('%', ?, '%') UNION ALL SELECT TABLE_NAME, NULL, 'table_comment', LEFT(TABLE_COMMENT, 500) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_COMMENT) USING utf8mb4) LIKE CONCAT('%', ?, '%') UNION ALL SELECT t.TABLE_NAME, c.COLUMN_NAME, 'column_name', c.COLUMN_NAME FROM information_schema.TABLES t JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME WHERE t.TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(c.COLUMN_NAME) USING utf8mb4) LIKE CONCAT('%', ?, '%') UNION ALL SELECT t.TABLE_NAME, c.COLUMN_NAME, 'column_comment', LEFT(c.COLUMN_COMMENT, 500) FROM information_schema.TABLES t JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME WHERE t.TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(c.COLUMN_COMMENT) USING utf8mb4) LIKE CONCAT('%', ?, '%') ORDER BY TABLE_NAME, COLUMN_NAME, hit_class LIMIT ?",
		sqlmock.NewRows([]string{"TABLE_NAME", "COLUMN_NAME", "hit_class", "matched_text"}).
			AddRow("t", nil, "table_name", "t").
			AddRow("t", "n", "column_name", "n"), "n", "n", "n", "n", 31)
	checkText(call("search_schema", `{"keyword":"n"}`, expected{"search_schema", "", "", 2, nil, ""}), `{"matches":[{"table":"t","hit":"table_name","text":"t"},{"table":"t","column":"n","hit":"column_name","text":"n"}],"truncated":false,"comment_budget_exhausted":false}`)
	read("SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT, ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) IN (?)", sqlmock.NewRows([]string{"TABLE_NAME", "TABLE_TYPE", "TABLE_COMMENT", "ENGINE"}).AddRow("t", "BASE TABLE", "", "InnoDB"), "t")
	read("SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) IN (?) ORDER BY TABLE_NAME, ORDINAL_POSITION", sqlmock.NewRows([]string{"TABLE_NAME", "COLUMN_NAME", "COLUMN_TYPE", "IS_NULLABLE", "COLUMN_DEFAULT", "COLUMN_KEY", "EXTRA", "COLUMN_COMMENT"}).AddRow("t", "n", "int", "NO", nil, "PRI", "", ""), "t")
	checkText(call("get_schema_context", `{"tables":["t"]}`, expected{"get_schema_context", "", "", 1, nil, ""}), `{"tables":[{"name":"t","type":"BASE TABLE","comment":"","engine":"InnoDB","columns":[{"name":"n","type":"int","nullable":false,"default":null,"key":"PRI","extra":"","comment":""}]}],"missing":[],"truncated":false,"comment_budget_exhausted":false}`)

	// Policy rejections keep their operation labels.
	// The query tool refuses every write; each record keeps the risk level it was refused for.
	for _, tc := range []struct{ sql, operation, risk string }{
		{"INSERT INTO t VALUES (1)", "INSERT", "write"}, {"UPDATE t SET n=1", "UPDATE", "dangerous"}, {"DELETE FROM t", "DELETE", "dangerous"},
		{"REPLACE INTO t VALUES (1)", "REPLACE", "dangerous"}, {"CREATE TABLE t (n int)", "CREATE", "dangerous"},
		{"ALTER TABLE t ADD n int", "ALTER", "dangerous"}, {"DROP TABLE t", "DROP", "dangerous"},
		{"TRUNCATE TABLE t", "TRUNCATE", "dangerous"}, {"RENAME TABLE t TO b", "RENAME", "dangerous"},
		{"EXPLAIN ANALYZE SELECT 1", "EXPLAIN_ANALYZE", "read_only"},
	} {
		call("query", `{"sql":`+strconv.Quote(tc.sql)+`}`, expected{"query", tc.operation, "read_only_violation", 0, nil, tc.risk})
	}
	for _, tc := range []struct{ sql, operation string }{
		{"SHOW TABLES", "SHOW"}, {"DESC t", "DESCRIBE"}, {"EXPLAIN SELECT 1", "EXPLAIN"},
		{"WITH a AS (SELECT 1) SELECT * FROM a", "SELECT"},
	} {
		call("execute", `{"sql":`+strconv.Quote(tc.sql)+`}`, expected{"execute", tc.operation, "read_only_violation", 0, nil, "read_only"})
	}
	call("query", `{"sql":"SELECT 1; DELETE FROM t"}`, expected{"query", "OTHER", "multi_statement_rejected", 0, nil, ""})

	// The policy reads the whole statement, so these are refused before the
	// database is involved: no query is expected from the mock for either.
	checkRejected := func(r fixtureReply, want string) {
		t.Helper()
		if got := toolText(t, r, true); got != want {
			t.Errorf("got %s; want %s", got, want)
		}
	}
	checkRejected(call("query", `{"sql":"SELECT * FROM t WHERE n = 1 FOR UPDATE"}`,
		expected{"query", "SELECT", "read_only_violation", 0, nil, "dangerous"}),
		"[read_only_violation] only read-only statements are accepted")
	// A statement with no risk level leaves sql_risk out of its record.
	checkRejected(call("query", `{"sql":"SELCT 1"}`, expected{"query", "OTHER", "unparseable_sql", 0, nil, ""}),
		"[unparseable_sql] statement is not valid MySQL syntax or is not supported")
	// TABLE and WITH are ordinary read-only queries.
	notTruncated := false
	read("TABLE t", sqlmock.NewRows([]string{"n"}).AddRow(1))
	call("query", `{"sql":"TABLE t"}`, expected{"query", "SELECT", "", 1, &notTruncated, "read_only"})
	read("WITH a AS (SELECT 1) SELECT * FROM a", sqlmock.NewRows([]string{"1"}).AddRow(1))
	call("query", `{"sql":"WITH a AS (SELECT 1) SELECT * FROM a"}`, expected{"query", "SELECT", "", 1, &notTruncated, "read_only"})
	call("query", `{"sql":42}`, expected{"query", "", "invalid_input", 0, nil, ""})

	// Calls the SDK rejects before the handler: audited behavior is "none".
	w.send(t, rpcCall(nextID, "missing", `{}`))
	nextID++
	if reply := w.read(t); reply.Error == nil {
		t.Fatalf("unknown tool accepted: %s", reply.Result)
	}
	badID := `{"jsonrpc":"2.0","id":{"bad":1},"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 1"}}}`
	w.send(t, badID)
	if reply := w.read(t); reply.Error == nil {
		t.Fatal("bad request id accepted")
	}

	// Database failure categories.
	for _, tc := range []struct {
		cause error
		code  string
	}{
		{context.DeadlineExceeded, "query_timeout"},
		{context.Canceled, "cancelled"},
		{driver.ErrBadConn, "database_error"},
		{errors.New("fixture failure"), "database_error"},
	} {
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT 2").WillReturnError(tc.cause)
		mock.ExpectRollback()
		call("query", `{"sql":"SELECT 2"}`, expected{"query", "SELECT", tc.code, 0, nil, "read_only"})
	}

	// Result encoding failure.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT 3").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(math.NaN()))
	mock.ExpectRollback()
	call("query", `{"sql":"SELECT 3"}`, expected{"query", "SELECT", "internal_error", 0, nil, "read_only"})

	// TestStdioCancellation covers both numeric and string IDs with a barrier.
	want = append(want, expected{"query", "SELECT", "cancelled", 0, nil, "read_only"})
	// The context is cancelled in middleware, so BeginTx fails before any
	// driver activity; there are no mock expectations for this call.
	w.send(t, `{"jsonrpc":"2.0","id":"c1","method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 4"}}}`)
	w.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"c1"}}`)
	if reply := w.read(t); reply.Result == nil {
		t.Fatalf("cancelled call reply: %s", reply.Error)
	}

	// A cancel notification for an unknown request id must not perturb anything.
	w.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":4242}}`)

	w.close(t)
	rec.Close() // drain the async queue before reading the audit file
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	assertAuditFile(t, dir, want)

	// Disabled tool: error response, still no audit record.
	rec2, dir2 := testAuditDir(t)
	s2 := NewServer(legacyConfig(t), st, "contract2", rec2)
	w2 := openAuditWire(t, s2, rec2)
	w2.send(t, initializeFrame(1, "contract2"))
	if reply := w2.read(t); reply.Result == nil {
		t.Fatal(string(reply.Error))
	}
	w2.send(t, rpcCall(2, "execute", `{"sql":"UPDATE t SET n=1"}`))
	if reply := w2.read(t); reply.Error == nil {
		t.Fatal("disabled tool accepted")
	}
	w2.close(t)
	rec2.Close()
	assertAuditFile(t, dir2, nil)
}

// TestPolicySwitches covers the two switches that widen the policy:
// dangerous_write lets high-risk statements run, cross_database lets statements
// name other databases. A rejected statement must not reach the database, so
// no database expectation is set for it.
func TestPolicySwitches(t *testing.T) {
	type step struct {
		tool, sql string
		reply     string // the rejection text; empty when the statement must run
		operation string
		code      string // the rejection category shown in the audit record
		risk      string
	}
	const (
		highRisk = "[dangerous_write_rejected] statement is high-risk and requires capabilities.dangerous_write = true"
		never    = "[read_only_violation] this statement type is not supported by any capability"
		cross    = "[cross_database_rejected] statement accesses a database other than the configured one; enable cross_database to allow it"
	)
	cases := []struct {
		name     string
		caps     config.Capabilities
		database string
		steps    []step
	}{
		{
			name: "write only",
			caps: config.Capabilities{Write: true},
			steps: []step{
				{"execute", "DROP TABLE t", highRisk, "DROP", "dangerous_write_rejected", "dangerous"},
				{"execute", "DELETE FROM t", highRisk, "DELETE", "dangerous_write_rejected", "dangerous"},
				{"execute", "SET @x = 1", never, "OTHER", "read_only_violation", ""},
				{"execute", "CALL p()", never, "OTHER", "read_only_violation", ""},
			},
		},
		{
			name: "write and dangerous_write",
			caps: config.Capabilities{Write: true, DangerousWrite: true},
			steps: []step{
				{"execute", "DROP TABLE t", "", "DROP", "", "dangerous"},
				{"execute", "DELETE FROM t", "", "DELETE", "", "dangerous"},
				{"execute", "SET @x = 1", never, "OTHER", "read_only_violation", ""},
				{"execute", "CALL p()", never, "OTHER", "read_only_violation", ""},
			},
		},
		{
			name:     "cross_database off",
			database: "Shop",
			steps: []step{
				{"query", "SELECT * FROM otherdb.t", cross, "SELECT", "cross_database_rejected", "read_only"},
				// The configured name is compared with regard to case.
				{"query", "SELECT * FROM shop.orders", cross, "SELECT", "cross_database_rejected", "read_only"},
				{"query", "SELECT * FROM Shop.orders", "", "SELECT", "", "read_only"},
				{"query", "SHOW DATABASES", "", "SHOW", "", "read_only"},
				{"query", "SELECT * FROM INFORMATION_SCHEMA.TABLES", "", "SELECT", "", "read_only"},
			},
		},
		{
			name:     "cross_database on",
			caps:     config.Capabilities{CrossDatabase: true},
			database: "Shop",
			steps:    []step{{"query", "SELECT * FROM otherdb.t", "", "SELECT", "", "read_only"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := legacyConfig(t)
			cfg.Capabilities = tc.caps
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rec, dir := testAuditDir(t)
			st := &store.Store{DB: db, Database: tc.database, MaxRows: cfg.Limits.MaxRows, Timeout: time.Second}
			w := openAuditWire(t, NewServer(cfg, st, "switches", rec), rec)
			w.send(t, initializeFrame(1, "switches"))
			if reply := w.read(t); reply.Result == nil {
				t.Fatal(string(reply.Error))
			}
			for i, s := range tc.steps {
				if s.reply == "" {
					if s.tool == "execute" {
						mock.ExpectExec(s.sql).WillReturnResult(sqlmock.NewResult(0, 1))
					} else {
						mock.ExpectBegin()
						mock.ExpectQuery(s.sql).WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
						mock.ExpectCommit()
					}
				}
				w.send(t, rpcCall(i+2, s.tool, `{"sql":`+strconv.Quote(s.sql)+`}`))
				reply := w.read(t)
				if reply.Result == nil {
					t.Fatalf("%s: %s", s.sql, reply.Error)
				}
				if got := toolText(t, reply, s.reply != ""); s.reply != "" && got != s.reply {
					t.Errorf("%s: got %s; want %s", s.sql, got, s.reply)
				}
			}
			w.close(t)
			rec.Close() // drain the async queue before reading the audit file
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
			rows := auditLines(t, dir)
			if len(rows) != len(tc.steps) {
				t.Fatalf("audit records = %d, want %d", len(rows), len(tc.steps))
			}
			for i, row := range rows {
				s := tc.steps[i]
				if row["tool"] != s.tool || row["ok"] != (s.reply == "") || row["operation"] != s.operation ||
					!optionalAuditField(row, "error", s.code, s.code != "") ||
					!optionalAuditField(row, "sql_risk", s.risk, s.risk != "") {
					t.Errorf("%s: audit record %s, want tool %s ok %v operation %s", s.sql, row, s.tool, s.reply == "", s.operation)
				}
			}
		})
	}
}

// openAuditWire starts the SDK stdio transport over pipes with audit middleware attached.
func openAuditWire(t *testing.T, s *server.MCPServer, rec *audit.Recorder) *auditWire {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inR.Close(); inW.Close(); outR.Close(); outW.Close() })
	done := make(chan error, 1)
	go func() {
		err := server.NewStdioServer(s).Listen(ctx, inR, outW)
		done <- err
	}()
	return &auditWire{in: inW, out: bufio.NewReader(outR), done: done}
}

type auditWire struct {
	in   *os.File
	out  *bufio.Reader
	done chan error
}

func (w *auditWire) send(t *testing.T, frame string) {
	t.Helper()
	if _, err := w.in.WriteString(frame + "\n"); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func (w *auditWire) read(t *testing.T) fixtureReply {
	t.Helper()
	line, err := w.out.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var r fixtureReply
	if err := json.Unmarshal(line, &r); err != nil || r.JSONRPC != "2.0" || (r.Result == nil) == (r.Error == nil) {
		t.Fatalf("invalid JSON-RPC response: %s", line)
	}
	return r
}

func (w *auditWire) close(t *testing.T) {
	w.in.Close()
	select {
	case err := <-w.done:
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
			t.Logf("transport: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Log("transport close timeout")
	}
}

func initializeFrame(id int, name string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":%q,"version":"fixture"}}}`, id, name)
}

func rpcCall(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

func testAuditDir(t *testing.T) (*audit.Recorder, string) {
	t.Helper()
	// Use a fresh private subdirectory under the test temp dir. EvalSymlinks
	// gives a clean absolute base path for the audit directory.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "logs")
	rec, recErr := audit.NewRecorder(audit.Options{Dir: dir, Source: "contract", RetentionDays: 0}, os.Stderr)
	if recErr != nil {
		t.Fatal(recErr)
	}
	t.Cleanup(func() { rec.Close() })
	return rec, dir
}

func auditLines(t *testing.T, dir string) []map[string]any {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	if err != nil || len(paths) > 1 {
		t.Fatal(paths, err)
	}
	if len(paths) == 0 {
		return nil
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		return nil
	}
	var out []map[string]any
	for i, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		d := json.NewDecoder(strings.NewReader(line))
		d.UseNumber()
		var row map[string]any
		if err := d.Decode(&row); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		out = append(out, row)
	}
	return out
}

func assertAuditFile(t *testing.T, dir string, want []expected) {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	schema, err := compiler.Compile("../audit/testdata/audit-v3.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	got := auditLines(t, dir)
	if len(got) != len(want) {
		t.Fatalf("audit records = %d, want %d\n%s", len(got), len(want), got)
	}
	for i, row := range got {
		if err := schema.Validate(row); err != nil {
			t.Errorf("line %d schema: %v", i+1, err)
		}
		// Default config never records SQL text or the opt-in marker.
		if _, hasSQL := row["sql"]; hasSQL {
			t.Errorf("line %d: unexpected sql field", i+1)
		}
		if _, hasMarker := row["record_sql"]; hasMarker {
			t.Errorf("line %d: unexpected record_sql field", i+1)
		}
		w := want[i]
		if row["tool"] != w.tool || row["ok"] != (w.code == "") ||
			row["rows"] != json.Number(strconv.FormatInt(w.rows, 10)) ||
			row["seq"] != json.Number(strconv.Itoa(i+1)) ||
			!optionalAuditField(row, "operation", w.operation, w.operation != "") ||
			!optionalAuditField(row, "error", w.code, w.code != "") ||
			!optionalAuditField(row, "sql_risk", w.risk, w.risk != "") ||
			(w.truncated == nil && !optionalAuditField(row, "truncated", nil, false)) ||
			(w.truncated != nil && !optionalAuditField(row, "truncated", *w.truncated, true)) {
			t.Errorf("line %d: got %s, want %+v", i+1, row, w)
		}
	}
}

func optionalAuditField(row map[string]any, key string, value any, present bool) bool {
	got, ok := row[key]
	return ok == present && (!ok || got == value)
}

// TestAuditPanic pins the middleware's panic path: exactly one internal_error
// audit record, and the client still receives the SDK's internal panic error.
func TestAuditPanic(t *testing.T) {
	rec, dir := testAuditDir(t)
	s := NewServer(legacyConfig(t), &store.Store{MaxRows: 10, Timeout: time.Second}, "panic", rec)
	s.AddTool(mcp.NewTool("query"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		panic("fixture panic")
	})
	w := openAuditWire(t, s, rec)
	w.send(t, initializeFrame(1, "panic"))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal(string(reply.Error))
	}
	w.send(t, rpcCall(2, "query", `{"sql":"SELECT 1"}`))
	reply := w.read(t)
	if reply.Error == nil || !bytes.Contains(reply.Error, []byte("internal panic: fixture panic")) {
		t.Fatalf("unexpected panic reply: %s", reply.Result)
	}
	w.close(t)
	rec.Close()
	assertAuditFile(t, dir, []expected{{"query", "SELECT", "internal_error", 0, nil, ""}})
}

func toolText(t testing.TB, reply fixtureReply, failed bool) string {
	t.Helper()
	var result struct {
		IsError bool
		Content []mcp.TextContent
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil || result.IsError != failed || len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("unexpected tool reply: result=%s error=%s", reply.Result, reply.Error)
	}
	return result.Content[0].Text
}
