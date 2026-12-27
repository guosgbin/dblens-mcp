package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const readerMaxLineBytes = 1 << 23

// Event is the bounded audit record exposed to local readers. It is an
// explicit projection of the v3 wire format, not a reflection-based copy.
type Event struct {
	V             int      `json:"v"`
	Timestamp     string   `json:"timestamp"`
	RunID         string   `json:"run_id"`
	Seq           uint64   `json:"seq"`
	Client        string   `json:"client"`
	Source        string   `json:"source"`
	Tool          string   `json:"tool"`
	Operation     string   `json:"operation,omitempty"`
	SQLRisk       string   `json:"sql_risk,omitempty"`
	SQL           string   `json:"sql,omitempty"`
	RecordSQL     bool     `json:"record_sql,omitempty"`
	Rows          int64    `json:"rows"`
	DurationMS    int64    `json:"duration_ms"`
	OK            bool     `json:"ok"`
	Truncated     *bool    `json:"truncated,omitempty"`
	ResponseBytes int      `json:"response_bytes,omitempty"`
	Reasons       []string `json:"truncation_reasons,omitzero"`
	CellCount     *int     `json:"truncated_cell_count,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// ReadResult holds the valid events and the number of skipped lines.
type ReadResult struct {
	Events          []Event
	Files           int // All scanned JSONL files, including empty files from older runs.
	EmptyFiles      int
	BadLines        int
	SkippedVersions map[int]int
}

// ReadEvents scans dir for JSONL audit files. Invalid lines are counted and
// skipped; valid events are returned in timestamp, seq, then scan order.
func ReadEvents(dir string) (ReadResult, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return ReadResult{}, err
	}
	sort.Strings(paths)

	result := ReadResult{Files: len(paths), SkippedVersions: make(map[int]int)}
	// Reuse a single bounded line buffer, including room for the newline.
	reader := bufio.NewReaderSize(nil, readerMaxLineBytes+1)
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return ReadResult{}, err
		}
		reader.Reset(f)
		scanErr := result.readFile(reader)
		closeErr := f.Close()
		if scanErr != nil {
			return ReadResult{}, scanErr
		}
		if closeErr != nil {
			return ReadResult{}, closeErr
		}
	}

	sort.SliceStable(result.Events, func(i, j int) bool {
		if result.Events[i].Timestamp != result.Events[j].Timestamp {
			return result.Events[i].Timestamp < result.Events[j].Timestamp
		}
		return result.Events[i].Seq < result.Events[j].Seq
	})
	return result, nil
}

func (r *ReadResult) readFile(reader *bufio.Reader) error {
	empty := true
	for {
		line, err := reader.ReadSlice('\n')
		if len(line) > 0 {
			empty = false
			if err == bufio.ErrBufferFull {
				r.BadLines++
				for err == bufio.ErrBufferFull {
					_, err = reader.ReadSlice('\n')
				}
			} else if !r.readLine(line) {
				r.BadLines++
			}
		}
		if err == io.EOF {
			if empty {
				r.EmptyFiles++
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// Classify the envelope before applying the closed v3 field set. Older
// versions are counted separately and never projected into the report.
func (r *ReadResult) readLine(line []byte) bool {
	var fields map[string]json.RawMessage
	var version int
	if json.Unmarshal(line, &fields) != nil || json.Unmarshal(fields["v"], &version) != nil || version <= 0 {
		return false
	}
	if version != currentVersion {
		r.SkippedVersions[version]++
		return true
	}
	required := 0
	for key, value := range fields {
		if bytes.Equal(value, []byte("null")) {
			return false
		}
		switch key {
		case "v", "timestamp", "run_id", "seq", "client", "source", "tool", "rows", "duration_ms", "ok":
			required++
		case "operation", "error":
			if bytes.Equal(value, []byte(`""`)) {
				return false
			}
		case "sql_risk", "sql", "record_sql", "response_bytes", "truncated", "truncation_reasons", "truncated_cell_count":
		default:
			return false
		}
	}
	var w event
	if required != 10 || json.Unmarshal(line, &w) != nil || !w.valid() {
		return false
	}
	if _, present := fields["response_bytes"]; present && w.ResponseBytes == 0 {
		return false
	}
	r.Events = append(r.Events, projectEvent(w))
	return true
}

func projectEvent(w event) Event {
	e := Event{
		V:             w.V,
		Timestamp:     w.Timestamp,
		RunID:         w.RunID,
		Seq:           w.Seq,
		Client:        w.Client,
		Source:        w.Source,
		Tool:          w.Tool,
		Operation:     string(w.Operation),
		SQLRisk:       string(w.SQLRisk),
		SQL:           w.SQL,
		RecordSQL:     w.RecordSQL,
		Rows:          w.Rows,
		DurationMS:    w.DurationMS,
		OK:            w.OK,
		Error:         string(w.Error),
		ResponseBytes: w.ResponseBytes,
		Reasons:       slices.Clone(w.Reasons),
	}
	if w.Truncated != nil {
		truncated := *w.Truncated
		e.Truncated = &truncated
		count := *w.CellCount
		e.CellCount = &count
	}
	return e
}
