// Package audit owns the local audit format and private run files. It accepts
// bounded metadata only, never SQL, request bodies, results or error objects.
package audit

import (
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

const timestampLayout = "2006-01-02T15:04:05.000Z"

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var errInvalidEvent = errors.New("invalid audit event")

// outcome contains only the classification made by the caller. A nonempty
// Operation means SQL was available; early rejections must leave it empty.
type outcome struct {
	Operation operation
	Rows      int64
	OK        bool
	Truncated bool
	Error     errorCode
}

func (o outcome) validForTool(tool string) bool {
	if o.Rows < 0 {
		return false
	}
	if o.OK {
		if o.Error != "" || tool == unknown {
			return false
		}
	} else if !o.Error.valid() || o.Rows != 0 {
		return false
	}
	// Bound SQL is required for successful SQL tools and optional for failed
	// calls. Lookup failures and metadata tools cannot establish SQL intent.
	switch tool {
	case "query", "execute", "explain":
		if o.Operation == "" {
			return !o.OK
		}
		if o.Error == "unknown_tool" || o.Error == "tool_disabled" {
			return false
		}
		if tool == "explain" {
			return o.Operation == "EXPLAIN_ANALYZE"
		}
		return o.Operation.valid()
	default:
		return o.Operation == ""
	}
}

// event is the closed v1 wire format. A nil Truncated means not applicable,
// whereas a successful query must explicitly encode even a false value.
type event struct {
	V          int       `json:"v"`
	Timestamp  string    `json:"timestamp"`
	RunID      string    `json:"run_id"`
	Seq        uint64    `json:"seq"`
	Client     string    `json:"client"`
	Source     string    `json:"source"`
	Tool       string    `json:"tool"`
	Operation  operation `json:"operation,omitempty"`
	Rows       int64     `json:"rows"`
	DurationMS int64     `json:"duration_ms"`
	OK         bool      `json:"ok"`
	Truncated  *bool     `json:"truncated,omitempty"`
	Error      errorCode `json:"error,omitempty"`
}

func (e event) valid() bool {
	if e.V != 1 || e.Seq == 0 || e.DurationMS < 0 || !runIDPattern.MatchString(e.RunID) {
		return false
	}
	if !validClient(e.Client) {
		return false
	}
	if len(e.Timestamp) != len(timestampLayout) || e.Timestamp[19] != '.' {
		return false
	}
	if _, err := time.Parse(timestampLayout, e.Timestamp); err != nil {
		return false
	}
	if (e.Truncated != nil) != (e.Tool == "query" && e.OK) {
		return false
	}
	o := outcome{
		Operation: e.Operation,
		Rows:      e.Rows,
		OK:        e.OK,
		Error:     e.Error,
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
