package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type explainReq struct {
	SQL string `json:"sql,required" jsonschema_description:"SQL statement"`
}

type explainResp struct {
	Plan []map[string]any `json:"plan"`
}

func newExplainTool() mcp.Tool {
	return mcp.NewTool(string(toolExplain),
		mcp.WithDescription("Run EXPLAIN ANALYZE on a read-only query. The query is actually executed; use query with ordinary EXPLAIN for estimates."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[explainReq](),
	)
}

func explain(st *store.Store, policy sqlpolicy.Policy) mcp.TypedToolHandlerFunc[explainReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req explainReq) (*mcp.CallToolResult, error) {
		if category, err := validateSQL(policy, toolExplain, req.SQL); err != nil {
			return invalidInput(ctx, category, err), nil
		}
		// ANALYZE executes the statement, so validation above restricts input to read-only SQL.
		rows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit, "EXPLAIN ANALYZE "+req.SQL)
		if err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, explainResp{Plan: rows}), nil
	}
}
