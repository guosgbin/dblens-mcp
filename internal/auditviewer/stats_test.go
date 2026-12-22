package auditviewer

import (
	"testing"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

func statsEvents() []audit.Event {
	return []audit.Event{
		{Timestamp: "2026-12-20T22:00:00.000Z", RunID: "a", Tool: "query", Rows: 1, DurationMS: 10, OK: true},
		{Timestamp: "2026-12-20T22:01:00.000Z", RunID: "a", Tool: "query", Rows: 0, DurationMS: 20, OK: false, Error: "database_error"},
		{Timestamp: "2026-12-20T22:02:00.000Z", RunID: "b", Tool: "list_tables", Rows: 2, DurationMS: 100, OK: true},
	}
}

func TestBuildSummary(t *testing.T) {
	got := buildSummary(statsEvents())
	if got.Total != 3 || got.Errors != 1 {
		t.Fatalf("unexpected totals: %+v", got)
	}
	if len(got.TimeBuckets) != 8 || len(got.DurationCounts) != 4 {
		t.Fatalf("unexpected buckets: %+v", got)
	}
	if len(got.ToolStats) != 2 || got.ToolStats[0].Tool != "query" || got.ToolStats[0].Calls != 2 {
		t.Fatalf("unexpected tool stats: %+v", got.ToolStats)
	}
	if len(got.ErrorCounts) != 1 || got.ErrorCounts[0].Label != "database_error" {
		t.Fatalf("unexpected error counts: %+v", got.ErrorCounts)
	}
}

func TestTimeBucketsStayWithinReportBounds(t *testing.T) {
	events := statsEvents()
	for _, last := range []string{"2026-12-20T22:00:00.000Z", "2026-12-20T22:00:00.005Z", "2026-12-20T22:04:00.123Z"} {
		events[1].Timestamp = last
		buckets := buildTimeBuckets(events[:2])
		if len(buckets) == 0 || buckets[0].Start != events[0].Timestamp || buckets[len(buckets)-1].End != last {
			t.Fatalf("unexpected bounds for %s: %+v", last, buckets)
		}
		if buckets[0].Count == 0 || buckets[len(buckets)-1].Count == 0 {
			t.Fatalf("missing endpoint event: %+v", buckets)
		}
	}
}

func TestSummaryMetrics(t *testing.T) {
	events := statsEvents()
	for _, tc := range []struct {
		name           string
		events         []audit.Event
		rate, avg, p95 float64
	}{
		{"empty", nil, 0, 0, 0},
		{"success", events[:1], 1, 10, 10},
		{"failure", events[1:2], 0, 20, 20},
		{"mixed", events, 2.0 / 3, 130.0 / 3, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSummary(tc.events)
			if got.SuccessRate != tc.rate || got.AvgDurationMS != tc.avg || got.P95DurationMS != tc.p95 {
				t.Fatalf("rate=%v avg=%v p95=%v", got.SuccessRate, got.AvgDurationMS, got.P95DurationMS)
			}
		})
	}
}

func TestDurationBoundaries(t *testing.T) {
	events := []audit.Event{{DurationMS: 10}, {DurationMS: 11}, {DurationMS: 50}, {DurationMS: 51}, {DurationMS: 100}, {DurationMS: 101}}
	buckets := buildDurationBuckets(events)
	for i, want := range []int{1, 2, 2, 1} {
		if buckets[i].Count != want {
			t.Errorf("%s: got %d, want %d", buckets[i].Label, buckets[i].Count, want)
		}
	}
}

func TestQuerySummary(t *testing.T) {
	events := make([]audit.Event, 257)
	for i := range events {
		cut := i%2 == 0
		events[i] = audit.Event{V: 2, Tool: "query", OK: true, ResponseBytes: 1 << 24, Truncated: &cut}
	}
	for _, tc := range []struct {
		events             []audit.Event
		queries, truncated int
		bytes              int64
	}{
		{nil, 0, 0, 0}, {statsEvents(), 0, 0, 0}, {events, 257, 129, 257 << 24},
	} {
		got := buildSummary(tc.events)
		if got.Queries != tc.queries || got.TruncatedQueries != tc.truncated || got.ResponseBytes != tc.bytes {
			t.Errorf("summary: %+v", got)
		}
	}
}
