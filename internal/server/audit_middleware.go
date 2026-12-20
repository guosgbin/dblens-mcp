// Package mcpserver owns the MCP stdio service: SDK transport wiring and the audit middleware.
package mcpserver

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// auditMiddleware uses the SDK's own ToolHandlerMiddleware. The audit package
// takes the SDK types directly and owns the whole lifecycle.
func auditMiddleware(rec *audit.Recorder) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			call := audit.BeginToolCall(rec, ctx, req)
			defer func() {
				if r := recover(); r != nil {
					call.FailPanic()
					panic(r)
				}
			}()
			result, err := next(ctx, req)
			call.Finish(result)
			return result, err
		}
	}
}
