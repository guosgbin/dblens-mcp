// Package audit owns the local audit format and private run files. It accepts
// bounded metadata only, never SQL, request bodies, results or error objects.
package audit

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
)

const currentVersion = 3

const timestampLayout = "2006-01-02T15:04:05.000Z"

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var labelPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
var errInvalidEvent = errors.New("invalid audit event")

// outcome contains only the classification made by the caller. A nonempty
// Operation means SQL was available; early rejections must leave it empty.
type outcome struct {
	Operation     operation
	Rows          int64
	OK            bool
	Truncated     bool
	ResponseBytes int
	Reasons       []string
	CellCount     int
	SQLRisk       risk
	Error         errorCode
}

func (o outcome) validForTool(tool string) bool {
	if !labelPattern.MatchString(tool) || o.Rows < 0 {
		return false
	}
	if o.OK {
		if o.Error != "" || tool == unknown {
			return false
		}
	} else if !o.Error.valid() || o.Rows != 0 {
		return false
	}
	if tool == "query" && o.OK {
		if o.ResponseBytes < 1 || o.ResponseBytes > 16<<20 || o.Reasons == nil || o.Truncated != (len(o.Reasons) > 0) || o.CellCount < 0 {
			return false
		}
		// Strictly increasing ranks reject unknown, repeated and reordered reasons.
		last := 0
		hasCells := false
		for _, reason := range o.Reasons {
			rank := 0
			switch reason {
			case "rows":
				rank = 1
			case "cell_chars":
				rank = 2
				hasCells = true
			case "result_bytes":
				rank = 3
			}
			if rank <= last {
				return false
			}
			last = rank
		}
		if hasCells != (o.CellCount > 0) || hasCells && o.Rows == 0 {
			return false
		}
	} else if o.Truncated || o.ResponseBytes != 0 || o.Reasons != nil || o.CellCount != 0 {
		return false
	}
	if !o.SQLRisk.valid() {
		return false
	}
	// Bound SQL is required for successful SQL tools and optional for failed
	// calls. Lookup failures and metadata tools cannot establish SQL intent.
	switch tool {
	case "query", "execute", "explain":
		if o.Operation == "" {
			return !o.OK && o.SQLRisk == ""
		}
		if o.Error == "unknown_tool" || o.Error == "tool_disabled" {
			return false
		}
		// A successful call passed the SQL policy, so its risk level is known.
		if o.OK && o.SQLRisk == "" {
			return false
		}
		if tool == "explain" {
			return o.Operation == "EXPLAIN_ANALYZE"
		}
		return o.Operation.valid()
	default:
		return o.Operation == "" && o.SQLRisk == ""
	}
}

// event is the closed v3 wire format. A nil Truncated means not applicable,
// whereas a successful query must explicitly encode even a false value.
type event struct {
	V             int       `json:"v"`
	Timestamp     string    `json:"timestamp"`
	RunID         string    `json:"run_id"`
	Seq           uint64    `json:"seq"`
	Client        string    `json:"client"`
	Source        string    `json:"source"`
	Tool          string    `json:"tool"`
	Operation     operation `json:"operation,omitempty"`
	SQLRisk       risk      `json:"sql_risk,omitempty"`
	SQL           string    `json:"sql,omitempty"`
	RecordSQL     bool      `json:"record_sql,omitempty"`
	Rows          int64     `json:"rows"`
	DurationMS    int64     `json:"duration_ms"`
	OK            bool      `json:"ok"`
	Truncated     *bool     `json:"truncated,omitempty"`
	ResponseBytes int       `json:"response_bytes,omitempty"`
	Reasons       []string  `json:"truncation_reasons,omitzero"`
	CellCount     *int      `json:"truncated_cell_count,omitempty"`
	Error         errorCode `json:"error,omitempty"`
}

func isSQLTool(tool string) bool {
	return tool == "query" || tool == "execute" || tool == "explain"
}

func (e event) valid() bool {
	if e.V != currentVersion || e.Seq == 0 || e.DurationMS < 0 || !runIDPattern.MatchString(e.RunID) {
		return false
	}
	if !validClient(e.Client) || !labelPattern.MatchString(e.Source) {
		return false
	}
	if len(e.Timestamp) != len(timestampLayout) || e.Timestamp[19] != '.' {
		return false
	}
	if _, err := time.Parse(timestampLayout, e.Timestamp); err != nil {
		return false
	}
	if e.SQL != "" && (!e.RecordSQL || !isSQLTool(e.Tool) || len(e.SQL) > sqlpolicy.MaxTextBytes) {
		return false
	}
	if e.RecordSQL && !isSQLTool(e.Tool) {
		return false
	}
	queryOK := e.Tool == "query" && e.OK
	if (e.Truncated != nil) != queryOK || (e.CellCount != nil) != queryOK {
		return false
	}
	o := outcome{
		Operation:     e.Operation,
		Rows:          e.Rows,
		OK:            e.OK,
		Error:         e.Error,
		ResponseBytes: e.ResponseBytes,
		Reasons:       e.Reasons,
		SQLRisk:       e.SQLRisk,
	}
	if queryOK {
		o.Truncated = *e.Truncated
		o.CellCount = *e.CellCount
	}
	return o.validForTool(e.Tool)
}

// Keep the wire layout under event's control without recursively invoking
// MarshalJSON when encoding into the consumer's own line buffer.
type wireEvent event

func (e event) MarshalJSON() ([]byte, error) {
	if !e.valid() {
		return nil, errInvalidEvent
	}
	return json.Marshal(wireEvent(e))
}
