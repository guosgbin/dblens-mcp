package auditviewer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeViewerFixture(t *testing.T, dir string) {
	t.Helper()
	day := filepath.Join(dir, "2026-12-20")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"v":3,"timestamp":"2026-12-20T22:34:11.000Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
		`{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","rows":1,"duration_ms":2,"ok":true,"truncated":false,"response_bytes":88,"truncation_reasons":[],"truncated_cell_count":0}`,
		`not json`,
	}
	if err := os.WriteFile(filepath.Join(day, "dblens-mcp-test.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAuditViewerGeneratesReportWithDataAndCounts(t *testing.T) {
	dir := t.TempDir()
	writeViewerFixture(t, dir)
	output := filepath.Join(t.TempDir(), "report.html")

	result, err := Generate(Options{
		Dir:           dir,
		Output:        output,
		MaxEvents:     50000,
		MaxEmbedBytes: 32 << 20,
		Version:       "v0.1.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Path: output, Files: 1, ValidEvents: 2, BadLines: 1, EmbeddedEvents: 2}
	if result != want {
		t.Fatalf("result=%+v, want %+v", result, want)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	html := string(data)
	for _, want := range []string{
		"dblens-mcp Audit Log Viewer",
		"v0.1.0",
		`id="audit-data"`,
		`"TotalEvents":2`,
		`"BadLines":1`,
		`"TimeBuckets":[`,
		`"DurationBuckets":[`,
		`"ToolStats":[`,
		`"ErrorCounts":[]`,
		`"ClientCounts":[`,
		`"SourceCounts":[`,
		`"RunCounts":[`,
		`"sql_risk":"read_only"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("report missing %q", want)
		}
	}
}

func TestAuditViewerFileBadgeExcludesEmptyLogs(t *testing.T) {
	dir := t.TempDir()
	writeViewerFixture(t, dir)
	empty := filepath.Join(dir, "idle.jsonl")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Generate(Options{Dir: dir, MaxEvents: 0})
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 2 || result.ValidEvents != 2 || result.BadLines != 1 {
		t.Fatalf("unexpected scan totals: %+v", result)
	}
	data, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`>1 file</span>`, `title="Scanned files: 2&#10;Non-empty: 1&#10;Empty: 1"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("report missing %q", want)
		}
	}
	if info, err := os.Stat(empty); err != nil || info.Size() != 0 {
		t.Fatalf("viewer changed existing empty log: %v, %v", info, err)
	}
}

func TestGenerateOutputExtension(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"events.jsonl", "report", "report.html.txt", "report.htm"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Generate(Options{Dir: dir, Output: path}); err == nil || !strings.Contains(err.Error(), ".html") {
			t.Errorf("%s: expected .html extension error, got %v", name, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
			t.Fatalf("%s: original file not preserved", name)
		}
	}
	if _, err := Generate(Options{Dir: dir, Output: filepath.Join(dir, "report.HTML")}); err != nil {
		t.Fatal(err)
	}
}

func TestAuditViewerDefaultOutputDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	writeViewerFixture(t, dir)
	opts := Options{Dir: dir, MaxEvents: 10, MaxEmbedBytes: 1 << 20, Version: "dev"}

	first, err := Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Generate(opts)
	if err != nil {
		t.Fatal(err)
	}
	if first.Path == second.Path {
		t.Fatalf("expected distinct output paths, got %q", first.Path)
	}
	for _, path := range []string{first.Path, second.Path} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAuditViewerTimeBounds(t *testing.T) {
	for _, tc := range []struct {
		name        string
		maxEvents   int
		first, last string
		partial     bool
	}{
		{"empty", 10, "", "", false},
		{"full", 10, "2026-12-20T22:34:11.000Z", "2026-12-20T22:34:12.000Z", false},
		{"summary only", 0, "2026-12-20T22:34:11.000Z", "2026-12-20T22:34:12.000Z", true},
		{"capped", 1, "2026-12-20T22:34:11.000Z", "2026-12-20T22:34:12.000Z", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.first != "" {
				writeViewerFixture(t, dir)
			}
			result, err := Generate(Options{Dir: dir, MaxEvents: tc.maxEvents, MaxEmbedBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(result.Path)
			if err != nil {
				t.Fatal(err)
			}
			html := string(data)
			for _, want := range []string{`"EarliestEventAt":"` + tc.first + `"`, `"LatestEventAt":"` + tc.last + `"`} {
				if !strings.Contains(html, want) {
					t.Errorf("report missing %s", want)
				}
			}
			if strings.Contains(html, "Partial details:") != tc.partial || tc.partial && !strings.Contains(html, fmt.Sprintf("%d of 2 events embedded", tc.maxEvents)) {
				t.Error("incorrect partial-details notice")
			}
		})
	}
}

func TestSelectEmbeddedRespectsEventCap(t *testing.T) {
	events := statsEvents()
	got, bytes := selectEmbedded(events, 2, 1<<20)
	if len(got) != 2 || got[0].Timestamp != events[1].Timestamp || bytes == 0 {
		t.Fatalf("unexpected selection: %+v bytes=%d", got, bytes)
	}
}

func TestSelectEmbeddedRespectsByteCap(t *testing.T) {
	events := statsEvents()
	got, bytes := selectEmbedded(events, 100, 1)
	if len(got) != 0 || bytes != 0 {
		t.Fatalf("expected empty selection, got %+v bytes=%d", got, bytes)
	}
}

func TestVersionDiagnosticsBeforeOutput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "events.jsonl")
	mixed, err := os.ReadFile("../audit/testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{Dir: dir, Output: filepath.Join(dir, "nested", "report.html")}
	if err := os.WriteFile(file, []byte("bad\n{\"v\":10}\n{\"v\":1,\"data\":\"SECRET\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(opts); !errors.Is(err, ErrIncompatibleVersion) || !strings.Contains(err.Error(), "v1: 1, v10: 1") || !strings.Contains(err.Error(), "v0.2.0") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("unexpected version error: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(opts.Output)); !os.IsNotExist(err) {
		t.Error("created output directory")
	}
	// Logs written by v0.4.0 alone are refused the same way, with their own guidance.
	if err := os.WriteFile(file, []byte("{\"v\":2,\"data\":\"SECRET\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Generate(opts); !errors.Is(err, ErrIncompatibleVersion) || !strings.Contains(err.Error(), "v2: 1") ||
		!strings.Contains(err.Error(), "v0.4.0") || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("unexpected version error: %v", err)
	}
	if err := os.WriteFile(file, mixed, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(opts)
	if err != nil || got.ValidEvents != 4 || got.EmbeddedEvents != 0 || got.BadLines != 0 {
		t.Fatal(got, err)
	}
	html, err := os.ReadFile(opts.Output)
	if err != nil || !strings.Contains(string(html), "v0.2.0") || !strings.Contains(string(html), "v0.4.0") ||
		!strings.Contains(string(html), `id="version-warning"`) {
		t.Error("missing warning", err)
	}
}

// The notice names the program version whose viewer can open each older format.
func TestVersionWarningNamesMatchingViewers(t *testing.T) {
	cases := []struct {
		skipped map[int]int
		want    string
	}{
		{map[int]int{10: 1, 2: 3, 1: 2}, "Only audit events with format v3 are counted and shown. 6 records with another format version were skipped (not counted as bad lines, and left unchanged in the JSONL files): v1: 2, v2: 3, v10: 1. To view v1 records, use the v0.2.0 Viewer or an existing HTML report. To view v2 records, use the v0.4.0 Viewer or an existing HTML report. For other versions, use a matching Viewer."},
		{map[int]int{2: 1}, "Only audit events with format v3 are counted and shown. 1 record with another format version was skipped (not counted as a bad line, and left unchanged in the JSONL file): v2: 1. To view v2 records, use the v0.4.0 Viewer or an existing HTML report."},
		{map[int]int{1: 1}, "Only audit events with format v3 are counted and shown. 1 record with another format version was skipped (not counted as a bad line, and left unchanged in the JSONL file): v1: 1. To view v1 records, use the v0.2.0 Viewer or an existing HTML report."},
	}
	for _, tc := range cases {
		if got := versionWarning(tc.skipped); got != tc.want {
			t.Errorf("versionWarning(%v) = %q, want %q", tc.skipped, got, tc.want)
		}
	}
}

func TestQuerySummaryIndependentOfDetails(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile("../audit/testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "test.jsonl"), append([]byte("bad\n"), data...), 0600); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{0, 2, 4} {
		result, err := Generate(Options{Dir: dir, MaxEvents: limit, MaxEmbedBytes: 1 << 20})
		if err != nil || result.ValidEvents != 4 || result.EmbeddedEvents != limit || result.BadLines != 1 {
			t.Fatal(result, err)
		}
		raw, err := os.ReadFile(result.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"queries":2`, `"responseBytes":4096`, `"truncatedQueries":1`, `"EarliestEventAt":"2026-12-21T06:00:01.000Z"`, `"LatestEventAt":"2026-12-21T06:00:05.000Z"`} {
			if !strings.Contains(string(raw), want) {
				t.Errorf("missing %s with limit %d", want, limit)
			}
		}
	}
}
