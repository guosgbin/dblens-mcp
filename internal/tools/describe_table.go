package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type describeTableReq struct {
	Table      string `json:"table,required" jsonschema_description:"Table name, not a SQL statement"`
	IncludeDDL bool   `json:"include_ddl,omitempty" jsonschema_description:"Include the SHOW CREATE TABLE statement"`
}

// indexInfo describes one index; Columns keeps the order of the indexed columns.
type indexInfo struct {
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
}

type foreignKeyRow struct {
	Name             string `json:"name"`
	Column           string `json:"column"`
	ReferencedTable  string `json:"referenced_table"`
	ReferencedColumn string `json:"referenced_column"`
}

// Columns use the unified schemaColumn shape shared with get_schema_context;
// the v0.3 DESCRIBE keys (Field/Type/…) are gone (breaking change, FR-13).
type schemaColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Default  any    `json:"default"`
	Key      string `json:"key"`
	Extra    string `json:"extra"`
	Comment  string `json:"comment"`
}
type describeTableResp struct {
	Columns                []schemaColumn  `json:"columns"`
	Indexes                []indexInfo     `json:"indexes"`
	TableComment           string          `json:"table_comment"`
	ForeignKeys            []foreignKeyRow `json:"foreign_keys"`
	DDL                    string          `json:"ddl,omitempty"`
	DDLTruncated           bool            `json:"ddl_truncated,omitempty"`
	CommentBudgetExhausted bool            `json:"comment_budget_exhausted"`
}

// metadataRowLimit caps metadata reads. Their row count is bounded by the
// schema, so the user's max_rows must not cut them silently.
const metadataRowLimit = 10000

// ddlMaxRunes bounds the optional SHOW CREATE TABLE output (FR-9).
const ddlMaxRunes = 32768

// All four queries compare the utf8mb3 information_schema name column against a
// bound argument through CONVERT to utf8mb4 (lossless for the column, so a
// 4-byte argument misses instead of failing with MySQL 3854) and pin
// utf8mb4_bin to keep the exact-match and keyset semantics of the raw column.
const tableNameEquals = "CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ?"

// indexQuery reads the index definitions of one table; the table name is a bound argument.
var indexQuery = "SELECT INDEX_NAME, NON_UNIQUE, SEQ_IN_INDEX, COLUMN_NAME " +
	"FROM information_schema.STATISTICS " +
	"WHERE TABLE_SCHEMA = DATABASE() AND " + tableNameEquals + " " +
	"ORDER BY INDEX_NAME, SEQ_IN_INDEX"

// describeColumnsQuery replaces DESCRIBE: same semantics, plus the column comment.
// The identifier order matches the unified schemaColumn shape.
var describeColumnsQuery = "SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT " +
	"FROM information_schema.COLUMNS " +
	"WHERE TABLE_SCHEMA = DATABASE() AND " + tableNameEquals + " " +
	"ORDER BY ORDINAL_POSITION"

var describeForeignKeysQuery = "SELECT CONSTRAINT_NAME, COLUMN_NAME, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME " +
	"FROM information_schema.KEY_COLUMN_USAGE " +
	"WHERE TABLE_SCHEMA = DATABASE() AND " + tableNameEquals + " AND REFERENCED_TABLE_NAME IS NOT NULL " +
	"ORDER BY CONSTRAINT_NAME, ORDINAL_POSITION"

var describeTableCommentQuery = "SELECT TABLE_COMMENT FROM information_schema.TABLES " +
	"WHERE TABLE_SCHEMA = DATABASE() AND " + tableNameEquals

func newDescribeTableTool() mcp.Tool {
	return mcp.NewTool(string(toolDescribeTable),
		mcp.WithDescription("Show columns with comments, indexes, foreign keys and the table comment for one table. "+
			"Pass a table name, not a SQL statement. Optional include_ddl adds SHOW CREATE TABLE. Safe to repeat."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[describeTableReq](),
	)
}

func describeTable(st *store.Store) mcp.TypedToolHandlerFunc[describeTableReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req describeTableReq) (*mcp.CallToolResult, error) {
		if req.Table == "" {
			return invalidInput(ctx, "invalid_input", errors.New("table is required")), nil
		}
		if !ValidIdentifier(req.Table) {
			return invalidInput(ctx, "invalid_input", fmt.Errorf("invalid table name: %q", req.Table)), nil
		}

		budget := newCommentBudget()
		columns, found, err := fetchDescribeColumns(ctx, st, req.Table, budget)
		if err != nil {
			return dbError(ctx, err), nil
		}
		if !found {
			// DESCRIBE errored on missing tables; keep that behavior as not_found.
			return dbError(ctx, &NotFoundError{Kind: "table", Name: req.Table}), nil
		}
		indexes, err := fetchDescribeIndexes(ctx, st, req.Table)
		if err != nil {
			return dbError(ctx, err), nil
		}
		foreignKeys, err := fetchDescribeForeignKeys(ctx, st, req.Table)
		if err != nil {
			return dbError(ctx, err), nil
		}
		tableComment, err := fetchDescribeTableComment(ctx, st, req.Table, budget)
		if err != nil {
			return dbError(ctx, err), nil
		}
		resp := describeTableResp{
			Columns:                columns,
			Indexes:                indexes,
			TableComment:           tableComment,
			ForeignKeys:            foreignKeys,
			CommentBudgetExhausted: budget.Exhausted(),
		}
		if req.IncludeDDL {
			if err := attachDescribeDDL(ctx, st, req.Table, &resp); err != nil {
				return dbError(ctx, err), nil
			}
		}
		return reply(ctx, resp), nil
	}
}

// fetchDescribeColumns runs the unified-shape column query; found is false when
// the table does not exist (the caller keeps the old DESCRIBE error behavior).
func fetchDescribeColumns(ctx context.Context, st *store.Store, table string, budget *commentBudget) ([]schemaColumn, bool, error) {
	colRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, describeColumnsQuery, table)
	if err != nil {
		return nil, false, err
	}
	columns := make([]schemaColumn, 0, len(colRows))
	for _, row := range colRows {
		columns = append(columns, schemaColumn{
			Name:     fmt.Sprint(row["COLUMN_NAME"]),
			Type:     fmt.Sprint(row["COLUMN_TYPE"]),
			Nullable: fmt.Sprint(row["IS_NULLABLE"]) == "YES",
			Default:  row["COLUMN_DEFAULT"],
			Key:      fmt.Sprint(row["COLUMN_KEY"]),
			Extra:    fmt.Sprint(row["EXTRA"]),
			Comment:  budget.take(stringOrNull(row["COLUMN_COMMENT"])),
		})
	}
	return columns, len(colRows) > 0, nil
}

// fetchDescribeIndexes groups the STATISTICS rows into ordered indexes.
func fetchDescribeIndexes(ctx context.Context, st *store.Store, table string) ([]indexInfo, error) {
	indexRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, indexQuery, table)
	if err != nil {
		return nil, err
	}
	indexes := make([]indexInfo, 0)
	for _, row := range indexRows {
		name := fmt.Sprint(row["INDEX_NAME"])
		if len(indexes) == 0 || indexes[len(indexes)-1].Name != name {
			indexes = append(indexes, indexInfo{Name: name, Unique: fmt.Sprint(row["NON_UNIQUE"]) == "0"})
		}
		last := &indexes[len(indexes)-1]
		last.Columns = append(last.Columns, fmt.Sprint(row["COLUMN_NAME"]))
	}
	return indexes, nil
}

func fetchDescribeForeignKeys(ctx context.Context, st *store.Store, table string) ([]foreignKeyRow, error) {
	fkRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, describeForeignKeysQuery, table)
	if err != nil {
		return nil, err
	}
	foreignKeys := make([]foreignKeyRow, 0, len(fkRows))
	for _, row := range fkRows {
		foreignKeys = append(foreignKeys, foreignKeyRow{
			Name:             fmt.Sprint(row["CONSTRAINT_NAME"]),
			Column:           fmt.Sprint(row["COLUMN_NAME"]),
			ReferencedTable:  fmt.Sprint(row["REFERENCED_TABLE_NAME"]),
			ReferencedColumn: fmt.Sprint(row["REFERENCED_COLUMN_NAME"]),
		})
	}
	return foreignKeys, nil
}

func fetchDescribeTableComment(ctx context.Context, st *store.Store, table string, budget *commentBudget) (string, error) {
	commentRows, _, err := st.ReadQueryWithLimit(ctx, 1, describeTableCommentQuery, table)
	if err != nil {
		return "", err
	}
	if len(commentRows) == 0 {
		return "", nil
	}
	return budget.take(stringOrNull(commentRows[0]["TABLE_COMMENT"])), nil
}

// attachDescribeDDL runs SHOW CREATE TABLE for include_ddl and truncates at
// ddlMaxRunes. ValidIdentifier has checked the identifier; quoting stays explicit.
func attachDescribeDDL(ctx context.Context, st *store.Store, table string, resp *describeTableResp) error {
	ddlRows, _, err := st.ReadQueryWithLimit(ctx, 1, "SHOW CREATE TABLE `"+table+"`")
	if err != nil {
		return err
	}
	if len(ddlRows) > 0 {
		// SHOW CREATE TABLE puts the definition in "Create Table" for base
		// tables and in "Create View" for views (MySQL 8, verified).
		text := stringOrNull(ddlRows[0]["Create Table"])
		if text == "" {
			text = stringOrNull(ddlRows[0]["Create View"])
		}
		resp.DDL, resp.DDLTruncated = truncateChars(text, ddlMaxRunes)
	}
	return nil
}
