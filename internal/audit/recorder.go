package audit

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

const (
	writeBatchSize = 32
	writeBatchWait = 500 * time.Microsecond
)

// Recorder owns one run. Begin admits a producer; Close stops admission and
// waits for every admitted attempt before closing the bounded queue.
type Recorder struct {
	run        *run
	diag       diagnostics
	queue      chan completion
	batchReady chan struct{}
	drain      chan struct{}
	producers  sync.WaitGroup
	retention  sync.WaitGroup
	stopping   bool // guarded by diag.mu, including producers.Add
	once       sync.Once
	done       chan struct{}
	err        error
}

type attempt struct {
	recorder *Recorder
	ticket   ticket
	finished atomic.Bool
}

func NewRecorder(opts Options, diagnostics io.Writer) (*Recorder, error) {
	r, err := newRun(opts)
	if err != nil {
		return nil, errors.New(initReason(err))
	}
	return startRecorder(r, newJSONLWriter(r), diagnostics), nil
}

func startRecorder(r *run, w *jsonlWriter, out io.Writer) *Recorder {
	if out == nil {
		out = io.Discard
	}
	rec := &Recorder{
		run:        r,
		queue:      make(chan completion, 1024),
		done:       make(chan struct{}),
		batchReady: make(chan struct{}, 1),
		drain:      make(chan struct{}),
		diag: diagnostics{
			out:    out,
			warned: make(map[string]bool),
		},
	}

	// Zero disables pruning; the one startup scan is waited on before the file closes.
	if r.opts.RetentionDays > 0 {
		rec.retention.Go(func() {
			if err := pruneHistory(r.opts.Dir, r.started, r.opts.RetentionDays); err != nil {
				d := &rec.diag
				d.mu.Lock()
				d.fault("retention_failed", 0)
				d.mu.Unlock()
			}
		})
	}
	go rec.consume(w)
	return rec
}

func (r *Recorder) Stats() Stats {
	return r.diag.snapshot()
}

func (r *Recorder) begin(tool, client string) *attempt {
	d := &r.diag
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.stopping {
		return nil
	}
	r.producers.Add(1)
	d.stats.Received++
	return &attempt{
		recorder: r,
		ticket:   r.run.begin(tool, client),
	}
}

// finish is idempotent and never waits for disk or diagnostic output.
func (a *attempt) finish(out outcome) {
	if a == nil || !a.finished.CompareAndSwap(false, true) {
		return
	}
	r := a.recorder
	defer r.producers.Done()
	c := a.ticket.completed(out, time.Now())
	valid := out.validForTool(a.ticket.tool)
	d := &r.diag
	d.mu.Lock()
	defer d.mu.Unlock()
	if !valid {
		d.fault("invalid_event", 1)
		return
	}
	d.recover("invalid_event")
	select {
	case r.queue <- c:
		d.stats.Submitted++
		d.stats.Pending++
		depth := len(r.queue)
		d.stats.HighWater = max(d.stats.HighWater, uint64(depth))
		// The writer already holds one completion while gathering the next
		// batch. Wake it only when the rest are ready, not on every submit.
		if depth == writeBatchSize-1 {
			select {
			case r.batchReady <- struct{}{}:
			default:
			}
		}
		d.recover("queue_full")
	default:
		d.fault("queue_full", 1)
	}
}

func (r *Recorder) consume(w *jsonlWriter) {
	defer close(r.done)
	d := &r.diag
	var rows [writeBatchSize]event
	var timer *time.Timer
	for first := range r.queue {
		if len(r.queue) < writeBatchSize-1 {
			if timer == nil {
				timer = time.NewTimer(writeBatchWait)
			} else {
				timer.Reset(writeBatchWait)
			}
		gather:
			for len(r.queue) < writeBatchSize-1 {
				select {
				case <-r.batchReady:
					// Recheck depth: a previous batch may have drained a
					// buffered wake before this iteration started.
				case <-timer.C:
					break gather
				case <-r.drain:
					break gather
				}
			}
			timer.Stop()
		}
		rows[0] = first.event()
		n := 1
	collect:
		for n < len(rows) {
			select {
			case c, ok := <-r.queue:
				if !ok {
					break collect
				}
				rows[n] = c.event()
				n++
			default:
				break collect
			}
		}
		result := w.appendBatch(rows[:n])
		clear(rows[:n])
		d.mu.Lock()
		d.stats.Pending -= uint64(n)
		d.stats.Written += result.written
		if result.invalid != 0 {
			d.fault("invalid_event", result.invalid)
		}
		if result.written > 0 {
			d.recover("open_failed")
			d.recover("write_failed")
		}
		if result.reason != "" {
			d.fault(result.reason, result.lost)
		}
		if len(r.queue) < cap(r.queue) {
			d.recover("queue_full")
		}
		d.mu.Unlock()
	}
	// Keep diagnostics available until the startup scan has finished.
	r.retention.Wait()
	syncErr, closeErr := w.close()
	r.err = errors.Join(syncErr, closeErr)
	d.mu.Lock()
	if syncErr != nil {
		d.fault("sync_failed", 0)
	}
	if closeErr != nil {
		d.fault("close_failed", 0)
	}
	d.mu.Unlock()
}

func (r *Recorder) Close() error {
	r.once.Do(func() {
		r.diag.mu.Lock()
		r.stopping = true
		r.diag.mu.Unlock()
		r.producers.Wait()
		close(r.queue)
		close(r.drain)
		<-r.done
	})
	return r.err
}
