package dblensmcp

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditViewerSubcommandBypassesConfig(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(t.TempDir(), "report.html")

	code := Run([]string{"audit-viewer", "-dir", dir, "-output", output, "-open=false"}, "test")
	if code != exitOK {
		t.Fatalf("audit-viewer returned %d, want %d", code, exitOK)
	}
	if _, err := os.Stat(output); err != nil {
		t.Fatal(err)
	}
}

// Run the real entry point in a child so the test harness doesn't share its streams.
func TestAuditViewerCLI(t *testing.T) {
	if os.Getenv("DBLENS_TEST_VIEWER_CLI") == "1" {
		os.Exit(Run(flag.Args(), "test"))
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.jsonl"), []byte("not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		args       []string
		code       int
		diagnostic string // Help or error instead of a generated report.
	}{
		{"without config", []string{"-version", "viewer-test-version"}, exitOK, ""},
		{"short help", []string{"-h"}, exitOK, "Usage of audit-viewer:"},
		{"long help", []string{"--help"}, exitOK, "Usage of audit-viewer:"},
		{"invalid flags", []string{"-max-events=invalid"}, exitUsage, "invalid value"},
		{"negative event limit", []string{"-max-events=-1"}, exitUsage, "audit_viewer_error: -max-events"},
		{"unexpected argument", []string{"abc", "-open=false"}, exitUsage, `audit_viewer_error: unexpected argument "abc"`},
		{"negative MB", []string{"-max-embed-mb=-1"}, exitUsage, "audit_viewer_error: -max-embed-mb"},
		{"fractional MB", []string{"-max-embed-mb=1.5"}, exitUsage, "invalid value"},
		{"MB conversion overflow", []string{"-max-embed-mb=8796093022208"}, exitUsage, "audit_viewer_error: -max-embed-mb"},
		{"removed byte flag", []string{"-max-embed-bytes=1"}, exitUsage, "flag provided but not defined"},
		{"generation failure", []string{"-dir", filepath.Join(dir, "missing")}, exitError, "audit_viewer_error: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "report.html")
			args := append([]string{"-test.run=^TestAuditViewerCLI$", "--", "audit-viewer", "-open=false", "-dir", dir, "-output", output}, tc.args...)
			cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
			cmd.Env = append(os.Environ(), "DBLENS_TEST_VIEWER_CLI=1")
			var diag bytes.Buffer
			cmd.Stderr = &diag
			out, err := cmd.Output()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
				t.Fatalf("want exit %d, got %v: %s", tc.code, err, &diag)
			}
			if tc.diagnostic != "" {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("expected no report, stat returned %v", err)
				}
				if len(out) != 0 || !strings.HasPrefix(diag.String(), tc.diagnostic) {
					t.Fatalf("stdout=%q stderr=%q", out, &diag)
				}
				return
			}
			want := fmt.Sprintf("audit_viewer: files=1 valid=0 bad=1 embedded=0 output=%s\n", output)
			if string(out) != output+"\n" || diag.String() != want {
				t.Fatalf("stdout=%q stderr=%q", out, &diag)
			}
			html, err := os.ReadFile(output)
			if err != nil || !bytes.Contains(html, []byte("viewer-test-version")) {
				t.Fatalf("missing report or version override: %v", err)
			}
		})
	}
}

func TestAuditViewerEmbedLimits(t *testing.T) {
	const event = `{"v":3,"timestamp":"2026-12-20T22:34:11.000Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`
	const fit = (1 << 20) / len(event)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), bytes.Repeat([]byte(event+"\n"), fit+1), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		limit string
		want  int
	}{
		{"-max-events=0", 0},
		{"-max-embed-mb=0", 0},
		{"-max-embed-mb=1", fit},
		{"-max-embed-mb=32", fit + 1},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "report.html")
			if code := Run([]string{"audit-viewer", "-dir", dir, "-output", output, "-open=false", tc.limit}, "test"); code != exitOK {
				t.Fatalf("audit-viewer returned %d", code)
			}
			html, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Count(html, []byte(event)); got != tc.want {
				t.Fatalf("embedded %d events, want %d", got, tc.want)
			}
			if !bytes.Contains(html, []byte(fmt.Sprintf(`"TotalEvents":%d,`, fit+1))) {
				t.Error("summary must include all events regardless of the detail cap")
			}
		})
	}
}

func TestAuditVersionCLI(t *testing.T) {
	for _, onlyOld := range []bool{true, false} {
		dir := t.TempDir()
		data, err := os.ReadFile("../../internal/audit/testdata/mixed.jsonl")
		if err != nil {
			t.Fatal(err)
		}
		if onlyOld {
			data = []byte("{\"v\":1}\nbad\n")
		}
		path := filepath.Join(dir, "report.html")
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "test.jsonl"), data, 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAuditViewerCLI$", "--", "audit-viewer", "-dir", dir, "-output", path, "-open=false")
		cmd.Env = append(os.Environ(), "DBLENS_TEST_VIEWER_CLI=1")
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		// mixed.jsonl holds one v1 and one v2 record; the only-old case holds just v1.
		guidance := diag.String()
		if !strings.Contains(guidance, "v1: 1") || !strings.Contains(guidance, "v0.2.0") ||
			strings.Contains(guidance, "v2: 1") != !onlyOld || strings.Contains(guidance, "v0.4.0") != !onlyOld {
			t.Errorf("missing version guidance: %s", guidance)
		}
		html, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if onlyOld {
			if cmd.ProcessState.ExitCode() != 1 || len(out) != 0 || string(html) != "keep" {
				t.Errorf("overwrote report or wrong exit: %v, %s", err, out)
			}
		} else if err != nil || string(out) != path+"\n" || !bytes.Contains(html, []byte("v1: 1")) {
			t.Errorf("mixed: %s %v", out, err)
		}
	}
}
