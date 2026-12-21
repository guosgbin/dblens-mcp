package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const readerMaxLineBytes = 1 << 20

// Event is the bounded audit record exposed to local readers. It is an
// explicit projection of the v1 wire format, not a reflection-based copy.
type Event struct {
	V          int    `json:"v"`
	Timestamp  string `json:"timestamp"`
	RunID      string `json:"run_id"`
	Seq        uint64 `json:"seq"`
	Client     string `json:"client"`
	Source     string `json:"source"`
	Tool       string `json:"tool"`
	Operation  string `json:"operation,omitempty"`
	Rows       int64  `json:"rows"`
	DurationMS int64  `json:"duration_ms"`
	OK         bool   `json:"ok"`
	Truncated  *bool  `json:"truncated,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ReadResult holds the valid events and the number of skipped lines.
type ReadResult struct {
	Events     []Event
	Files      int // All scanned JSONL files, including empty files from older runs.
	EmptyFiles int
	BadLines   int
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

	result := ReadResult{Files: len(paths)}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return ReadResult{}, err
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64*1024), readerMaxLineBytes)
		hasLines := false
		for scanner.Scan() {
			hasLines = true
			var wire event
			dec := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&wire); err != nil || !wire.valid() {
				result.BadLines++
				continue
			}
			result.Events = append(result.Events, projectEvent(wire))
		}
		scanErr := scanner.Err()
		closeErr := f.Close()
		if scanErr != nil {
			if errors.Is(scanErr, bufio.ErrTooLong) {
				result.BadLines++
				continue
			}
			return ReadResult{}, scanErr
		}
		if closeErr != nil {
			return ReadResult{}, closeErr
		}
		if !hasLines {
			result.EmptyFiles++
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

func projectEvent(w event) Event {
	e := Event{
		V:          w.V,
		Timestamp:  w.Timestamp,
		RunID:      w.RunID,
		Seq:        w.Seq,
		Client:     w.Client,
		Source:     w.Source,
		Tool:       w.Tool,
		Operation:  string(w.Operation),
		Rows:       w.Rows,
		DurationMS: w.DurationMS,
		OK:         w.OK,
		Error:      string(w.Error),
	}
	if w.Truncated != nil {
		truncated := *w.Truncated
		e.Truncated = &truncated
	}
	return e
}
