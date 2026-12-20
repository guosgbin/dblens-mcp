package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type explainReq struct {
	SQL string `json:"sql,required" jsonschema_description:"SQL statement"`
}

type explainResp struct {
	Plan []map[string]any `json:"plan"`
}

func explain(st *store.Store) mcp.TypedToolHandlerFunc[explainReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, args explainReq) (*mcp.CallToolResult, error) {
		category, err := validateSQL(ctx, toolExplain, args.SQL)
		if err != nil {
			return invalidInput(ctx, category, err), nil
		}
		// ANALYZE executes the statement, so validation above restricts input to read-only SQL.
		rows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, "EXPLAIN ANALYZE "+args.SQL)
		if err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, explainResp{Plan: rows}, int64(len(rows)), false), nil
	}
}
