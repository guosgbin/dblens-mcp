package auditviewer

import (
	"bufio"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditViewerHandles100MB(t *testing.T) {
	if testing.Short() || os.Getenv("DBLENS_RUN_PERF") == "" {
		t.Skip("set DBLENS_RUN_PERF=1 to run the 100MB generation test")
	}

	dir := t.TempDir()
	day := filepath.Join(dir, "2026-12-20")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(day, "dblens-mcp-large.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(f)
	line := `{"v":1,"timestamp":"2026-12-20T22:00:00.000Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":1,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","rows":1,"duration_ms":2,"ok":true,"truncated":false}` + "\n"
	for written := 0; written < 100<<20; written += len(line) {
		if _, err := w.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	result, err := Generate(Options{
		Dir:           dir,
		MaxEvents:     50000,
		MaxEmbedBytes: 32 << 20,
		Version:       "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.EmbeddedEvents != 50000 || result.ValidEvents <= result.EmbeddedEvents {
		t.Fatalf("expected capped details, got %+v", result)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("report generation took %s, want <=30s", elapsed)
	}
}
