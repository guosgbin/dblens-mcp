package dblensmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAuditChild(t *testing.T) {
	path := os.Getenv("DBLENS_MCP_TEST_CONFIG")
	if path == "" {
		return
	}
	os.Exit(Run([]string{"--config", path}, "test"))
}

func TestLibraryEntryPoint(t *testing.T) {
	if code := Run([]string{"--help"}, "test"); code != exitOK {
		t.Fatalf("Run --help = %d, want %d", code, exitOK)
	}
}

func child(t *testing.T, dir, text string) *exec.Cmd {
	t.Helper()
	f, err := os.CreateTemp(dir, "config-*.toml")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAuditChild$")
	cmd.Env = append(os.Environ(), "DBLENS_MCP_TEST_CONFIG="+path)
	return cmd
}

func physicalDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func onlyLog(t *testing.T, dir string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "logs", "*", "*.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	return paths[0]
}

func assertNoAuditFiles(t *testing.T, dir string) {
	t.Helper()
	// Check for leftover startup probes as well as JSONL files.
	paths, err := filepath.Glob(filepath.Join(dir, "logs", "*", "*"))
	if err != nil || len(paths) != 0 {
		t.Fatalf("unexpected audit files: %v, err=%v", paths, err)
	}
}

const demoConfig = "[source]\nhost='127.0.0.1'\nport=1\ndatabase='unused'\n[audit]\ndir='logs'\n"

func TestAuditShutdown(t *testing.T) {
	for _, tc := range []struct {
		name, text, reason string
		code               int
	}{
		{"invalid", demoConfig + "retention_days=-1\n", "config_error", 2},
		{"unsafe", demoConfig, "logs", 1},
		{"later-store-failure", "[source]\ndsn='missing-slash'\n[audit]\ndir='logs'\n", "config_error", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := physicalDir(t)
			if tc.name == "unsafe" {
				if err := os.WriteFile(filepath.Join(dir, "logs"), []byte("untouched"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := child(t, dir, tc.text)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			out, err := cmd.Output()
			if err == nil || cmd.ProcessState.ExitCode() != tc.code || len(out) != 0 || !strings.Contains(diag.String(), tc.reason) {
				t.Fatalf("%v: stdout %s stderr %s", err, out, &diag)
			}
			if tc.name == "later-store-failure" {
				assertNoAuditFiles(t, dir)
			}
		})
	}
	modes := []string{"EOF"}
	if runtime.GOOS != "windows" {
		modes = append(modes, "signal")
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			dir := physicalDir(t)
			cmd := child(t, dir, demoConfig)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			rd := bufio.NewReader(out)
			// query is registered, so every call runs and fails with a
			// connection error — 20 audited execution records to drain.
			for i := 1; i <= 20; i++ {
				fmt.Fprintf(in, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 1"}}}`+"\n", i)
				b, err := rd.ReadBytes('\n')
				if err != nil || !json.Valid(b) || !bytes.Contains(b, []byte(`"isError":true`)) {
					t.Fatal(err, string(b))
				}
			}
			if mode == "signal" {
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			} else {
				in.Close()
			}
			if err := cmd.Wait(); err != nil || diag.Len() != 0 {
				t.Fatalf("%v %s", err, &diag)
			}
			raw, err := os.ReadFile(onlyLog(t, dir))
			if err != nil || bytes.Count(raw, []byte(`"error":"database_error"`)) != 20 {
				t.Fatal(err, string(raw))
			}
		})
	}
}

func TestAuditRedactionStartup(t *testing.T) {
	for _, tc := range []struct{ text, reason string }{
		{"[source]\ndsn='user:SENSITIVE_PASSWORD@tcp(localhost)/db?timeout=SENSITIVE_TIMEOUT'\n[audit]\ndir='logs'\n", "DSN"},
		{demoConfig + "[limits]\nquery_timeout='SENSITIVE_TIMEOUT'\n", "limits.query_timeout"},
		{demoConfig + "retention_days=-1\n", "audit.retention_days"},
		{strings.Replace(demoConfig, "'logs'", "'../SENSITIVE_DIR'", 1), "audit.dir"},
		{demoConfig + "SENSITIVE_TYPO='SENSITIVE_VALUE'\n", "TOML"},
	} {
		dir := physicalDir(t)
		cmd := child(t, dir, tc.text)
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState.ExitCode() != 2 || len(out) != 0 || strings.Contains(diag.String(), "SENSITIVE_") || !strings.Contains(diag.String(), "config_error") || !strings.Contains(diag.String(), tc.reason) {
			t.Errorf("want %s without raw values: %v %s %s", tc.reason, err, out, &diag)
		}
	}
}

func TestResultLimitStartupError(t *testing.T) {
	for _, tc := range []struct{ key, value, reason string }{
		{"max_cell_chars", "-1", "limits.max_cell_chars"},
		{"max_result_bytes", "0", "limits.max_result_bytes"},
		{"max_cell_chars", "'SECRET'", "TOML"},
		{"max_result_bytes", "'SECRET'", "TOML"},
	} {
		cmd := child(t, physicalDir(t), demoConfig+"[limits]\n"+tc.key+"="+tc.value+"\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || cmd.ProcessState.ExitCode() != 2 || len(out) != 0 || !strings.Contains(stderr.String(), tc.reason) || strings.Contains(stderr.String(), "SECRET") {
			t.Errorf("%s=%s: %s %s, %v", tc.key, tc.value, out, stderr.String(), err)
		}
	}
}
