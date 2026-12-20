package audit

import (
	"fmt"
	"io"
	"sync"
)

// Stats counts confirmed writes and lost records.
type Stats struct {
	Received  uint64 // tool calls admitted by Begin
	Submitted uint64 // events accepted into the write queue
	Written   uint64 // event rows actually written to disk
	Lost      uint64 // events dropped before or during write
	Pending   uint64 // events queued but not yet written
	HighWater uint64 // highest queue depth observed
}

// diagnostics owns the audit counters and rate-limited warnings.
type diagnostics struct {
	mu     sync.Mutex      // guards stats and warned
	stats  Stats           // counters for admitted, queued, written and lost events
	out    io.Writer       // destination for bounded warning lines
	warned map[string]bool // reasons already reported; recover clears them
}

func (d *diagnostics) snapshot() Stats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// fault records a failure and writes one bounded diagnostic. Caller holds mu.
func (d *diagnostics) fault(reason string, dropped uint64) {
	d.stats.Lost += dropped
	if !d.warned[reason] {
		d.warned[reason] = true
		fmt.Fprintf(d.out, "audit_warning reason=%s dropped=%d\n", reason, dropped)
	}
}

// recover resets a warning so a later failure is reported again.
func (d *diagnostics) recover(reason string) {
	delete(d.warned, reason)
}
