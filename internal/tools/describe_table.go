package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/guosgbin/dblens-mcp/internal/sqlguard"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type describeTableReq struct {
	Table string `json:"table,required" jsonschema_description:"Table name"`
}

// indexInfo describes one index; Columns keeps the order of the indexed columns.
type indexInfo struct {
	Name    string   `json:"name"`
	Unique  bool     `json:"unique"`
	Columns []string `json:"columns"`
}

type describeTableResp struct {
	Columns []map[string]any `json:"columns"`
	Indexes []indexInfo      `json:"indexes"`
}

// metadataRowLimit caps DESCRIBE/index/plan reads. Their row count is bounded by the
// schema or the query plan, so the user's max_rows must not cut them silently.
const metadataRowLimit = 10000

// indexQuery reads the index definitions of one table; the table name is a bound argument.
var indexQuery = "SELECT INDEX_NAME, NON_UNIQUE, SEQ_IN_INDEX, COLUMN_NAME " +
	"FROM information_schema.STATISTICS " +
	"WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? " +
	"ORDER BY INDEX_NAME, SEQ_IN_INDEX"

func newDescribeTableTool() mcp.Tool {
	return mcp.NewTool(string(toolDescribeTable),
		mcp.WithDescription("Show columns and indexes for a table. Safe to repeat."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[describeTableReq](),
	)
}

func describeTable(st *store.Store) mcp.TypedToolHandlerFunc[describeTableReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req describeTableReq) (*mcp.CallToolResult, error) {
		if req.Table == "" {
			return invalidInput(ctx, "invalid_input", errors.New("table is required")), nil
		}
		if !sqlguard.ValidTableName(req.Table) {
			return invalidInput(ctx, "invalid_input", fmt.Errorf("invalid table name: %q", req.Table)), nil
		}
		rows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, "DESCRIBE `"+req.Table+"`")
		if err != nil {
			return dbError(ctx, err), nil
		}
		indexRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, indexQuery, req.Table)
		if err != nil {
			return dbError(ctx, err), nil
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
		return reply(ctx, describeTableResp{Columns: rows, Indexes: indexes}, int64(len(rows)), false), nil
	}
}
