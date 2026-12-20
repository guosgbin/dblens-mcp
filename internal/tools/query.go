package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type queryReq struct {
	SQL string `json:"sql,required" jsonschema_description:"SQL statement"`
}

type queryResp struct {
	Rows      []map[string]any `json:"rows"`
	RowCount  int              `json:"row_count"`
	Truncated bool             `json:"truncated"`
}

func query(st *store.Store) mcp.TypedToolHandlerFunc[queryReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, args queryReq) (*mcp.CallToolResult, error) {
		category, err := validateSQL(ctx, toolQuery, args.SQL)
		if err != nil {
			return invalidInput(ctx, category, err), nil
		}
		rows, truncated, err := st.ReadQuery(ctx, args.SQL)
		if err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, queryResp{
			Rows: rows, RowCount: len(rows), Truncated: truncated,
		}, int64(len(rows)), truncated), nil
	}
}
