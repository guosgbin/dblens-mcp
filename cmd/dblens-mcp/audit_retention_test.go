package dblensmcp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

// A local log only needs to expire old files: keep active files, ignore
// unrelated entries, and never fail startup because cleanup had a problem.
func TestAuditRetentionProcesses(t *testing.T) {
	dir := physicalDir(t)
	root := filepath.Join(dir, "logs")
	old := time.Now().AddDate(0, 0, -40)
	dayDir := filepath.Join(root, time.Now().UTC().Format(time.DateOnly))
	if err := os.MkdirAll(dayDir, 0700); err != nil {
		t.Fatal(err)
	}

	oldFile := filepath.Join(dayDir, "dblens-mcp-old.jsonl")
	if err := os.WriteFile(oldFile, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldFile, old, old); err != nil {
		t.Fatal(err)
	}
	freshFile := filepath.Join(dayDir, "dblens-mcp-fresh.jsonl")
	if err := os.WriteFile(freshFile, []byte("fresh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(dayDir, "notes.txt")
	if err := os.WriteFile(unrelated, []byte("keep\n"), 0600); err != nil {
		t.Fatal(err)
	}

	rec, err := audit.NewRecorder(audit.Options{Dir: root, Source: "fixture", RetentionDays: 30}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(oldFile); !os.IsNotExist(err) {
		t.Fatalf("expired file still present: %v", err)
	}
	for _, path := range []string{freshFile, unrelated} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal("unexpected removal", path, err)
		}
	}
}
