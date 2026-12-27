package mcpserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The audit file is on the user's disk, so nothing the client said or the
// database returned may leak into it: only bounded labels and categories.
func TestAuditRedaction(t *testing.T) {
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
	s := NewServer(cfg, st, "redaction", rec)
	w := openAuditWire(t, s, rec)

	w.send(t, initializeFrame(1, "demo"))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal(string(reply.Error))
	}

	// Successful query with sensitive SQL and data: neither may appear.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT 'SENSITIVE_SQL'").WillReturnRows(
		sqlmock.NewRows([]string{"SENSITIVE_COLUMN"}).AddRow("SENSITIVE_VALUE"))
	mock.ExpectCommit()
	w.send(t, rpcCall(2, "query", `{"sql":"SELECT 'SENSITIVE_SQL'"}`))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal("sensitive query failed")
	}

	// Rejected write with sensitive SQL and table (query tool rejects writes):
	// the rejection is a tool error result, so Result carries it.
	w.send(t, rpcCall(3, "query", `{"sql":"UPDATE SENSITIVE_TABLE SET c=1"}`))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal("sensitive write missing rejection")
	}

	// Unknown tool with a sensitive name.
	w.send(t, rpcCall(4, "SENSITIVE_TOOL", `{}`))
	if reply := w.read(t); reply.Error == nil {
		t.Fatal("unknown tool accepted")
	}

	// Database failure with a sensitive driver message.
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT 2").WillReturnError(fmt.Errorf("SENSITIVE_DRIVER dial tcp SENSITIVE_HOST: connection refused"))
	mock.ExpectRollback()
	w.send(t, rpcCall(5, "query", `{"sql":"SELECT 2"}`))
	if reply := w.read(t); reply.Result == nil {
		t.Fatal("sensitive failure missing")
	}

	// Client label sanitization: invalid names audit as unknown.
	for i, name := range []string{"SENSITIVE_CTRL\n", strings.Repeat("SENSITIVE_LONG", 8), "   "} {
		w.send(t, initializeFrame(i+2, name))
		if reply := w.read(t); reply.Result == nil {
			t.Fatalf("handshake %d failed", i+2)
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT 3").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
		mock.ExpectCommit()
		w.send(t, rpcCall(i+2, "query", `{"sql":"SELECT 3"}`))
		if reply := w.read(t); reply.Result == nil {
			t.Fatalf("query after handshake %d failed", i+2)
		}
	}

	w.close(t)
	rec.Close() // drain before reading the file

	// Every record must pass the v3 schema and carry only bounded values.
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	schema, err := compiler.Compile("../audit/testdata/audit-v3.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) == 0 {
		t.Fatal("audit file is empty")
	}
	for i, line := range lines {
		d := json.NewDecoder(strings.NewReader(line))
		d.UseNumber()
		row := map[string]any{}
		if err := d.Decode(&row); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if err := schema.Validate(row); err != nil {
			t.Errorf("line %d schema: %v", i+1, err)
		}
		if _, hasSQL := row["sql"]; hasSQL {
			t.Errorf("line %d: unexpected sql field", i+1)
		}
		if _, hasMarker := row["record_sql"]; hasMarker {
			t.Errorf("line %d: unexpected record_sql field", i+1)
		}
		if client := row["client"]; client == "unknown" && i < 3 {
			t.Errorf("line %d: demo client not recognized", i+1)
		}
	}

	// The file itself must not contain any sensitive marker.
	for _, marker := range []string{"SENSITIVE_SQL", "SENSITIVE_VALUE", "SENSITIVE_TABLE", "SENSITIVE_TOOL",
		"SENSITIVE_DRIVER", "SENSITIVE_HOST", "SENSITIVE_COLUMN", "SENSITIVE_CTRL", "SENSITIVE_LONG"} {
		if strings.Contains(string(raw), marker) {
			t.Errorf("audit file leaks %q", marker)
		}
	}
	// The sanitized-unknown label is the only acceptable fallback.
	if strings.Count(string(raw), `"client":"unknown"`) != 3 {
		t.Errorf("invalid client labels were not normalized to unknown")
	}
}
