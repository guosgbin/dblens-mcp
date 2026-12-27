package audit

import (
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

func callRequest(tool string, args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: args}}
}

// BeginToolCall snapshots the caller's SQL onto the ticket and the resulting
// event carries the verbatim text plus the opt-in marker.
func TestBeginToolCallSnapshotsSQL(t *testing.T) {
	rec, err := NewRecorder(Options{Dir: t.TempDir(), RecordSQL: true}, discard{})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	const sql = "SELECT 'a\nb' FROM t WHERE status = 'paid'"
	cases := []struct {
		name, tool string
		args       map[string]any
		wantSQL    string
		wantMarker bool
	}{
		{"query with SQL", "query", map[string]any{"sql": sql}, sql, true},
		{"execute with SQL", "execute", map[string]any{"sql": "DELETE FROM t"}, "DELETE FROM t", true},
		{"explain with inner SQL", "explain", map[string]any{"sql": "SELECT 1"}, "SELECT 1", true},
		{"query with empty SQL", "query", map[string]any{"sql": ""}, "", true},
		{"query with non-text SQL", "query", map[string]any{"sql": 42}, "", true},
		{"query without SQL", "query", map[string]any{}, "", true},
		{"metadata tool", "describe_table", map[string]any{"table": "t"}, "", false},
	}
	for _, tc := range cases {
		call := BeginToolCall(rec, t.Context(), callRequest(tc.tool, tc.args))
		if call.attempt == nil {
			t.Fatalf("%s: nil attempt", tc.name)
		}
		e := call.attempt.ticket.completed(outcome{}, time.Now()).event()
		call.FailPanic() // release the producer so Recorder.Close can drain
		if e.SQL != tc.wantSQL || e.RecordSQL != tc.wantMarker {
			t.Errorf("%s: sql=%q record_sql=%v, want %q %v", tc.name, e.SQL, e.RecordSQL, tc.wantSQL, tc.wantMarker)
		}
	}
}

// A panicking call still keeps the SQL snapshot on its audit event.
func TestFailPanicKeepsSQLSnapshot(t *testing.T) {
	rec, err := NewRecorder(Options{Dir: t.TempDir(), RecordSQL: true}, discard{})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	const sql = "SELECT * FROM t"
	call := BeginToolCall(rec, t.Context(), callRequest("query", map[string]any{"sql": sql}))
	call.FailPanic()
	rec.Close()
	got, err := ReadEvents(rec.run.opts.Dir)
	if err != nil || len(got.Events) != 1 || got.Events[0].SQL != sql || got.Events[0].Error != "internal_error" {
		t.Fatalf("panic event: %+v, %v", got.Events, err)
	}
}

// A SQL text longer than the input limit records only the marker, never the text.
func TestBeginToolCallBoundsSQLSize(t *testing.T) {
	rec, err := NewRecorder(Options{Dir: t.TempDir(), RecordSQL: true}, discard{})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	sql := "SELECT '" + strings.Repeat("a", 1<<20) + "'"
	call := BeginToolCall(rec, t.Context(), callRequest("query", map[string]any{"sql": sql}))
	e := call.attempt.ticket.completed(outcome{}, time.Now()).event()
	call.FailPanic()
	if e.SQL != "" || !e.RecordSQL {
		t.Errorf("over-limit SQL: sql=%q marker=%v, want empty sql with marker", e.SQL, e.RecordSQL)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
