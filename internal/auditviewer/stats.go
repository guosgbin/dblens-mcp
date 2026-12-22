package auditviewer

import (
	"math"
	"sort"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

const auditTimestampLayout = "2006-01-02T15:04:05.000Z"

type countBucket struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type timeBucket struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Count int    `json:"count"`
}

type toolStat struct {
	Tool          string  `json:"tool"`
	Calls         int     `json:"calls"`
	OK            int     `json:"ok"`
	Errors        int     `json:"errors"`
	AvgDurationMS float64 `json:"avgMs"`
	P95DurationMS float64 `json:"p95Ms"`
	Rows          int64   `json:"rows"`
}

type summaryStatistics struct {
	Queries          int           `json:"queries"`
	ResponseBytes    int64         `json:"responseBytes"`
	TruncatedQueries int           `json:"truncatedQueries"`
	Total            int           `json:"total"`
	Errors           int           `json:"errors"`
	SuccessRate      float64       `json:"successRate"`
	AvgDurationMS    float64       `json:"avgMs"`
	P95DurationMS    float64       `json:"p95Ms"`
	TimeBuckets      []timeBucket  `json:"TimeBuckets"`
	DurationCounts   []countBucket `json:"DurationBuckets"`
	ToolStats        []toolStat    `json:"ToolStats"`
	ErrorCounts      []countBucket `json:"ErrorCounts"`
	ClientCounts     []countBucket `json:"ClientCounts"`
	SourceCounts     []countBucket `json:"SourceCounts"`
	RunCounts        []countBucket `json:"RunCounts"`
}

func buildSummary(events []audit.Event) summaryStatistics {
	s := summaryStatistics{
		TimeBuckets:    buildTimeBuckets(events),
		DurationCounts: buildDurationBuckets(events),
		ToolStats:      buildToolStats(events),
		ErrorCounts:    countBy(events, func(e audit.Event) string { return e.Error }, true),
		ClientCounts:   countBy(events, func(e audit.Event) string { return e.Client }, false),
		SourceCounts:   countBy(events, func(e audit.Event) string { return e.Source }, false),
		RunCounts:      countBy(events, func(e audit.Event) string { return e.RunID }, false),
	}
	s.Total = len(events)
	if len(events) == 0 {
		return s
	}
	durations := make([]float64, 0, len(events))
	var total float64
	for _, e := range events {
		d := float64(e.DurationMS)
		durations = append(durations, d)
		total += d
		if !e.OK {
			s.Errors++
		} else if e.V == 2 && e.Tool == "query" {
			s.Queries++
			s.ResponseBytes += int64(e.ResponseBytes)
			if *e.Truncated {
				s.TruncatedQueries++
			}
		}
	}
	s.AvgDurationMS = total / float64(len(events))
	s.P95DurationMS = percentile(durations, 0.95)
	s.SuccessRate = float64(len(events)-s.Errors) / float64(len(events))
	return s
}

func buildTimeBuckets(events []audit.Event) []timeBucket {
	if len(events) == 0 {
		return []timeBucket{}
	}
	start, err1 := time.Parse(auditTimestampLayout, events[0].Timestamp)
	end, err2 := time.Parse(auditTimestampLayout, events[len(events)-1].Timestamp)
	if err1 != nil || err2 != nil || end.Before(start) {
		return []timeBucket{}
	}
	// The source has millisecond precision. Don't invent extra time after
	// the last event, even if every call has the same timestamp.
	span := end.Sub(start)
	count := 8
	if span < 8*time.Millisecond {
		count = int(span.Milliseconds()) + 1
	}
	width := max(time.Millisecond, span/time.Duration(count))
	buckets := make([]timeBucket, count)
	for i := 0; i < count; i++ {
		b := start.Add(time.Duration(i) * width)
		e := b.Add(width)
		if i == count-1 {
			e = end
		}
		buckets[i] = timeBucket{
			Start: b.UTC().Format(auditTimestampLayout),
			End:   e.UTC().Format(auditTimestampLayout),
		}
	}
	for _, e := range events {
		ts, err := time.Parse(auditTimestampLayout, e.Timestamp)
		if err != nil {
			continue
		}
		idx := int(ts.Sub(start) / width)
		if idx >= count {
			idx = count - 1
		}
		if idx < 0 {
			idx = 0
		}
		buckets[idx].Count++
	}
	return buckets
}

func buildDurationBuckets(events []audit.Event) []countBucket {
	buckets := []countBucket{
		{Label: "0-10ms"}, {Label: "10-50ms"}, {Label: "50-100ms"}, {Label: "100ms+"},
	}
	for _, e := range events {
		switch {
		case e.DurationMS <= 10:
			buckets[0].Count++
		case e.DurationMS <= 50:
			buckets[1].Count++
		case e.DurationMS <= 100:
			buckets[2].Count++
		default:
			buckets[3].Count++
		}
	}
	return buckets
}

func buildToolStats(events []audit.Event) []toolStat {
	byTool := make(map[string]*toolStat)
	for _, e := range events {
		stat := byTool[e.Tool]
		if stat == nil {
			stat = &toolStat{Tool: e.Tool}
			byTool[e.Tool] = stat
		}
		stat.Calls++
		stat.Rows += e.Rows
		if e.OK {
			stat.OK++
		} else {
			stat.Errors++
		}
	}
	stats := make([]toolStat, 0, len(byTool))
	for _, stat := range byTool {
		stats = append(stats, *stat)
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Calls > stats[j].Calls })
	for i := range stats {
		var durs []float64
		for _, e := range events {
			if e.Tool == stats[i].Tool {
				durs = append(durs, float64(e.DurationMS))
			}
		}
		stats[i].AvgDurationMS = average(durs)
		stats[i].P95DurationMS = percentile(durs, 0.95)
	}
	return stats
}

func countBy(events []audit.Event, key func(audit.Event) string, skipEmpty bool) []countBucket {
	counts := make(map[string]int)
	for _, e := range events {
		k := key(e)
		if skipEmpty && k == "" {
			continue
		}
		counts[k]++
	}
	buckets := make([]countBucket, 0, len(counts))
	for label, count := range counts {
		buckets = append(buckets, countBucket{Label: label, Count: count})
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Count != buckets[j].Count {
			return buckets[i].Count > buckets[j].Count
		}
		return buckets[i].Label < buckets[j].Label
	})
	return buckets
}

func average(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var total float64
	for _, v := range values {
		total += v
	}
	return total / float64(len(values))
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
