package audit

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
)

// Options is the non-secret config needed by the audit writer.
type Options struct {
	Dir           string
	Source        string
	RetentionDays int64
	RecordSQL     bool
}

// A run reserves a file name and sequence space, independent of protocol session IDs.
type run struct {
	id      string
	opts    Options
	started time.Time
	seq     atomic.Uint64
	path    string
}

// ticket captures bounded labels and the monotonic start time before dispatch.
type ticket struct {
	runID     string
	source    string
	seq       uint64
	started   time.Time
	tool      string
	client    string
	sql       string
	recordSQL bool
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
	if opts.Source == "" {
		opts.Source = unknown
	}
	started := time.Now()
	dir := filepath.Join(opts.Dir, started.UTC().Format(time.DateOnly))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	// Fail fast on unwritable storage without leaving a JSONL file for an
	// idle session. Close before removal, including on Windows.
	probe, err := os.CreateTemp(dir, ".dblens-mcp-probe-*")
	if err != nil {
		return nil, err
	}
	if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
		return nil, err
	}
	id := uuid.NewV7().String()
	return &run{
		id:      id,
		opts:    opts,
		started: started,
		path:    filepath.Join(dir, "dblens-mcp-"+id+".jsonl"),
	}, nil
}

// initReason is safe for stderr even if the cause contains raw input.
func initReason(err error) string {
	if errors.Is(err, fs.ErrPermission) {
		return "check directory and file permissions"
	}
	return "cannot initialize audit storage; check directory and storage"
}

func (r *run) begin(tool, client string) ticket {
	return ticket{
		runID:     r.id,
		source:    r.opts.Source,
		seq:       r.seq.Add(1),
		started:   time.Now(),
		tool:      tool,
		client:    clientName(client),
		recordSQL: r.opts.RecordSQL && isSQLTool(tool),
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
		V:          currentVersion,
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
		SQLRisk:    out.SQLRisk,
		Error:      out.Error,
	}
	if t.recordSQL {
		e.RecordSQL = true
		if t.sql != "" && len(t.sql) <= sqlpolicy.MaxTextBytes {
			e.SQL = t.sql
		}
	}
	if t.tool == "query" && out.OK {
		truncated := out.Truncated
		e.Truncated = &truncated
		e.ResponseBytes = out.ResponseBytes
		e.Reasons = out.Reasons
		count := out.CellCount
		e.CellCount = &count
	}
	return e
}
