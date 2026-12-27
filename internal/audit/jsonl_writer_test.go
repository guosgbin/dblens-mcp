package audit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIdleRecorderLeavesNoFiles(t *testing.T) {
	dir := t.TempDir()
	var diag bytes.Buffer
	rec, err := NewRecorder(Options{Dir: dir, RetentionDays: 30}, &diag)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Close(); err != nil || diag.Len() != 0 {
		t.Fatalf("idle close: %v, diagnostics: %s", err, &diag)
	}
	entries, err := os.ReadDir(filepath.Dir(rec.run.path))
	if err != nil || len(entries) != 0 {
		t.Fatalf("idle recorder left files: %v, err=%v", entries, err)
	}
}

func TestWriterOpensOnlyForValidBatchAndRetries(t *testing.T) {
	r, err := newRun(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	w := newJSONLWriter(r)
	defer func() {
		if syncErr, closeErr := w.close(); syncErr != nil || closeErr != nil {
			t.Errorf("close: %v, %v", syncErr, closeErr)
		}
	}()
	if got := w.appendBatch([]event{{}}); got != (writeResult{invalid: 1}) {
		t.Fatalf("invalid batch: %+v", got)
	}
	if _, err := os.Stat(r.path); !os.IsNotExist(err) {
		t.Fatalf("unexpected run file before first valid batch: %v", err)
	}
	// A path occupied after startup must never be truncated or appended to.
	if err := os.WriteFile(r.path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	next := func() event {
		return r.begin("query", "test").completed(outcome{Error: "database_error"}, time.Now()).event()
	}
	if got := w.appendBatch([]event{next(), next()}); got != (writeResult{lost: 2, reason: "open_failed"}) {
		t.Fatalf("occupied path: %+v", got)
	}
	if raw, err := os.ReadFile(r.path); err != nil || string(raw) != "existing" {
		t.Fatalf("existing file changed: %q, %v", raw, err)
	}
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := w.appendBatch([]event{next()}); got != (writeResult{written: 1}) {
			t.Fatalf("append after recovery: %+v", got)
		}
	}
	got, err := ReadEvents(r.opts.Dir)
	if err != nil || got.Files != 1 || len(got.Events) != 2 || got.Events[0].Seq != 3 || got.Events[1].Seq != 4 {
		t.Fatalf("unexpected records after recovery: %+v, %v", got, err)
	}
}

func TestConcurrentFirstCallsShareOneRunFile(t *testing.T) {
	dir := t.TempDir()
	rec, err := NewRecorder(Options{Dir: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const calls = 2 * writeBatchSize
	var wg sync.WaitGroup
	for range calls {
		wg.Go(func() {
			rec.begin("list_tables", "test").finish(outcome{OK: true})
		})
	}
	wg.Wait()
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := ReadEvents(dir)
	if err != nil || got.Files != 1 || len(got.Events) != calls || rec.Stats().Written != calls {
		t.Fatalf("files=%d, events=%d, stats=%+v, err=%v", got.Files, len(got.Events), rec.Stats(), err)
	}
	seen := make(map[uint64]bool)
	for _, e := range got.Events {
		if e.RunID != rec.run.id || e.Seq == 0 || e.Seq > calls || seen[e.Seq] {
			t.Fatalf("unexpected run or sequence: %+v", e)
		}
		seen[e.Seq] = true
	}
}

func TestFullQueueDoesNotRetainResultOrDuplicate(t *testing.T) {
	var log bytes.Buffer
	r, err := newRun(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	// No consumer: a zero-capacity queue deterministically exercises the drop path.
	rec := &Recorder{run: r, queue: make(chan completion), diag: diagnostics{out: &log, warned: map[string]bool{}}}
	a := rec.begin("query", "demo")
	out := outcomeFrom("query", "SELECT", "read_only", `{"rows":[{"secret":"sensitive"}],"row_count":1,"truncated":false}`, false)
	a.finish(out)
	a.finish(out)
	if st := rec.Stats(); st.Lost != 1 || st.Received != 1 || !bytes.Contains(log.Bytes(), []byte("queue_full")) || bytes.Contains(log.Bytes(), []byte("secret")) {
		t.Fatal(st, log.String())
	}
}

func TestMalformedQuerySummaryIsNotARecordedFailure(t *testing.T) {
	var log bytes.Buffer
	rec, err := NewRecorder(Options{Dir: t.TempDir()}, &log)
	if err != nil {
		t.Fatal(err)
	}
	rec.begin("query", "demo").finish(outcomeFrom("query", "SELECT", "", `{"rows":["private"]}`, false))
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if st := rec.Stats(); st.Lost != 1 || st.Written != 0 || !bytes.Contains(log.Bytes(), []byte("invalid_event")) || bytes.Contains(log.Bytes(), []byte("private")) {
		t.Fatal(st, log.String())
	}
}

// Large SQL events must flush by byte threshold instead of accumulating in the
// batch buffer, while still producing one JSONL line per event.
func TestWriterFlushesLargeSQLEvents(t *testing.T) {
	r, err := newRun(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	w := newJSONLWriter(r)
	defer func() {
		if syncErr, closeErr := w.close(); syncErr != nil || closeErr != nil {
			t.Errorf("close: %v, %v", syncErr, closeErr)
		}
	}()
	// Four ~400 KiB events total ~1.6 MiB of encoded JSON, above maxBatchBytes.
	sql := "SELECT '" + strings.Repeat("a", 400<<10) + "'"
	events := make([]event, 0, 4)
	for range 4 {
		e := r.begin("query", "test").completed(outcome{Operation: "SELECT", SQLRisk: "read_only", OK: true, ResponseBytes: 10, Reasons: []string{}}, time.Now()).event()
		e.SQL = sql
		e.RecordSQL = true
		events = append(events, e)
	}
	if got := w.appendBatch(events); got != (writeResult{written: 4}) {
		t.Fatalf("appendBatch: %+v", got)
	}
	raw, err := os.ReadFile(r.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d", len(lines))
	}
	if w.buf.Len() > 1<<20 {
		t.Fatalf("batch buffer grew to %d bytes, above 1 MiB", w.buf.Len())
	}
	for i, line := range lines {
		var e event
		if err := json.Unmarshal(line, &e); err != nil || e.SQL != sql || e.RecordSQL != true {
			t.Errorf("line %d: %s (%v)", i+1, line, err)
		}
	}
}
