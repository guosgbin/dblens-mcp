package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestQueryResponseBudget(t *testing.T) {
	s, mock, rec, dir := fixtureServer(t, legacyConfig(t))
	w := initializedWire(t, s, rec)
	var summaries []string
	for i, tc := range []struct {
		sql, typ, value string
		limit           int
		reasons         string
	}{
		{"SELECT 1", "TEXT", "", 0, ""},
		{"SHOW TABLES", "VARCHAR", strings.Repeat("🙂", 1001), 1, "cell_chars"},
		{"EXPLAIN SELECT 1", "TEXT", strings.Repeat("中", 1001), 1, "cell_chars"},
		{"SELECT 1", "BLOB", strings.Repeat("b", 262144), 1, "result_bytes"},
		{"SELECT 1", "JSON", strings.Repeat("a", 1001), 2, "rows,cell_chars"},
	} {
		rows := sqlmock.NewRowsWithColumnDefinition(sqlmock.NewColumn("v").OfType(tc.typ, ""))
		for range tc.limit {
			rows.AddRow([]byte(tc.value))
		}
		mock.ExpectBegin()
		mock.ExpectQuery(tc.sql).WillReturnRows(rows)
		mock.ExpectCommit()
		w.send(t, rpcCall(i+2, "query", `{"sql":"`+tc.sql+`","max_rows":1}`))
		text := toolText(t, w.read(t), false)
		var r struct {
			Rows    []map[string]string
			Reasons []string `json:"truncation_reasons"`
			Count   int      `json:"truncated_cell_count"`
		}
		if err := json.Unmarshal([]byte(text), &r); err != nil || len(text) > 262144 || strings.Join(r.Reasons, ",") != tc.reasons {
			t.Errorf("%s %s: %v, bytes=%d reasons=%v", tc.sql, tc.typ, err, len(text), r.Reasons)
			continue
		}
		summaries = append(summaries, fmt.Sprintf("%d/%d/%v", len(text), r.Count, r.Reasons))
		if tc.limit == 0 && text != `{"rows":[],"row_count":0,"truncated":false}` {
			t.Error(text)
		}
		if r.Count != 0 || strings.Contains(tc.reasons, "cell_chars") {
			if r.Count != 1 || len(r.Rows) != 1 || len([]rune(r.Rows[0]["v"])) != 1000 {
				t.Errorf("invalid preview for %s", tc.typ)
			}
		}
	}
	w.close(t)
	rec.Close()
	events := auditLines(t, dir)
	if len(events) != len(summaries) {
		t.Fatal(len(events))
	}
	for i, e := range events {
		if fmt.Sprintf("%v/%v/%v", e["response_bytes"], e["truncated_cell_count"], e["truncation_reasons"]) != summaries[i] || e["truncated_cells"] != nil {
			t.Errorf("wrong audit projection: %v", e)
		}
	}
}
