package audit

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// ToolCall is the audit lifecycle of one tool call. It lives in the audit
// package so the transport wrapper only adapts SDK types and never decides
// what to record.
type ToolCall struct {
	attempt *attempt
	tool    string
	op      string
	risk    string
}

// BeginToolCall opens one audit attempt directly from the SDK request. A nil
// recorder or a stopping recorder yields a no-op ToolCall; the caller still
// runs the tool.
func BeginToolCall(rec *Recorder, ctx context.Context, req mcp.CallToolRequest) *ToolCall {
	sql, _ := req.GetArguments()["sql"].(string)
	tool := req.Params.Name
	op, risk := classifyCall(tool, sql)
	tc := &ToolCall{tool: tool, op: op, risk: risk}
	if rec == nil {
		return tc
	}
	client := ""
	if session, ok := server.ClientSessionFromContext(ctx).(server.SessionWithClientInfo); ok {
		client = clientName(session.GetClientInfo().Name)
	}
	tc.attempt = rec.begin(tc.tool, client)
	if tc.attempt.ticket.recordSQL {
		tc.attempt.ticket.sql = sql
	}
	return tc
}

// Finish records the final outcome directly from the SDK result. It is safe
// to call more than once and from a deferred panic handler.
func (tc *ToolCall) Finish(result *mcp.CallToolResult) {
	if tc == nil || tc.attempt == nil {
		return
	}
	text := ""
	isError := false
	if result != nil {
		isError = result.IsError
		if len(result.Content) > 0 {
			if c, ok := mcp.AsTextContent(result.Content[0]); ok {
				text = c.Text
			}
		}
	}
	tc.attempt.finish(outcomeFrom(tc.tool, tc.op, tc.risk, text, isError))
}

// FailPanic records an internal_error while preserving the operation label.
func (tc *ToolCall) FailPanic() {
	if tc == nil || tc.attempt == nil {
		return
	}
	tc.attempt.finish(outcome{
		Operation: safeOperation(tc.op),
		Error:     "internal_error",
	})
}

// classifyCall derives the bounded SQL label and risk level for a tool call
// with the same classification the tool layer bases its decision on.
func classifyCall(tool, sql string) (op, risk string) {
	switch tool {
	case "explain":
		// The tool runs EXPLAIN ANALYZE over the caller's statement, so the
		// label is fixed and the risk is that of the statement itself.
		return "EXPLAIN_ANALYZE", sqlpolicy.Inspect(sql).Risk
	case "query", "execute":
		d := sqlpolicy.Inspect(sql)
		return d.Operation, d.Risk
	}
	return "", ""
}

// outcomeFrom builds the audit outcome from a tool result's text and error
// flag. Only bounded fields cross into the audit record.
func outcomeFrom(tool, op, level, text string, isError bool) outcome {
	out := outcome{
		Operation: safeOperation(op),
		SQLRisk:   risk(level),
		Error:     "internal_error",
	}
	if isError {
		out.Error = safeErrorCode(wireCategory(text))
		return out
	}
	switch tool {
	case "query":
		var r struct {
			RowCount  *int64   `json:"row_count"`
			Truncated *bool    `json:"truncated"`
			Reasons   []string `json:"truncation_reasons"`
			CellCount int      `json:"truncated_cell_count"`
		}
		if json.Unmarshal([]byte(text), &r) != nil || r.RowCount == nil || r.Truncated == nil {
			// Reject the audit event rather than inventing a tool failure.
			return outcome{}
		}
		out.Rows = *r.RowCount
		out.Truncated = *r.Truncated
		out.ResponseBytes = len(text)
		out.Reasons = r.Reasons
		out.CellCount = r.CellCount
		if out.Reasons == nil {
			out.Reasons = []string{}
		}
	case "execute":
		var r struct {
			RowsAffected int64 `json:"rows_affected"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = r.RowsAffected
		}
	case "explain":
		var r struct {
			Plan []any `json:"plan"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = int64(len(r.Plan))
		}
	case "list_tables":
		var r struct {
			Tables []any `json:"tables"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = int64(len(r.Tables))
		}
	case "describe_table":
		var r struct {
			Columns []any `json:"columns"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = int64(len(r.Columns))
		}
	case "search_schema":
		var r struct {
			Matches []any `json:"matches"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = int64(len(r.Matches))
		}
	case "get_schema_context":
		var r struct {
			Tables []any `json:"tables"`
		}
		if json.Unmarshal([]byte(text), &r) == nil {
			out.Rows = int64(len(r.Tables))
		}
	}
	out.OK = true
	out.Error = ""
	return out
}

func wireCategory(text string) string {
	if !strings.HasPrefix(text, "[") {
		return "internal_error"
	}
	end := strings.Index(text, "]")
	if end < 1 {
		return "internal_error"
	}
	return text[1:end]
}
