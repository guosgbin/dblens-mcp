// Package tools implements and registers the MCP tools: argument binding, SQL
// validation, execution, reply encoding and the tool/capability registry.
package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
)

func invalidInput(ctx context.Context, category string, err error) *mcp.CallToolResult {
	return errorResult(category, err)
}

func dbError(ctx context.Context, err error) *mcp.CallToolResult {
	code, message := databaseDiagnostic(err)
	return mcp.NewToolResultError("[" + code + "] " + message)
}

func reply(ctx context.Context, value any) *mcp.CallToolResult {
	text, ok := encode(value)
	if !ok {
		// An unencodable result must not become a successful, empty reply.
		return mcp.NewToolResultError(text)
	}
	return mcp.NewToolResultText(text)
}

func errorResult(category string, err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(fmt.Sprintf("[%s] %v", category, err))
}

// encode retains the original safe fallback while exposing failure to the handler.
func encode(v any) (string, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		// An unencodable value must not become a successful, empty reply.
		b, _ = json.Marshal(map[string]string{"error": "database_error", "message": "result encoding failed"})
	}
	return string(b), err == nil
}

// stringOrNull turns a metadata row value into text; SQL NULL must not print as "<nil>".
func stringOrNull(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
