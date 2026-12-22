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

func newExecuteTool() mcp.Tool {
	return mcp.NewTool(string(toolExecute),
		mcp.WithDescription("Run potentially destructive write SQL. Cancellation does not guarantee rollback. Never retry automatically."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(false),
		mcp.WithInputSchema[executeReq](),
	)
}

func execute(st *store.Store) mcp.TypedToolHandlerFunc[executeReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req executeReq) (*mcp.CallToolResult, error) {
		// Tool registration and this check gate writes independently.
		if category, err := validateSQL(ctx, toolExecute, req.SQL); err != nil {
			return invalidInput(ctx, category, err), nil
		}
		affected, lastID, err := st.Exec(ctx, req.SQL)
		if err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, executeResp{
			RowsAffected: affected, LastInsertID: lastID,
		}, affected, false), nil
	}
}
