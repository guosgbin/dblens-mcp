package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

func ptrInt(v int) *int { return &v }

func callSearch(t *testing.T, st *store.Store, req searchSchemaReq) string {
	t.Helper()
	res, err := searchSchema(st)(t.Context(), mcp.CallToolRequest{}, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text
}

func searchResultRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"TABLE_NAME", "COLUMN_NAME", "hit_class", "matched_text"})
}

func TestSearchSchemaInvalidInput(t *testing.T) {
	st, _ := searchTestStore(t)
	for _, req := range []searchSchemaReq{
		{Keyword: ""},
		{Keyword: "   "},
		{Keyword: "x", Limit: ptrInt(0)},
		{Keyword: "x", Limit: ptrInt(-1)},
	} {
		if text := callSearch(t, st, req); !strings.HasPrefix(text, "[invalid_input]") {
			t.Fatalf("%+v: got %q", req, text)
		}
	}
}

func TestSearchSchemaEscapesWildcards(t *testing.T) {
	st, mock := searchTestStore(t)
	mock.ExpectBegin()
	mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").
		WithArgs("a\\_b", "a\\_b", "a\\_b", "a\\_b", 31).
		WillReturnRows(searchResultRows())
	mock.ExpectCommit()
	text := callSearch(t, st, searchSchemaReq{Keyword: "A_B"})
	if !strings.Contains(text, `"matches":[]`) || !strings.Contains(text, `"truncated":false`) {
		t.Fatal(text)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSearchSchemaHitMapping(t *testing.T) {
	st, mock := searchTestStore(t)
	rows := searchResultRows().
		AddRow("order_refund", nil, "table_name", "order_refund").
		AddRow("order_refund", "refund_status", "column_comment", "退款状态")
	mock.ExpectBegin()
	mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").WillReturnRows(rows)
	mock.ExpectCommit()
	var resp searchSchemaResp
	if err := json.Unmarshal([]byte(callSearch(t, st, searchSchemaReq{Keyword: "退款"})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != 2 {
		t.Fatal(resp)
	}
	if resp.Matches[0].Table != "order_refund" || resp.Matches[0].Column != "" || resp.Matches[0].Hit != "table_name" {
		t.Fatal(resp.Matches[0])
	}
	if resp.Matches[1].Column != "refund_status" || resp.Matches[1].Hit != "column_comment" || resp.Matches[1].Text != "退款状态" {
		t.Fatal(resp.Matches[1])
	}
	if resp.Truncated || resp.CommentBudgetExhausted {
		t.Fatal(resp)
	}
}

func TestSearchSchemaTruncationAndClamp(t *testing.T) {
	st, mock := searchTestStore(t)
	rows := searchResultRows().
		AddRow("t1", nil, "table_name", "t1").
		AddRow("t2", nil, "table_name", "t2").
		AddRow("t3", nil, "table_name", "t3")
	mock.ExpectBegin()
	mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").WithArgs("t", "t", "t", "t", 3).WillReturnRows(rows)
	mock.ExpectCommit()
	var resp searchSchemaResp
	if err := json.Unmarshal([]byte(callSearch(t, st, searchSchemaReq{Keyword: "t", Limit: ptrInt(2)})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != 2 || !resp.Truncated {
		t.Fatal(resp)
	}

	// limit 150 clamps to 100, so the probe reads 101 rows.
	mock.ExpectBegin()
	mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").WithArgs("t", "t", "t", "t", 101).WillReturnRows(searchResultRows())
	mock.ExpectCommit()
	if err := json.Unmarshal([]byte(callSearch(t, st, searchSchemaReq{Keyword: "t", Limit: ptrInt(150)})), &resp); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSearchSchemaCommentBudget(t *testing.T) {
	st, mock := searchTestStore(t)
	comment := strings.Repeat("注", commentSingleMax)
	rows := searchResultRows()
	for i := 0; i < commentTotalMax/commentSingleMax+1; i++ {
		rows.AddRow("t", "c", "column_comment", comment)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").WillReturnRows(rows)
	mock.ExpectCommit()
	var resp searchSchemaResp
	if err := json.Unmarshal([]byte(callSearch(t, st, searchSchemaReq{Keyword: "注"})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != commentTotalMax/commentSingleMax+1 {
		t.Fatal(len(resp.Matches))
	}
	if utf8.RuneCountInString(resp.Matches[0].Text) != commentSingleMax || resp.Matches[0].Text == "" {
		t.Fatal(resp.Matches[0])
	}
	if last := resp.Matches[len(resp.Matches)-1]; last.Text != "" {
		t.Fatal(last)
	}
	if !resp.CommentBudgetExhausted {
		t.Fatal(resp)
	}
}

func TestSearchSchemaLimitBoundaries(t *testing.T) {
	st, mock := searchTestStore(t)
	// limit=1 (min valid) probes 2 rows; limit=100 (cap boundary) is not clamped, probes 101.
	for _, tc := range []struct{ limit, probe int }{{1, 2}, {100, 101}} {
		mock.ExpectBegin()
		mock.ExpectQuery("CONVERT\\(LOWER\\(TABLE_NAME\\) USING utf8mb4\\) LIKE").
			WithArgs("n", "n", "n", "n", tc.probe).
			WillReturnRows(searchResultRows())
		mock.ExpectCommit()
		if text := callSearch(t, st, searchSchemaReq{Keyword: "N", Limit: ptrInt(tc.limit)}); !strings.Contains(text, `"matches":`) {
			t.Fatalf("limit %d: %s", tc.limit, text)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
