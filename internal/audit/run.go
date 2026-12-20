package audit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	"uuid"
)

// Options is the non-secret config needed by the audit writer.
type Options struct {
	Dir           string
	Source        string
	RetentionDays int64
}

// run owns one file and sequence space, independent of protocol session IDs.
type run struct {
	id      string
	opts    Options
	started time.Time
	seq     atomic.Uint64
	file    *os.File
}

// ticket captures bounded labels and the monotonic start time before dispatch.
type ticket struct {
	runID   string
	source  string
	seq     uint64
	started time.Time
	tool    string
	client  string
}

// completion pairs a call's start snapshot with its outcome for the writer,
// so Finish never blocks on disk.
type completion struct {
	ticket     ticket
	outcome    outcome
	durationMS int64
}

func newRun(opts Options) (*run, error) {
	if !filepath.IsAbs(opts.Dir) || opts.Dir != filepath.Clean(opts.Dir) ||
		filepath.Dir(opts.Dir) == opts.Dir || opts.RetentionDays < 0 {
		return nil, errors.New("invalid audit options")
	}
	started := time.Now()
	dir := filepath.Join(opts.Dir, started.UTC().Format(time.DateOnly))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	id := uuid.NewV7().String()
	path := filepath.Join(dir, "dblens-mcp-"+id+".jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	return &run{
		id:      id,
		opts:    opts,
		started: started,
		file:    f,
	}, nil
}

// initReason is safe for stderr even if the cause contains raw input.
func initReason(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "check directory and file permissions"
	case errors.Is(err, fs.ErrExist):
		return "could not allocate a unique run file"
	default:
		return "cannot create an audit file; check directory and storage"
	}
}

func (r *run) begin(tool, client string) ticket {
	return ticket{
		runID:   r.id,
		source:  r.opts.Source,
		seq:     r.seq.Add(1),
		started: time.Now(),
		tool:    tool,
		client:  clientName(client),
	}
}

func (t ticket) completed(out outcome, end time.Time) completion {
	return completion{
		ticket:     t,
		outcome:    out,
		durationMS: max(0, end.Sub(t.started).Milliseconds()),
	}
}

func (c completion) event() event {
	t, out := c.ticket, c.outcome
	e := event{
		V:          1,
		Timestamp:  t.started.UTC().Format(timestampLayout),
		RunID:      t.runID,
		Seq:        t.seq,
		Client:     t.client,
		Source:     t.source,
		Tool:       t.tool,
		Rows:       out.Rows,
		OK:         out.OK,
		DurationMS: c.durationMS,
		Operation:  out.Operation,
		Error:      out.Error,
	}
	if t.tool == "query" && out.OK {
		truncated := out.Truncated
		e.Truncated = &truncated
	}
	return e
}
