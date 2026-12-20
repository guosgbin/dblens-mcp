package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type executeReq struct {
	SQL string `json:"sql,required" jsonschema_description:"SQL statement"`
}

type executeResp struct {
	RowsAffected int64 `json:"rows_affected"`
	LastInsertID int64 `json:"last_insert_id"`
}

func execute(st *store.Store) mcp.TypedToolHandlerFunc[executeReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, args executeReq) (*mcp.CallToolResult, error) {
		// Tool registration and this check gate writes independently.
		category, err := validateSQL(ctx, toolExecute, args.SQL)
		if err != nil {
			return invalidInput(ctx, category, err), nil
		}
		affected, lastID, err := st.Exec(ctx, args.SQL)
		if err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, executeResp{
			RowsAffected: affected, LastInsertID: lastID,
		}, affected, false), nil
	}
}
