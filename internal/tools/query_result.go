package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/guosgbin/dblens-mcp/internal/store"
)

// Report at most this many truncated cell positions; the metadata itself
// must stay inside the result byte budget.
const maxPositions = 20

// Conservative byte bound for the fixed metadata envelope. It only skips the
// expensive envelope marshal; it never reserves bytes or rejects a row.
const summaryBoundBytes = 256

var errResultEncoding = errors.New("result encoding failed")

type cellPosition struct {
	Row    int    `json:"row"`
	Column string `json:"column"`
}

type queryResp struct {
	Rows      []json.RawMessage `json:"rows"`
	RowCount  int               `json:"row_count"`
	Truncated bool              `json:"truncated"`
	Reasons   []string          `json:"truncation_reasons,omitempty"`
	CellCount int               `json:"truncated_cell_count,omitempty"`
	Cells     []cellPosition    `json:"truncated_cells,omitempty"`
}

// queryResultCollector streams rows into the reply, applying per-cell and
// total-byte limits. It keeps encoded rows only; counts let buildResult drop a tail
// row when the final truncation summary grows beyond the provisional one.
type queryResultCollector struct {
	chars     int               // max runes kept per text cell
	budget    int               // max bytes for the whole reply
	row       map[string]any    // scratch map for one row, cleared after each add
	rows      []json.RawMessage // encoded rows, inserted verbatim into the reply
	counts    []int             // shortened cells per row, used when dropping a tail row
	rowBytes  int               // total bytes of encoded rows
	cells     int               // total number of shortened cells
	positions []cellPosition    // first 20 truncated cell locations
	byteStop  bool              // set when a value exceeded the byte budget
}

// truncateChars returns the first limit runes, or s unchanged when limit <= 0.
// The bool reports whether any rune was cut.
func truncateChars(s string, limit int) (string, bool) {
	if limit > 0 && len(s) > limit {
		for i := range s {
			if limit == 0 {
				return s[:i], true
			}
			limit--
		}
	}
	return s, false
}

func (r *queryResultCollector) addRow(cols []store.Column, values []any) (bool, error) {
	if r.row == nil {
		r.row = make(map[string]any, len(cols))
	}
	defer clear(r.row)

	shortened := 0
	for i, col := range cols {
		v := values[i]
		if s, ok := v.(string); ok {
			if col.Text {
				if prefix, cut := truncateChars(s, r.chars); cut {
					s, v = prefix, prefix
					shortened++
					if len(r.positions) < maxPositions {
						r.positions = append(r.positions, cellPosition{len(r.rows), col.Name})
					}
				}
			}
			if len(s) > r.budget {
				r.byteStop = true
				return false, nil
			}
		}
		r.row[col.Name] = v
	}

	data, err := json.Marshal(r.row)
	if err != nil {
		return false, errResultEncoding
	}
	r.rows = append(r.rows, data)
	r.counts = append(r.counts, shortened)
	r.cells += shortened
	r.rowBytes += len(data)
	// Most rows are nowhere near the boundary. Only marshal the exact
	// envelope when the upper bound no longer proves the row fits.
	if r.encodedRowsSize()+summaryBoundBytes > r.budget && !r.fitsBudget(r.buildResponse(false).marshalEnvelope()) {
		r.dropLastRow()
		return false, nil
	}
	return true, nil
}

func (r *queryResultCollector) dropLastRow() {
	n := len(r.rows) - 1
	r.rowBytes -= len(r.rows[n])
	r.cells -= r.counts[n]
	r.rows[n] = nil
	r.rows = r.rows[:n]
	r.counts = r.counts[:n]
	r.byteStop = true
}

func (r *queryResultCollector) buildResponse(extra bool) queryResp {
	resp := queryResp{
		Rows:      []json.RawMessage{},
		RowCount:  len(r.rows),
		CellCount: r.cells,
	}
	if extra {
		resp.Reasons = append(resp.Reasons, "rows")
	}
	if r.cells > 0 {
		resp.Reasons = append(resp.Reasons, "cell_chars")
	}
	if r.byteStop {
		resp.Reasons = append(resp.Reasons, "result_bytes")
	}
	resp.Truncated = len(resp.Reasons) > 0
	return resp
}

// The envelope includes both array brackets. Its fields are simple JSON
// values and its rows array is always empty.
func (s queryResp) marshalEnvelope() []byte {
	data, _ := json.Marshal(s)
	return data
}

func (r *queryResultCollector) encodedRowsSize() int {
	return r.rowBytes + max(0, len(r.rows)-1)
}

func (r *queryResultCollector) fitsBudget(envelope []byte) bool {
	return r.encodedRowsSize()+len(envelope) <= r.budget
}

func (r *queryResultCollector) buildResult(extra bool) (string, error) {
	resp := r.buildResponse(extra)
	envelope := resp.marshalEnvelope()
	for len(r.rows) > 0 && !r.fitsBudget(envelope) {
		r.dropLastRow()
		resp = r.buildResponse(extra)
		envelope = resp.marshalEnvelope()
	}
	for i, p := range r.positions {
		if p.Row >= len(r.rows) {
			break
		}
		resp.Cells = r.positions[:i+1]
		candidate := resp.marshalEnvelope()
		if !r.fitsBudget(candidate) {
			break
		}
		envelope = candidate
	}
	// Marshal has already escaped every row. Insert those complete objects into
	// the empty array instead of making encoding/json parse and reformat them.
	const prefix = `{"rows":[`
	if !bytes.HasPrefix(envelope, []byte(prefix+`]`)) || !r.fitsBudget(envelope) {
		return "", errResultEncoding
	}
	var text strings.Builder
	text.Grow(len(envelope) + r.encodedRowsSize())
	text.WriteString(prefix)
	for i, row := range r.rows {
		if i > 0 {
			text.WriteByte(',')
		}
		text.Write(row)
	}
	text.Write(envelope[len(prefix):])
	if text.Len() > r.budget {
		return "", errResultEncoding
	}
	return text.String(), nil
}
