package tools

import (
	"database/sql/driver"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

func callContext(t *testing.T, st *store.Store, req schemaContextReq) string {
	t.Helper()
	res, err := schemaContext(st)(t.Context(), mcp.CallToolRequest{}, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text
}

func contextTableRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"TABLE_NAME", "TABLE_TYPE", "TABLE_COMMENT", "ENGINE"})
}

func contextColumnRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"TABLE_NAME", "COLUMN_NAME", "COLUMN_TYPE", "IS_NULLABLE", "COLUMN_DEFAULT", "COLUMN_KEY", "EXTRA", "COLUMN_COMMENT"})
}

func expectContextQueries(mock sqlmock.Sqlmock, names []any, tableRows, columnRows *sqlmock.Rows) {
	args := make([]driver.Value, len(names))
	for i, v := range names {
		args[i] = v
	}
	mock.ExpectBegin()
	mock.ExpectQuery("FROM information_schema.TABLES").WithArgs(args...).WillReturnRows(tableRows)
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectQuery("FROM information_schema.COLUMNS").WithArgs(args...).WillReturnRows(columnRows)
	mock.ExpectCommit()
}

func TestSchemaContextInvalidInput(t *testing.T) {
	st, _ := searchTestStore(t)
	for _, req := range []schemaContextReq{
		{Tables: nil},
		{Tables: []string{}},
		{Tables: []string{"bad~name"}},
		{Tables: []string{"orders"}, MaxTables: ptrInt(0)},
		{Tables: []string{"orders"}, MaxTables: ptrInt(-1)},
	} {
		if text := callContext(t, st, req); !strings.HasPrefix(text, "[invalid_input]") {
			t.Fatalf("%+v: got %q", req, text)
		}
	}
}

func TestSchemaContextShape(t *testing.T) {
	st, mock := searchTestStore(t)
	tables := contextTableRows().AddRow("orders", "BASE TABLE", "订单主表", "InnoDB")
	cols := contextColumnRows().
		AddRow("orders", "id", "bigint unsigned", "NO", nil, "PRI", "auto_increment", "主键").
		AddRow("orders", "title", "varchar(255)", "YES", nil, "", "", "")
	expectContextQueries(mock, []any{"orders"}, tables, cols)
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{Tables: []string{"orders"}})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != 1 {
		t.Fatal(resp)
	}
	tc := resp.Tables[0]
	if tc.Name != "orders" || tc.Type != "BASE TABLE" || tc.Comment != "订单主表" || tc.Engine != "InnoDB" {
		t.Fatal(tc)
	}
	if len(tc.Columns) != 2 {
		t.Fatal(tc)
	}
	id := tc.Columns[0]
	if id.Name != "id" || id.Type != "bigint unsigned" || id.Nullable || id.Key != "PRI" ||
		id.Extra != "auto_increment" || id.Comment != "主键" || id.Default != nil {
		t.Fatal(id)
	}
	if tc.Columns[1].Nullable != true || tc.Columns[1].Key != "" {
		t.Fatal(tc.Columns[1])
	}
	if resp.Truncated || resp.CommentBudgetExhausted || len(resp.Missing) != 0 {
		t.Fatal(resp)
	}
}

func TestSchemaContextCaseAndMissing(t *testing.T) {
	st, mock := searchTestStore(t)
	tables := contextTableRows().
		AddRow("orders", "BASE TABLE", "", "InnoDB").
		AddRow("refund_record", "BASE TABLE", "", "InnoDB")
	expectContextQueries(mock, []any{"orders", "refund_record", "not_exist"}, tables, contextColumnRows())
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{
		Tables: []string{"Orders", "refund_record", "not_exist"},
	})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != 2 || resp.Tables[0].Name != "orders" || resp.Tables[1].Name != "refund_record" {
		t.Fatal(resp)
	}
	if len(resp.Missing) != 1 || resp.Missing[0] != "not_exist" {
		t.Fatal(resp.Missing)
	}
}

func TestSchemaContextViewEngine(t *testing.T) {
	st, mock := searchTestStore(t)
	rows := contextTableRows().
		AddRow("orders_view", "VIEW", "", nil)
	expectContextQueries(mock, []any{"orders_view"}, rows, contextColumnRows())
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{
		Tables: []string{"orders_view"},
	})), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Tables[0].Engine != "" {
		t.Fatalf("view engine must be empty, got %q", resp.Tables[0].Engine)
	}
}

func TestSchemaContextCaseDedupe(t *testing.T) {
	st, mock := searchTestStore(t)
	expectContextQueries(mock, []any{"orders"}, contextTableRows().AddRow("orders", "BASE TABLE", "", "InnoDB"), contextColumnRows())
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{
		Tables: []string{"orders", "ORDERS"},
	})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Tables) != 1 || len(resp.Missing) != 0 {
		t.Fatal(resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaContextTruncation(t *testing.T) {
	st, mock := searchTestStore(t)
	requested := make([]string, 0, 9)
	args := make([]any, 0, 8)
	for i := 1; i <= 9; i++ {
		requested = append(requested, "t"+strings.Repeat("x", i))
		if i <= 8 {
			args = append(args, "t"+strings.Repeat("x", i))
		}
	}
	expectContextQueries(mock, args, contextTableRows(), contextColumnRows())
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{Tables: requested})), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Truncated {
		t.Fatal(resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaContextCommentBudget(t *testing.T) {
	st, mock := searchTestStore(t)
	comment := strings.Repeat("注", commentSingleMax)
	tables := contextTableRows().AddRow("t", "BASE TABLE", "", "InnoDB")
	cols := contextColumnRows()
	for i := 0; i < commentTotalMax/commentSingleMax+1; i++ {
		cols.AddRow("t", "c", "int", "YES", nil, "", "", comment)
	}
	expectContextQueries(mock, []any{"t"}, tables, cols)
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{Tables: []string{"t"}})), &resp); err != nil {
		t.Fatal(err)
	}
	colsOut := resp.Tables[0].Columns
	if len(colsOut) != commentTotalMax/commentSingleMax+1 {
		t.Fatal(len(colsOut))
	}
	if colsOut[0].Comment == "" || colsOut[len(colsOut)-1].Comment != "" {
		t.Fatal(colsOut[0], colsOut[len(colsOut)-1])
	}
	if !resp.CommentBudgetExhausted {
		t.Fatal(resp)
	}
}

func TestSchemaContextExactlyEight(t *testing.T) {
	st, mock := searchTestStore(t)
	requested := make([]string, 0, 8)
	args := make([]any, 0, 8)
	for i := 1; i <= 8; i++ {
		requested = append(requested, "t"+strings.Repeat("x", i))
		args = append(args, "t"+strings.Repeat("x", i))
	}
	expectContextQueries(mock, args, contextTableRows(), contextColumnRows())
	var resp schemaContextResp
	if err := json.Unmarshal([]byte(callContext(t, st, schemaContextReq{Tables: requested})), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Truncated {
		t.Fatal(resp)
	}
	// The fixture returns no rows, so all 8 land in missing — boundary without truncation.
	if len(resp.Missing) != 8 {
		t.Fatal(resp.Missing)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
