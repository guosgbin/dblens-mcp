// Package mcpserver owns the MCP stdio service: SDK transport wiring and the audit middleware.
package mcpserver

import (
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/guosgbin/dblens-mcp/internal/tools"
	"github.com/mark3labs/mcp-go/server"
)

// NewServer assembles the SDK server, registers the tools and installs the
// audit middleware. A nil rec disables auditing (tests and benchmarks).
func NewServer(cfg *config.Config, store *store.Store, version string, rec *audit.Recorder) *server.MCPServer {
	s := server.NewMCPServer("dblens-mcp", version)
	s.Use(auditMiddleware(rec))
	tools.Register(s, cfg, store)
	return s
}
