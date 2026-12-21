// Command dblens-mcp is the core package: it assembles the sub-packages and owns the process lifecycle.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/server"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/guosgbin/dblens-mcp/internal/tunnel"
	"github.com/mark3labs/mcp-go/server"
)

// version is set at build time by GoReleaser via -ldflags.
var version = "v0.2.0"

// Exit codes follow the CLI convention: 0 success, 1 runtime failure, 2 bad arguments or config.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// Keep the flag default and the launch-time validation in sync.
const defaultTransport = "stdio"

// errUsage signals invalid launch arguments; the details are already on stderr.
var errUsage = errors.New("invalid arguments")

func main() {
	// A disconnected stdout must return EPIPE, not kill us before audit drain.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:]))
}

func parseArgs(args []string) (string, error) {
	flags := flag.NewFlagSet("dblens-mcp", flag.ContinueOnError)
	// MCP clients pass these flags when starting the server process.
	configPath := flags.String("config", "", "Path to the user config file (required)")
	transport := flags.String("transport", defaultTransport, "Transport mode; v1 only supports stdio")
	if err := flags.Parse(args); err != nil {
		return "", err
	}
	// Fail fast on invalid launch arguments, before touching stdout.
	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "config_error: --config is required")
		return "", errUsage
	}
	if *transport != defaultTransport {
		fmt.Fprintln(os.Stderr, "config_error: v1 only supports --transport stdio")
		return "", errUsage
	}
	return *configPath, nil
}

func newRecorder(cfg *config.Config) (*audit.Recorder, error) {
	return audit.NewRecorder(audit.Options{
		Dir:           cfg.Audit.Dir,
		Source:        cfg.Source.Name,
		RetentionDays: cfg.Audit.RetentionDays,
	}, os.Stderr)
}

func serve(ctx context.Context, cfg *config.Config, st *store.Store, rec *audit.Recorder) error {
	srv := mcpserver.NewServer(cfg, st, version, rec)
	ss := server.NewStdioServer(srv)
	return ss.Listen(ctx, os.Stdin, os.Stdout)
}

func run(args []string) int {
	if len(args) > 0 && args[0] == "audit-viewer" {
		return runAuditViewer(args[1:])
	}

	configPath, err := parseArgs(args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		return exitUsage
	}

	// The user-owned config is loaded once; changes take effect after a reconnect.
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config_error: %q: %s\n", configPath, err)
		return exitUsage
	}

	rec, err := newRecorder(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "audit_error: %q: %s\n", cfg.Audit.Dir, err)
		return exitError
	}
	// Drained last, even on later initialization failure. Close reports sync
	// and close failures through bounded diagnostics, not protocol responses.
	defer rec.Close()

	// A nil dialer means a direct TCP connection to MySQL.
	var dial store.DialFunc
	// One SSH client is shared by the whole connection pool.
	if cfg.Source.SSH != nil {
		client, err := tunnel.Connect(cfg.Source.SSH)
		if err != nil {
			fmt.Fprintln(os.Stderr, "connection_error: SSH tunnel setup failed")
			return exitError
		}
		// LIFO defers close the pool before the tunnel it depends on.
		defer client.Close()
		dial = tunnel.DialFunc(client)
	}

	st, err := store.Open(cfg, dial)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config_error: check MySQL DSN and connection settings")
		return exitUsage
	}
	defer st.Close()

	// stdout carries MCP messages only; diagnostics go to stderr.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, st, rec); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "server_error: stdio listener failed")
		return exitError
	}
	return exitOK
}
