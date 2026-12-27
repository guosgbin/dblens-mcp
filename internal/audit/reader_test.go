package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validRunID = "9619a1de-5f3a-7fef-8dd7-bc689964d033"

func writeAuditFixture(t *testing.T, dir string, lines ...string) {
	t.Helper()
	day := filepath.Join(dir, "2026-12-20")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	data := ""
	for _, line := range lines {
		data += line + "\n"
	}
	if err := os.WriteFile(filepath.Join(day, "dblens-mcp-test.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadEventsParsesValidEvent(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Files != 1 || got.BadLines != 0 || len(got.Events) != 1 {
		t.Fatalf("unexpected result: %+v", got)
	}
	if got.Events[0].Tool != "list_tables" || got.Events[0].Rows != 2 {
		t.Fatalf("unexpected event: %+v", got.Events[0])
	}
}

// A not_found rejection is an ordinary failure record for the viewer, not a bad line.
func TestReadEventsKeepsNotFoundFailure(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"describe_table","rows":0,"duration_ms":1,"ok":false,"error":"not_found"}`)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.BadLines != 0 || len(got.Events) != 1 || got.Events[0].Error != "not_found" {
		t.Fatalf("unexpected result: %+v", got.Events)
	}
}

func TestReadEventsDistinguishesEmptyAndMalformedFiles(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"empty.jsonl": "", "blank.jsonl": "\n", "bad.jsonl": "not JSON", "ignored.txt": "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadEvents(dir)
	if err != nil || got.Files != 3 || got.EmptyFiles != 1 || got.BadLines != 2 || len(got.Events) != 0 {
		t.Fatalf("unexpected scan: %+v, %v", got, err)
	}
}

func TestReadEventsCountsBadLines(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir,
		`{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"9619a1de-5f3a-4102-8dd7-bc689964d033","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
		`{"v":3,"timestamp":"2026-12-20T22:34:13.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true,"extra":"bad"}`,
		`not json`,
	)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.BadLines != 3 || len(got.Events) != 0 {
		t.Fatalf("expected all lines rejected, got %+v", got)
	}
}

func TestReadEventsRejectsConditionalViolation(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":false,"error":"database_error"}`)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.BadLines != 1 || len(got.Events) != 0 {
		t.Fatalf("expected failed call with rows rejected, got %+v", got)
	}
}

func TestReadEventsOrdersByTimestampThenSeq(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir,
		`{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
		`{"v":3,"timestamp":"2026-12-20T22:34:11.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
	)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Events) != 2 || got.Events[0].Seq != 1 || got.Events[1].Seq != 2 {
		t.Fatalf("unexpected order: %+v", got.Events)
	}
}

// A version 3 event carries the risk level of the statement it records.
func TestReadEventsParsesSQLRisk(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"execute","operation":"DROP","sql_risk":"dangerous","rows":0,"duration_ms":1,"ok":false,"error":"dangerous_write_rejected"}`)

	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 0 || len(got.Events) != 1 {
		t.Fatalf("unexpected result: %+v, %v", got, err)
	}
	if e := got.Events[0]; e.SQLRisk != "dangerous" || e.Error != "dangerous_write_rejected" {
		t.Fatalf("unexpected event: %+v", e)
	}
}

// Version 2 records stay on disk as they are: the reader skips and counts them.
func TestReadEventsSkipsVersionTwo(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":2,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`)

	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 0 || len(got.Events) != 0 || got.SkippedVersions[2] != 1 {
		t.Fatalf("unexpected result: %+v, %v", got, err)
	}
}

// A risk level that breaks its rules makes the record invalid.
func TestReadEventsRejectsMisplacedSQLRisk(t *testing.T) {
	const query = `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"` + validRunID + `","seq":1,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","rows":1,"duration_ms":1,"ok":true,"truncated":false,"response_bytes":10,"truncation_reasons":[],"truncated_cell_count":0}`
	const listing = `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"` + validRunID + `","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`
	dir := t.TempDir()
	writeAuditFixture(t, dir,
		strings.Replace(query, `"operation":"SELECT",`, `"operation":"SELECT","sql_risk":"extreme",`, 1),
		query, // a successful query without its risk level
		strings.Replace(listing, `"ok":true}`, `"ok":true,"sql_risk":"read_only"}`, 1),
	)

	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 3 || len(got.Events) != 0 {
		t.Fatalf("expected all lines rejected, got %+v, %v", got, err)
	}
}

func TestReadMixedVersions(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile("testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	valid := lines[0]
	bad := []string{`{}`, `{"v":0}`, `{"v":null}`, `{"v":"1"}`, `{"v":1} {}`, `not-json`, strings.Repeat("x", readerMaxLineBytes+32), strings.Replace(valid, `"truncated_cell_count":0`, `"truncated_cell_count":null`, 1), strings.Replace(valid, `,"truncated_cell_count":0`, "", 1), strings.Replace(valid, `"ok":true`, `"ok":true,"unexpected":0`, 1), strings.Replace(valid, `"rows":1,`, "", 1), strings.Replace(valid, `"tool":"query"`, `"tool":"<unsafe>"`, 1)}
	input := append(bad, `{"v":7,"unknown":"SECRET"}`)
	input = append(input, lines...)
	if err := os.WriteFile(filepath.Join(dir, "test.jsonl"), []byte(strings.Join(input, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != len(bad) || got.SkippedVersions[1] != 1 || got.SkippedVersions[2] != 1 || got.SkippedVersions[7] != 1 || len(got.Events) != 4 || got.Events[0].Seq != 1 || got.Events[3].Seq != 5 {
		t.Fatalf("mixed: %+v, %v", got, err)
	}
	b, err := json.Marshal(got.Events[0])
	if err != nil || !strings.Contains(string(b), `"truncation_reasons":[]`) || !strings.Contains(string(b), `"truncated_cell_count":0`) {
		t.Fatal(string(b), err)
	}
}

// The expanded v3 allowlist accepts sql and record_sql and projects them.
func TestReadEventsProjectsRecordSQL(t *testing.T) {
	dir := t.TempDir()
	writeAuditFixture(t, dir, `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","sql":"SELECT 'a\nb' FROM t","record_sql":true,"rows":1,"duration_ms":1,"ok":true,"truncated":false,"response_bytes":10,"truncation_reasons":[],"truncated_cell_count":0}`)

	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 0 || len(got.Events) != 1 {
		t.Fatalf("unexpected result: %+v, %v", got, err)
	}
	if e := got.Events[0]; e.SQL != "SELECT 'a\nb' FROM t" || !e.RecordSQL {
		t.Fatalf("unexpected event: %+v", e)
	}
}

// The reader's line buffer must fit a 1 MiB SQL string with JSON escaping.
func TestReadEventsReadsLargeSQLLine(t *testing.T) {
	dir := t.TempDir()
	sql := "SELECT '" + strings.Repeat("a<", (1<<19)-5) + "'"
	line := `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"` + validRunID + `","seq":1,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","record_sql":true,"rows":1,"duration_ms":1,"ok":true,"truncated":false,"response_bytes":10,"truncation_reasons":[],"truncated_cell_count":0,"sql":` + mustJSONString(t, sql) + `}`
	writeAuditFixture(t, dir, line)

	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 0 || len(got.Events) != 1 || got.Events[0].SQL != sql {
		t.Fatalf("large SQL line: bad=%d events=%d err=%v", got.BadLines, len(got.Events), err)
	}
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The two new fields are optional, but null and unknown fields still count as bad lines.
func TestReadEventsRejectsBadRecordSQLFields(t *testing.T) {
	dir := t.TempDir()
	const base = `{"v":3,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"` + validRunID + `","seq":1,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","rows":1,"duration_ms":1,"ok":true,"truncated":false,"response_bytes":10,"truncation_reasons":[],"truncated_cell_count":0`
	writeAuditFixture(t, dir,
		base+`,"sql":null}`,
		base+`,"record_sql":null}`,
		base+`,"sql":"SELECT 1"}`,
		base+`,"unknown":1}`,
		base+`}`,
	)
	got, err := ReadEvents(dir)
	if err != nil || got.BadLines != 4 || len(got.Events) != 1 {
		t.Fatalf("unexpected result: %+v, %v", got, err)
	}
}
