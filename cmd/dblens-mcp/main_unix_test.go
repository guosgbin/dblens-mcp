//go:build darwin || linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/server"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/server"
	"golang.org/x/sys/unix"
)

// Limit only the test child: writes to regular files fail, pipes still work.
func TestAuditShutdownWriteFailure(t *testing.T) {
	if dir := os.Getenv("MYSQL_MCP_TEST_LIMIT"); dir != "" {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectExec("UPDATE").WillReturnResult(sqlmock.NewResult(0, 7))
		rec, err := audit.NewRecorder(audit.Options{Dir: dir, Source: "fixture"}, os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		signal.Ignore(unix.SIGXFSZ)
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{}); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{}
		cfg.Capabilities.Write = true
		s := mcpserver.NewServer(cfg, &store.Store{DB: db, Timeout: time.Second}, "test", rec)
		if err := server.NewStdioServer(s).Listen(t.Context(), os.Stdin, os.Stdout); err != nil {
			t.Fatal(err)
		}
		rec.Close()
		if mock.ExpectationsWereMet() != nil || rec.Stats().Lost != 1 {
			t.Fatal(rec.Stats())
		}
		os.Exit(0)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAuditShutdownWriteFailure$")
	cmd.Env = append(os.Environ(), "MYSQL_MCP_TEST_LIMIT="+physicalDir(t)+"/logs")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	in.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"execute","arguments":{"sql":"UPDATE t SET n=1"}}}` + "\n"))
	var response struct {
		Result struct{ Content []struct{ Text string } }
	}
	decodeErr := json.NewDecoder(out).Decode(&response)
	in.Close()
	err = cmd.Wait()
	if err != nil || decodeErr != nil || len(response.Result.Content) != 1 || !strings.Contains(response.Result.Content[0].Text, `"rows_affected":7`) || !strings.Contains(diag.String(), "write_failed") {
		t.Fatal(err, decodeErr, response, diag.String())
	}
}

// A process exit would release a leaked lock too. Probe before this test
// process exits so the assertion specifically exercises run's defers.
func TestAuditShutdownReleasesAfterStoreError(t *testing.T) {
	dir := physicalDir(t)
	path := filepath.Join(dir, "bad-store.toml")
	if err := os.WriteFile(path, []byte("[source]\ndsn='bad-dsn'\n[audit]\ndir='logs'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"--config", path}); code != 2 {
		t.Fatalf("exit %d", code)
	}
	f, err := os.Open(onlyLog(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal("run leaked audit lock", err)
	}
}

func TestAuditShutdownBrokenPipe(t *testing.T) {
	dir := physicalDir(t)
	cmd := child(t, dir, demoConfig)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	// The SDK logs the broken-pipe write error and exits 0 after EOF; the
	// audit record is still drained to disk before exit.
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 1"}}}` + "\n")
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Run(); err != nil {
		t.Fatalf("shutdown: %v %s", err, &diag)
	}
	if !strings.Contains(diag.String(), "broken pipe") {
		t.Fatalf("expected a broken-pipe diagnostic: %s", diag.String())
	}
	raw, err := os.ReadFile(onlyLog(t, dir))
	if err != nil || !strings.Contains(string(raw), `"tool":"query"`) || strings.Contains(string(raw), "SELECT 1") {
		t.Fatal(err, string(raw))
	}
}
