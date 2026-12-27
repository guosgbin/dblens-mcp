package tools

import (
	"context"
	"errors"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type queryReq struct {
	SQL         string `json:"sql" jsonschema:"SQL statement"`
	MaxRows     *int   `json:"max_rows,omitempty" jsonschema:"Maximum returned rows, capped by limits.max_rows"`
	TimeoutSecs *int   `json:"timeout_secs,omitempty" jsonschema:"Timeout in seconds, capped by limits.query_timeout"`
}

func newQueryTool() mcp.Tool {
	return mcp.NewTool(string(toolQuery),
		mcp.WithDescription("Run read-only SQL. Use plain EXPLAIN here for estimated plans, not EXPLAIN ANALYZE; "+
			"for EXPLAIN ANALYZE use the explain tool with the inner SELECT. "+
			"Sample few columns and rows. max_rows and timeout_secs (seconds) can only lower configured limits; SQL is not rewritten. "+
			"If truncated, check all truncation_reasons: rows (page by stable key), cell_chars (read a substring), result_bytes (select fewer columns or rows)."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[queryReq](),
	)
}

func query(st *store.Store, chars, budget int, policy sqlpolicy.Policy) mcp.TypedToolHandlerFunc[queryReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req queryReq) (*mcp.CallToolResult, error) {
		if category, err := validateSQL(policy, toolQuery, req.SQL); err != nil {
			return invalidInput(ctx, category, err), nil
		}
		limit, ok := requestLimit(req.MaxRows, st.MaxRows)
		if !ok {
			return invalidInput(ctx, "invalid_input", errors.New("max_rows must be a positive integer")), nil
		}
		// Round only the parsing ceiling up. The store enforces the exact duration.
		seconds, ok := requestLimit(req.TimeoutSecs, int((st.Timeout+time.Second-1)/time.Second))
		if !ok {
			return invalidInput(ctx, "invalid_input", errors.New("timeout_secs must be a positive integer")), nil
		}
		if timeout := time.Duration(seconds) * time.Second; timeout < st.Timeout {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		result := queryResultCollector{
			chars:  chars,
			budget: budget,
		}
		extra, err := st.ReadRows(ctx, limit, req.SQL, result.addRow)
		if err != nil {
			if errors.Is(err, errResultEncoding) {
				return errorResult("internal_error", errResultEncoding), nil
			}
			return dbError(ctx, err), nil
		}

		text, err := result.buildResult(extra)
		if err != nil {
			return errorResult("internal_error", errResultEncoding), nil
		}
		return mcp.NewToolResultText(text), nil
	}
}

// A missing value inherits the configured ceiling.
func requestLimit(requested *int, ceiling int) (int, bool) {
	if requested == nil {
		return ceiling, true
	}
	if *requested < 1 {
		return 0, false
	}
	return min(*requested, ceiling), true
}
