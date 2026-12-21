package audit

import (
	"os"
	"path/filepath"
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
	writeAuditFixture(t, dir, `{"v":1,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`)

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
		`{"v":1,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"9619a1de-5f3a-4102-8dd7-bc689964d033","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
		`{"v":1,"timestamp":"2026-12-20T22:34:13.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true,"extra":"bad"}`,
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
	writeAuditFixture(t, dir, `{"v":1,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":false,"error":"database_error"}`)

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
		`{"v":1,"timestamp":"2026-12-20T22:34:12.000Z","run_id":"`+validRunID+`","seq":2,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
		`{"v":1,"timestamp":"2026-12-20T22:34:11.000Z","run_id":"`+validRunID+`","seq":1,"client":"demo","source":"mysql-dev","tool":"list_tables","rows":2,"duration_ms":1,"ok":true}`,
	)

	got, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Events) != 2 || got.Events[0].Seq != 1 || got.Events[1].Seq != 2 {
		t.Fatalf("unexpected order: %+v", got.Events)
	}
}
