package tools

import (
	"context"

	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// defaultTools returns the read-only tool core, which is always enabled; the
// write and explain_analyze switches add their tools on top of it.
func defaultTools() []string {
	return []string{string(toolListTables), string(toolDescribeTable), string(toolQuery)}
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
	for _, name := range enabledTools(cfg) {
		switch name {
		case toolListTables:
			s.AddTool(mcp.NewTool(string(toolListTables),
				mcp.WithDescription("List table names in the configured database; supports keyset pagination"),
				mcp.WithInputSchema[listTablesReq](),
			), newTypedToolHandler(listTables(st)))
		case toolDescribeTable:
			s.AddTool(mcp.NewTool(string(toolDescribeTable),
				mcp.WithDescription("Show columns and indexes for the specified table"),
				mcp.WithInputSchema[describeTableReq](),
			), newTypedToolHandler(describeTable(st)))
		case toolQuery:
			s.AddTool(mcp.NewTool(string(toolQuery),
				mcp.WithDescription("Run a read-only SQL query"),
				mcp.WithInputSchema[queryReq](),
			), newTypedToolHandler(query(st)))
		case toolExecute:
			s.AddTool(mcp.NewTool(string(toolExecute),
				mcp.WithDescription("Run write SQL; available only when writes are enabled in the user config"),
				mcp.WithInputSchema[executeReq](),
			), newTypedToolHandler(execute(st)))
		case toolExplain:
			s.AddTool(mcp.NewTool(string(toolExplain),
				mcp.WithDescription("Run EXPLAIN ANALYZE on a read-only SQL query; the query is actually executed"),
				mcp.WithInputSchema[explainReq](),
			), newTypedToolHandler(explain(st)))
		}
	}
}

// RegisteredTools takes a copy at listener startup, without retaining handlers or a config.
func RegisteredTools(s *server.MCPServer) map[string]bool {
	names := make(map[string]bool)
	for name := range s.ListTools() {
		names[name] = true
	}
	return names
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
