package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

// searchTestStore is the shared sqlmock fixture for the schema tools' tests.
func searchTestStore(t *testing.T) (*store.Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &store.Store{DB: db, MaxRows: 1000, Timeout: time.Second}, mock
}

func callDescribe(t *testing.T, st *store.Store, req describeTableReq) string {
	t.Helper()
	res, err := describeTable(st)(t.Context(), mcp.CallToolRequest{}, req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(mcp.TextContent).Text
}

func describeColumnRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"COLUMN_NAME", "COLUMN_TYPE", "IS_NULLABLE", "COLUMN_DEFAULT", "COLUMN_KEY", "EXTRA", "COLUMN_COMMENT"})
}

func describeIndexRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"INDEX_NAME", "NON_UNIQUE", "SEQ_IN_INDEX", "COLUMN_NAME"})
}

func describeFKRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"CONSTRAINT_NAME", "COLUMN_NAME", "REFERENCED_TABLE_NAME", "REFERENCED_COLUMN_NAME"})
}

func describeCommentRows(comment string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"TABLE_COMMENT"}).AddRow(comment)
}

// expectDescribe asserts the fixed query sequence (COLUMNS, STATISTICS,
// KEY_COLUMN_USAGE, TABLES) — a fifth query without include_ddl fails the
// expectations, which is the FR-12 count check for this tool.
func expectDescribe(mock sqlmock.Sqlmock, colRows, idxRows, fkRows, commentRows *sqlmock.Rows) {
	for _, spec := range []struct {
		pattern string
		rows    *sqlmock.Rows
	}{
		{"FROM information_schema.COLUMNS", colRows},
		{"FROM information_schema.STATISTICS", idxRows},
		{"KEY_COLUMN_USAGE", fkRows},
		{"FROM information_schema.TABLES", commentRows},
	} {
		mock.ExpectBegin()
		mock.ExpectQuery(spec.pattern).WillReturnRows(spec.rows)
		mock.ExpectCommit()
	}
}

func TestDescribeInvalidInput(t *testing.T) {
	st, _ := searchTestStore(t)
	for _, req := range []describeTableReq{{Table: ""}, {Table: "bad~name"}} {
		if text := callDescribe(t, st, req); !strings.HasPrefix(text, "[invalid_input]") {
			t.Fatalf("%q: got %q", req.Table, text)
		}
	}
}

func TestDescribeMissingTable(t *testing.T) {
	st, mock := searchTestStore(t)
	// The handler stops after the COLUMNS query when no column comes back,
	// so only the first cycle is expected here.
	mock.ExpectBegin()
	mock.ExpectQuery("FROM information_schema.COLUMNS").WillReturnRows(describeColumnRows())
	mock.ExpectCommit()
	if text := callDescribe(t, st, describeTableReq{Table: "nope"}); text != `[not_found] table "nope" not found` {
		t.Fatal(text)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDescribeUnifiedShape(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().
			AddRow("id", "bigint unsigned", "NO", nil, "PRI", "auto_increment", "主键").
			AddRow("title", "varchar(255)", "YES", nil, "", "", ""),
		describeIndexRows().AddRow("PRIMARY", "0", 1, "id"),
		describeFKRows().AddRow("fk_refund_order", "order_id", "orders", "id"),
		describeCommentRows("退款记录表"),
	)
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "refund_record"})), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Columns) != 2 {
		t.Fatal(resp)
	}
	id := resp.Columns[0]
	if id.Name != "id" || id.Type != "bigint unsigned" || id.Nullable || id.Key != "PRI" ||
		id.Extra != "auto_increment" || id.Comment != "主键" || id.Default != nil {
		t.Fatal(id)
	}
	if resp.Columns[1].Nullable != true || resp.Columns[1].Comment != "" {
		t.Fatal(resp.Columns[1])
	}
	if len(resp.Indexes) != 1 || resp.Indexes[0].Name != "PRIMARY" || !resp.Indexes[0].Unique {
		t.Fatal(resp.Indexes)
	}
	if len(resp.ForeignKeys) != 1 || resp.ForeignKeys[0].Name != "fk_refund_order" ||
		resp.ForeignKeys[0].Column != "order_id" || resp.ForeignKeys[0].ReferencedTable != "orders" ||
		resp.ForeignKeys[0].ReferencedColumn != "id" {
		t.Fatal(resp.ForeignKeys)
	}
	if resp.TableComment != "退款记录表" || resp.DDL != "" || resp.DDLTruncated || resp.CommentBudgetExhausted {
		t.Fatal(resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDescribeNoForeignKeys(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().AddRow("id", "int", "NO", nil, "PRI", "", ""),
		describeIndexRows(),
		describeFKRows(),
		describeCommentRows(""),
	)
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "t"})), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ForeignKeys == nil || len(resp.ForeignKeys) != 0 {
		t.Fatal(resp.ForeignKeys)
	}
}

func TestDescribeDDL(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().AddRow("id", "int", "NO", nil, "PRI", "", ""),
		describeIndexRows(),
		describeFKRows(),
		describeCommentRows(""),
	)
	ddl := "CREATE TABLE `t` (`id` int NOT NULL, PRIMARY KEY (`id`))"
	mock.ExpectBegin()
	mock.ExpectQuery("SHOW CREATE TABLE").WillReturnRows(
		sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("t", ddl))
	mock.ExpectCommit()
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "t", IncludeDDL: true})), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DDL != ddl || resp.DDLTruncated {
		t.Fatal(resp)
	}
}

func TestDescribeViewDDL(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().AddRow("id", "int", "NO", nil, "PRI", "", ""),
		describeIndexRows(),
		describeFKRows(),
		describeCommentRows(""),
	)
	ddl := "CREATE ALGORITHM=UNDEFINED DEFINER=`root`@`localhost` VIEW `v` AS select `b`.`id` AS `id` from `b`"
	mock.ExpectBegin()
	mock.ExpectQuery("SHOW CREATE TABLE").WillReturnRows(
		sqlmock.NewRows([]string{"View", "Create View"}).AddRow("v", ddl))
	mock.ExpectCommit()
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "v", IncludeDDL: true})), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DDL != ddl || resp.DDLTruncated {
		t.Fatal(resp)
	}
}

func TestDescribeDDLTruncated(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().AddRow("id", "int", "NO", nil, "PRI", "", ""),
		describeIndexRows(),
		describeFKRows(),
		describeCommentRows(""),
	)
	mock.ExpectBegin()
	mock.ExpectQuery("SHOW CREATE TABLE").WillReturnRows(
		sqlmock.NewRows([]string{"Table", "Create Table"}).AddRow("t", strings.Repeat("字", 40000)))
	mock.ExpectCommit()
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "t", IncludeDDL: true})), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.DDLTruncated || len([]rune(resp.DDL)) != ddlMaxRunes {
		t.Fatal(resp.DDLTruncated, len([]rune(resp.DDL)))
	}
}

func TestDescribeMultipleForeignKeys(t *testing.T) {
	st, mock := searchTestStore(t)
	expectDescribe(mock,
		describeColumnRows().AddRow("id", "int", "NO", nil, "PRI", "", ""),
		describeIndexRows(),
		describeFKRows().
			AddRow("fk_a", "order_id", "orders", "id").
			AddRow("fk_a", "tenant_id", "orders", "tenant").
			AddRow("fk_b", "user_id", "users", "id"),
		describeCommentRows(""),
	)
	var resp describeTableResp
	if err := json.Unmarshal([]byte(callDescribe(t, st, describeTableReq{Table: "t"})), &resp); err != nil {
		t.Fatal(err)
	}
	// Composite FK (fk_a spans two columns) and a second constraint keep SQL order.
	if len(resp.ForeignKeys) != 3 ||
		resp.ForeignKeys[0].Name != "fk_a" || resp.ForeignKeys[0].Column != "order_id" ||
		resp.ForeignKeys[1].Column != "tenant_id" ||
		resp.ForeignKeys[2].Name != "fk_b" || resp.ForeignKeys[2].ReferencedTable != "users" {
		t.Fatal(resp.ForeignKeys)
	}
}
