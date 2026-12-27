package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// The authoritative tool identifiers.
const (
	toolListTables    = "list_tables"
	toolDescribeTable = "describe_table"
	toolSearchSchema  = "search_schema"
	toolSchemaContext = "get_schema_context"
	toolQuery         = "query"
	toolExecute       = "execute"
	toolExplain       = "explain"
)

var readOnlyToolAnnotation = mcp.ToolAnnotation{
	ReadOnlyHint:    mcp.ToBoolPtr(true),
	DestructiveHint: mcp.ToBoolPtr(false),
	IdempotentHint:  mcp.ToBoolPtr(true),
	OpenWorldHint:   mcp.ToBoolPtr(true),
}

// defaultTools returns the read-only tool core, which is always enabled; the
// write and explain_analyze switches add their tools on top of it.
func defaultTools() []string {
	return []string{
		string(toolListTables),
		string(toolDescribeTable),
		string(toolSearchSchema),
		string(toolSchemaContext),
		string(toolQuery),
	}
}

// enabledTools derives the tool set from the capability switches: the read-only
// trio is always present, a switch authorizes and exposes its tool in one step.
func enabledTools(cfg *config.Config) []string {
	names := defaultTools()
	if cfg.Capabilities.Write {
		names = append(names, string(toolExecute))
	}
	if cfg.Capabilities.ExplainAnalyze {
		names = append(names, string(toolExplain))
	}
	return names
}

// Only the derived tool set is registered, so unexposed tools cannot be called.
func Register(s *server.MCPServer, cfg *config.Config, st *store.Store) {
	// dangerous_write only matters once write has registered the execute tool.
	policy := sqlpolicy.Policy{
		DangerousWrite: cfg.Capabilities.Write && cfg.Capabilities.DangerousWrite,
		CrossDatabase:  cfg.Capabilities.CrossDatabase,
		Database:       st.Database,
	}
	for _, name := range enabledTools(cfg) {
		switch name {
		case toolListTables:
			s.AddTool(newListTablesTool(), newTypedToolHandler(listTables(st)))
		case toolDescribeTable:
			s.AddTool(newDescribeTableTool(), newTypedToolHandler(describeTable(st)))
		case toolSearchSchema:
			s.AddTool(newSearchSchemaTool(), newTypedToolHandler(searchSchema(st)))
		case toolSchemaContext:
			s.AddTool(newSchemaContextTool(), newTypedToolHandler(schemaContext(st)))
		case toolQuery:
			s.AddTool(newQueryTool(), newTypedToolHandler(query(st, cfg.Limits.MaxCellChars, cfg.Limits.MaxResultBytes, policy)))
		case toolExecute:
			s.AddTool(newExecuteTool(), newTypedToolHandler(execute(st, policy)))
		case toolExplain:
			s.AddTool(newExplainTool(), newTypedToolHandler(explain(st, policy)))
		}
	}
}

// newTypedToolHandler binds arguments exactly once. A failed binding supplies no SQL intent.
func newTypedToolHandler[T any](handler mcp.TypedToolHandlerFunc[T]) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args T
		if err := req.BindArguments(&args); err != nil {
			return invalidInput(ctx, "invalid_input", err), nil
		}
		return handler(ctx, req, args)
	}
}
