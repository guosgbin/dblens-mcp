package audit

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const unknown = "unknown"

// clientName returns a bounded display label, never an authenticated identity.
func clientName(name string) string {
	if !validClient(name) {
		return unknown
	}
	return name
}

func validClient(name string) bool {
	if len(name) == 0 || len(name) > 64*utf8.UTFMax || !utf8.ValidString(name) {
		return false
	}
	count := 0
	for _, r := range name {
		count++
		if count > 64 || unicode.IsControl(r) {
			return false
		}
	}
	return strings.TrimSpace(name) != ""
}

type operation string

func (o operation) valid() bool {
	switch o {
	case "SELECT", "SHOW", "DESCRIBE", "EXPLAIN", "EXPLAIN_ANALYZE",
		"INSERT", "UPDATE", "DELETE", "REPLACE", "CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME", "OTHER":
		return true
	}
	return false
}

type errorCode string

func (e errorCode) valid() bool {
	switch e {
	case "invalid_input", "tool_disabled", "unknown_tool", "read_only_violation", "multi_statement_rejected",
		"query_timeout", "cancelled", "connection_error", "database_error", "internal_error", "not_found",
		"unparseable_sql", "cross_database_rejected", "dangerous_write_rejected":
		return true
	}
	return false
}

// risk is the risk level of the statement an SQL tool was asked to run, as
// the SQL policy classified it. It is empty when the statement has no risk
// level or the tool does not run SQL.
type risk string

func (r risk) valid() bool {
	switch r {
	case "", "read_only", "write", "dangerous":
		return true
	}
	return false
}

// safeOperation preserves absence when no SQL intent was established.
func safeOperation(name string) operation {
	if name != "" && !operation(name).valid() {
		return "OTHER"
	}
	return operation(name)
}

// safeErrorCode maps an unrecognized failure to a fixed, non-sensitive code.
func safeErrorCode(code string) errorCode {
	if !errorCode(code).valid() {
		return "internal_error"
	}
	return errorCode(code)
}
