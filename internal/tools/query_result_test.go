package tools

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type testResult struct {
	Rows      []map[string]any `json:"rows"`
	Count     int              `json:"row_count"`
	Truncated bool             `json:"truncated"`
	Reasons   []string         `json:"truncation_reasons"`
	Cells     int              `json:"truncated_cell_count"`
	Positions []struct {
		Row    int
		Column string
	} `json:"truncated_cells"`
}

func runLimited(t *testing.T, chars, budget int, rows *sqlmock.Rows) testResult {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m.ExpectBegin()
	m.ExpectQuery("SELECT").WillReturnRows(rows).RowsWillBeClosed()
	m.ExpectCommit()
	var req mcp.CallToolRequest
	result, err := query(&store.Store{DB: db, MaxRows: 1000, Timeout: time.Second}, chars, budget, sqlpolicy.Policy{})(t.Context(), req, queryReq{SQL: "SELECT * FROM t"})
	if err != nil || result.IsError {
		t.Fatal(result, err)
	}
	raw := result.Content[0].(mcp.TextContent).Text
	var got testResult
	if err := json.Unmarshal([]byte(raw), &got); err != nil || len(raw) > budget || got.Count != len(got.Rows) || got.Truncated != (len(got.Reasons) > 0) {
		t.Fatalf("invalid %d/%d bytes: %v", len(raw), budget, err)
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestByteBoundaries(t *testing.T) {
	key := strings.Repeat("\"<\\\n", 5)
	value := strings.Repeat("中文🙂\t", 12)
	row, _ := json.Marshal(map[string]string{key: value})
	full := len(`{"rows":[],"row_count":10,"truncated":false}`) + 10*len(row) + 9
	for _, delta := range []int{-1, 0, 1} {
		rows := sqlmock.NewRows([]string{key})
		for range 10 {
			rows.AddRow(value)
		}
		got := runLimited(t, 0, full+delta, rows)
		if delta < 0 {
			if got.Count != 9 || strings.Join(got.Reasons, ",") != "result_bytes" {
				t.Fatal(got.Count, got.Reasons)
			}
		} else if got.Truncated || got.Count != 10 {
			t.Fatal(got.Count, got.Reasons)
		}
	}
	for _, n := range []int{10, 100} {
		rows := sqlmock.NewRows([]string{"v"}).AddRow(strings.Repeat("a", 600)).AddRow(strings.Repeat("b", 600))
		for range n {
			rows.AddRow("short")
		}
		rows.RowError(2, errors.New("must not read past stop"))
		got := runLimited(t, 0, 1024, rows)
		if got.Count != 1 || strings.Join(got.Reasons, ",") != "result_bytes" {
			t.Fatal(got)
		}
	}
}

func TestTextPreviewPositions(t *testing.T) {
	rows := sqlmock.NewRowsWithColumnDefinition(sqlmock.NewColumn("z").OfType("TEXT", ""), sqlmock.NewColumn("a").OfType("JSON", ""), sqlmock.NewColumn("z").OfType("VARCHAR", ""), sqlmock.NewColumn("b").OfType("BLOB", []byte{}), sqlmock.NewColumn("d").OfType("DECIMAL", ""))
	for range 13 {
		rows.AddRow("中文🙂甲", "abcdef", "中文🙂", []byte("abcdef"), []byte("123.45"))
	}
	got := runLimited(t, 3, 4096, rows)
	if got.Cells != 26 || len(got.Positions) != 20 || got.Positions[0].Column != "z" || got.Positions[1].Column != "a" || got.Positions[19].Row != 9 {
		t.Fatal(got)
	}
	r := got.Rows[0]
	if r["z"] != "中文🙂" || r["z_2"] != "中文🙂" || r["b"] != "abcdef" || r["d"] != "123.45" {
		t.Fatal(r)
	}
	key := strings.Repeat("z", 600)
	got = runLimited(t, 3, 1024, sqlmock.NewRowsWithColumnDefinition(sqlmock.NewColumn(key).OfType("TEXT", "")).AddRow("long"))
	if got.Count != 1 || got.Cells != 1 || len(got.Positions) != 0 || strings.Join(got.Reasons, ",") != "cell_chars" {
		t.Fatal(got)
	}
}

func TestSummaryDisplacesLastPreview(t *testing.T) {
	// With the preview marker the row fits until an extra row is confirmed.
	r := queryResultCollector{chars: 1, budget: 1024}
	cols := []store.Column{{Name: "v", Text: true}, {Name: "binary"}}
	ok, err := r.addRow(cols, []any{"ab", strings.Repeat("v", 897)})
	if !ok || err != nil {
		t.Fatalf("candidate: %v %v", ok, err)
	}
	text, err := r.buildResult(true)
	if err != nil || text != `{"rows":[],"row_count":0,"truncated":true,"truncation_reasons":["rows","result_bytes"]}` {
		t.Fatalf("got %d bytes %v", len(text), err)
	}
}

func TestQuerySummaryBound(t *testing.T) {
	// The fast fit check must cover the widest mandatory envelope. Positions
	// are optional and are always checked separately against the actual budget.
	maxSummary := queryResp{Rows: []json.RawMessage{}, RowCount: math.MaxInt, Truncated: true, Reasons: []string{"rows", "cell_chars", "result_bytes"}, CellCount: math.MaxInt}
	data, err := json.Marshal(maxSummary)
	if err != nil || len(data) > summaryBoundBytes {
		t.Fatalf("mandatory envelope: %d bytes, %v", len(data), err)
	}
}

func TestResultMatchesStandardJSON(t *testing.T) {
	// Brackets and escaped text in both keys and values must remain data.
	cols := []store.Column{{Name: `a"[]`, Text: true}, {Name: "b"}}
	r := queryResultCollector{chars: 3, budget: 4096}
	for _, row := range [][]any{{"[]🙂abc", "\x00\n<>&"}, {nil, `"rows":[]`}} {
		if ok, err := r.addRow(cols, row); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	expected := r.buildResponse(true)
	expected.Rows = r.rows
	expected.Cells = r.positions
	want, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.buildResult(true)
	if err != nil || got != string(want) {
		t.Fatalf("got %s, want %s, %v", got, want, err)
	}
}
