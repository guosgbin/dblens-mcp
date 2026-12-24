package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

func callListTables(t *testing.T, st *store.Store, req listTablesReq) string {
	t.Helper()
	res, err := listTables(st)(t.Context(), mcp.CallToolRequest{}, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text
}

func listTableRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"TABLE_NAME", "TABLE_TYPE", "TABLE_COMMENT"})
}

func TestListTablesObjectsAndPaging(t *testing.T) {
	st, mock := searchTestStore(t)
	rows := listTableRows().
		AddRow("a", "BASE TABLE", "表A").
		AddRow("b", "VIEW", "").
		AddRow("c", "BASE TABLE", "")
	mock.ExpectBegin()
	mock.ExpectQuery("COLLATE utf8mb4_bin > ?").WithArgs("", 3).WillReturnRows(rows)
	mock.ExpectCommit()
	var resp listTablesResp
	if err := json.Unmarshal([]byte(callListTables(t, st, listTablesReq{Limit: 2})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != 2 {
		t.Fatal(resp)
	}
	if resp.Tables[0].Name != "a" || resp.Tables[0].Type != "BASE TABLE" || resp.Tables[0].Comment != "表A" {
		t.Fatal(resp.Tables[0])
	}
	if resp.Tables[1].Type != "VIEW" {
		t.Fatal(resp.Tables[1])
	}
	if !resp.HasMore || resp.NextCursor != "b" {
		t.Fatal(resp)
	}

	mock.ExpectBegin()
	mock.ExpectQuery("COLLATE utf8mb4_bin > ?").WithArgs("b", 3).WillReturnRows(listTableRows().AddRow("c", "BASE TABLE", ""))
	mock.ExpectCommit()
	if err := json.Unmarshal([]byte(callListTables(t, st, listTablesReq{After: "b", Limit: 2})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != 1 || resp.Tables[0].Name != "c" || resp.HasMore || resp.NextCursor != nil {
		t.Fatal(resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestListTablesInvalidLimit(t *testing.T) {
	st, _ := searchTestStore(t)
	if text := callListTables(t, st, listTablesReq{Limit: -1}); !strings.HasPrefix(text, "[invalid_input]") {
		t.Fatal(text)
	}
}

func TestListTablesDefaultLimitAndBudget(t *testing.T) {
	st, mock := searchTestStore(t)
	comment := strings.Repeat("注", commentSingleMax)
	rows := listTableRows()
	for i := 0; i < commentTotalMax/commentSingleMax+1; i++ {
		rows.AddRow("t", "BASE TABLE", comment)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("COLLATE utf8mb4_bin > ?").WillReturnRows(rows)
	mock.ExpectCommit()
	var resp listTablesResp
	if err := json.Unmarshal([]byte(callListTables(t, st, listTablesReq{})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != commentTotalMax/commentSingleMax+1 || resp.HasMore {
		t.Fatal(len(resp.Tables), resp.HasMore)
	}
	if resp.Tables[0].Comment == "" || resp.Tables[len(resp.Tables)-1].Comment != "" {
		t.Fatal(resp.Tables[0], resp.Tables[len(resp.Tables)-1])
	}
	if !resp.CommentBudgetExhausted {
		t.Fatal(resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
