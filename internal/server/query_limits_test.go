package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/server"
)

func fixtureServer(t *testing.T, cfg *config.Config) (*server.MCPServer, sqlmock.Sqlmock, *audit.Recorder, string) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer db.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	rec, dir := testAuditDir(t)
	timeout, err := time.ParseDuration(cfg.Limits.QueryTimeout)
	if err != nil {
		t.Fatal(err)
	}
	return NewServer(cfg, &store.Store{DB: db, MaxRows: cfg.Limits.MaxRows, Timeout: timeout}, "fixture", rec), mock, rec, dir
}

func initializedWire(t *testing.T, s *server.MCPServer, rec *audit.Recorder) *auditWire {
	t.Helper()
	w := openAuditWire(t, s, rec)
	w.send(t, initializeFrame(1, "fixture"))
	if r := w.read(t); r.Result == nil {
		t.Fatal(string(r.Error))
	}
	return w
}

func TestQueryLimits(t *testing.T) {
	cfg := legacyConfig(t)
	cfg.Capabilities.Write = true
	cfg.Capabilities.ExplainAnalyze = true
	s, mock, rec, dir := fixtureServer(t, cfg)
	w := initializedWire(t, s, rec)
	w.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	var list struct {
		Tools []struct {
			Name        string
			InputSchema struct {
				Properties map[string]struct {
					Type json.RawMessage
				}
				Required []string
			}
		}
	}
	if err := json.Unmarshal(w.read(t).Result, &list); err != nil || len(list.Tools) != 7 {
		t.Fatal(err, list)
	}
	for _, tool := range list.Tools {
		schema := tool.InputSchema
		for _, key := range []string{"max_rows", "timeout_secs"} {
			p, ok := schema.Properties[key]
			if ok != (tool.Name == "query") || ok && !strings.Contains(string(p.Type), "integer") {
				t.Errorf("%s: %s schema %+v", tool.Name, key, p)
			}
		}
		if tool.Name == "query" && (len(schema.Required) != 1 || schema.Required[0] != "sql") {
			t.Error(schema.Required)
		}
	}
	var want []expected
	for _, tc := range []struct {
		args     string
		n, limit int
	}{
		{`,"max_rows":5`, 0, 5}, {`,"max_rows":5`, 5, 5}, {`,"max_rows":5`, 6, 5}, {`,"max_rows":5`, 1000, 5},
		{`,"max_rows":2000,"timeout_secs":30`, 1001, 1000}, {"", 1001, 1000},
	} {
		rows := sqlmock.NewRows([]string{"n"})
		for i := range tc.n {
			rows.AddRow(i)
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT n FROM t").WillReturnRows(rows)
		mock.ExpectCommit()
		w.send(t, rpcCall(3+len(want), "query", `{"sql":"SELECT n FROM t"`+tc.args+`}`))
		var r struct {
			Rows      []struct{ N int }
			Count     int `json:"row_count"`
			Truncated bool
		}
		text := toolText(t, w.read(t), false)
		count, trunc := min(tc.n, tc.limit), tc.n > tc.limit
		if json.Unmarshal([]byte(text), &r) != nil || len(r.Rows) != count || r.Count != count || r.Truncated != trunc {
			t.Errorf("%d rows %s: got count %d, truncated %v", tc.n, tc.args, r.Count, r.Truncated)
		}
		for i, row := range r.Rows {
			if row.N != i {
				t.Fatal("row order changed")
			}
		}
		want = append(want, expected{"query", "SELECT", "", int64(count), &trunc, "read_only"})
	}
	for _, field := range []string{"max_rows", "timeout_secs"} {
		for _, bad := range []string{"0", "-1", "1.5", "1e2", `"2"`, "true", "[]", "{}"} {
			args := fmt.Sprintf(`{"sql":"SELECT n FROM t",%q:%s}`, field, bad)
			w.send(t, rpcCall(3+len(want), "query", args))
			if got := toolText(t, w.read(t), true); !strings.HasPrefix(got, "[invalid_input]") {
				t.Errorf("%s: %s", args, got)
			}
			want = append(want, expected{"query", "SELECT", "invalid_input", 0, nil, "read_only"})
		}
	}
	w.close(t)
	rec.Close()
	assertAuditFile(t, dir, want)
}
