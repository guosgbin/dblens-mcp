package audit

import (
	"bytes"
	"encoding/json"
	"os"
)

// maxBatchBytes bounds how much encoded JSON the writer holds before flushing.
const maxBatchBytes = 1 << 20

// jsonlWriter writes complete event rows to one file. Write failures are counted
// and reported through diagnostics; they never change tool responses.
type jsonlWriter struct {
	path string
	file *os.File
	buf  bytes.Buffer
	row  bytes.Buffer
}

type writeResult struct {
	written uint64
	lost    uint64
	invalid uint64
	reason  string
}

func newJSONLWriter(r *run) *jsonlWriter {
	return &jsonlWriter{path: r.path}
}

func (w *jsonlWriter) appendBatch(events []event) (result writeResult) {
	w.buf.Reset()
	rows := 0
	flush := func() bool {
		if rows == 0 {
			return true
		}
		// Only the queue consumer opens the file, after encoding at least one
		// valid row. If creation fails, the next batch can try again.
		if w.file == nil {
			f, err := os.OpenFile(w.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				result.reason = "open_failed"
				result.lost += uint64(rows)
				return false
			}
			w.file = f
		}
		n, err := w.file.Write(w.buf.Bytes())
		if err != nil || n != w.buf.Len() {
			result.reason = "write_failed"
			result.lost += uint64(rows)
			return false
		}
		result.written += uint64(rows)
		w.buf.Reset()
		rows = 0
		return true
	}
	for i := range events {
		e := &events[i]
		if !e.valid() {
			result.invalid++
			continue
		}
		w.row.Reset()
		if json.NewEncoder(&w.row).Encode((*wireEvent)(e)) != nil {
			result.invalid++
			continue
		}
		if w.buf.Len() > 0 && w.buf.Len()+w.row.Len() > maxBatchBytes && !flush() {
			return result
		}
		w.buf.Write(w.row.Bytes())
		rows++
	}
	flush()
	return result
}

func (w *jsonlWriter) close() (syncErr, closeErr error) {
	if w.file == nil {
		return nil, nil
	}
	return w.file.Sync(), w.file.Close()
}
