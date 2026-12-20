package audit

import (
	"bytes"
	"encoding/json"
	"os"
)

// jsonlWriter writes complete event rows to one file. Write failures are counted
// and reported through diagnostics; they never change tool responses.
type jsonlWriter struct {
	file *os.File
	buf  bytes.Buffer
}

type writeResult struct {
	written uint64
	lost    uint64
	invalid uint64
	reason  string
}

func newJSONLWriter(r *run) *jsonlWriter {
	return &jsonlWriter{file: r.file}
}

func (w *jsonlWriter) appendBatch(events []event) (result writeResult) {
	w.buf.Reset()
	encoder := json.NewEncoder(&w.buf)
	rows := 0
	for i := range events {
		e := &events[i]
		if !e.valid() || encoder.Encode((*wireEvent)(e)) != nil {
			result.invalid++
			continue
		}
		rows++
	}
	if rows == 0 {
		return
	}
	result.lost = uint64(rows)
	n, err := w.file.Write(w.buf.Bytes())
	if err == nil && n == w.buf.Len() {
		result.written, result.lost = uint64(rows), 0
		return
	}
	result.reason = "write_failed"
	return
}

func (w *jsonlWriter) close() (syncErr, closeErr error) {
	return w.file.Sync(), w.file.Close()
}
