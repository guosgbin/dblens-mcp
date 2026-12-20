// Package auditbench provides the shared methodology for the two audit benchmarks.
// It is imported only from benchmark tests.
package auditbench

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

// Keep a healthy batch below the recorder's 1024-entry queue capacity. Fixed
// batches also bound the number of simultaneous sqlmock expectations.
const batchSize = 250

type workload func(b *testing.B, rec *audit.Recorder, width int, latencies []time.Duration, finish func())

// Run compares two identical controls with the real file-backed recorder. Work
// starts the submission timer and calls finish when the last call completes.
// Setup, fixture teardown, and the final recorder Close are outside the timer.
func Run(b *testing.B, suite string, work workload) {
	for _, load := range []struct {
		name  string
		width int
	}{{"serial", 1}, {"parallel-5", 5}} {
		b.Run(load.name, func(b *testing.B) {
			for _, arm := range []string{"control-a", "control-b", "file"} {
				b.Run(arm, func(b *testing.B) {
					run(b, suite, load.width, arm == "file", work)
				})
			}
		})
	}
}

type tally struct {
	drain      time.Duration
	peak, lost uint64
}

func run(b *testing.B, suite string, width int, file bool, work workload) {
	b.StopTimer()
	b.ResetTimer()
	b.ReportAllocs()
	var root string
	if file {
		var err error
		root, err = filepath.EvalSymlinks(b.TempDir())
		if err != nil {
			b.Fatal(err)
		}
	}
	var totals tally
	var batch, first [batchSize]time.Duration
	for start := 0; start < b.N; start += batchSize {
		latencies := batch[:min(batchSize, b.N-start)]
		clear(latencies)
		measure(b, root, width, latencies, work, &totals)
		if start == 0 {
			copy(first[:], latencies)
		}
	}

	// In an auto-calibrated run, retain a fixed, pairable prefix instead of
	// allocating O(b.N) memory. With -benchtime=250x it includes every call.
	samples := first[:min(b.N, batchSize)]
	saveSamples(b, suite, samples)
	slices.Sort(samples)
	for _, p := range []int{50, 95, 99} {
		rank := (p*len(samples) + 99) / 100
		b.ReportMetric(float64(samples[rank-1].Nanoseconds()), fmt.Sprintf("p%d-ns", p))
	}
	b.ReportMetric(float64(len(samples)), "samples")
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "calls/s")
	b.ReportMetric(float64(totals.peak), "peak-queued")
	b.ReportMetric(float64(totals.lost), "lost")
	batches := (b.N-1)/batchSize + 1
	b.ReportMetric(float64(totals.drain.Nanoseconds())/float64(batches), "drain-ns/batch")
}

func measure(b *testing.B, root string, width int, samples []time.Duration, work workload, totals *tally) {
	b.Helper()
	var rec *audit.Recorder
	if root != "" {
		dir, err := os.MkdirTemp(root, "run-")
		if err != nil {
			b.Fatal(err)
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				b.Error(err)
			}
		}()
		rec, err = audit.NewRecorder(audit.Options{Dir: dir, Source: "bench"}, io.Discard)
		if err != nil {
			b.Fatal(err)
		}
		defer rec.Close() // also release the file after a failed workload
	}
	work(b, rec, width, samples, func() {
		b.StopTimer()
		if rec == nil {
			return
		}
		start := time.Now()
		err := rec.Close()
		totals.drain += time.Since(start)
		s := rec.Stats()
		totals.peak = max(totals.peak, s.HighWater)
		totals.lost += s.Lost
		n := uint64(len(samples))
		if err != nil || s.Received != n || s.Submitted != n || s.Written != n ||
			s.Lost != 0 || s.Pending != 0 {
			b.Fatalf("unhealthy audit batch of %d: %+v, close: %v", n, s, err)
		}
	})
}

func saveSamples(b *testing.B, suite string, samples []time.Duration) {
	b.Helper()
	dir := os.Getenv("MYSQL_MCP_AUDIT_BENCH_SAMPLES")
	if dir == "" {
		return
	}
	name := strings.ReplaceAll(b.Name(), "/", "-")
	f, err := os.CreateTemp(dir, fmt.Sprintf("%s-%s-n%d-*.csv", suite, name, b.N))
	if err != nil {
		b.Fatal(err)
	}
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "call_index,latency_ns")
	for i, latency := range samples {
		fmt.Fprintf(w, "%d,%d\n", i, latency.Nanoseconds())
	}
	if err := errors.Join(w.Flush(), f.Close()); err != nil {
		b.Fatal(err)
	}
}
