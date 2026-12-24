package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestToolHints(t *testing.T) {
	for _, write := range []bool{false, true} {
		for _, analyze := range []bool{false, true} {
			t.Run(fmt.Sprintf("write=%t/analyze=%t", write, analyze), func(t *testing.T) {
				cfg := legacyConfig(t)
				cfg.Capabilities.Write = write
				cfg.Capabilities.ExplainAnalyze = analyze
				s, mock, rec, _ := fixtureServer(t, cfg)
				defer rec.Close()
				w := initializedWire(t, s, rec)
				defer w.close(t)
				w.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
				var list mcp.ListToolsResult
				if err := json.Unmarshal(w.read(t).Result, &list); err != nil {
					t.Fatal(err)
				}
				enabled := map[string]bool{"list_tables": true, "describe_table": true, "search_schema": true, "get_schema_context": true, "query": true, "execute": write, "explain": analyze}
				for _, tool := range list.Tools {
					if !enabled[tool.Name] {
						t.Errorf("unexpected tool %q", tool.Name)
					}
					delete(enabled, tool.Name)
					a := tool.Annotations
					metadata := tool.Name != "execute"
					if a.ReadOnlyHint == nil || *a.ReadOnlyHint != (tool.Name != "execute") || a.DestructiveHint == nil || *a.DestructiveHint != (tool.Name == "execute") || a.IdempotentHint == nil || *a.IdempotentHint != metadata {
						t.Errorf("%s: incorrect annotations %+v", tool.Name, a)
					}
					for _, word := range map[string][]string{"query": {"max_rows", "timeout_secs", "EXPLAIN", "cell_chars", "result_bytes"}, "execute": {"rollback", "retry"}, "explain": {"actually executed"}}[tool.Name] {
						if !strings.Contains(tool.Description, word) {
							t.Errorf("%s: missing %q", tool.Name, word)
						}
					}
				}
				id := 3
				for name, required := range enabled {
					if required {
						t.Fatalf("missing %s", name)
					}
					w.send(t, rpcCall(id, name, `{"sql":"SELECT 1"}`))
					id++
					if r := w.read(t); len(r.Error) == 0 {
						t.Errorf("disabled %s callable: %s", name, r.Result)
					}
				}
				for _, sql := range []string{"DELETE FROM orders", "EXPLAIN ANALYZE SELECT 1"} {
					w.send(t, rpcCall(id, "query", fmt.Sprintf(`{"sql":%q}`, sql)))
					id++
					if got := toolText(t, w.read(t), true); !strings.HasPrefix(got, "[read_only_violation]") {
						t.Error(got)
					}
				}
				mock.ExpectBegin()
				mock.ExpectQuery("EXPLAIN SELECT 1").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
				mock.ExpectCommit()
				w.send(t, rpcCall(id, "query", `{"sql":"EXPLAIN SELECT 1"}`))
				if got := toolText(t, w.read(t), false); got != `{"rows":[{"id":1}],"row_count":1,"truncated":false}` {
					t.Error(got)
				}
			})
		}
	}
}
