package tools

import (
	"context"
	"errors"

	"github.com/guosgbin/dblens-mcp/internal/sqlguard"
)

// validateReadSQL is shared by query and explain: both run only one read-only statement.
func validateReadSQL(sql sqlguard.Analysis) (string, error) {
	// MySQL executes the body of "/*! */", so the checks below could not see inside it.
	if sql.HasExecutableComment() {
		return "invalid_input", errors.New("executable comments (/*! ... */) are not supported")
	}
	if sql.HasMultipleStatements() {
		return "multi_statement_rejected", errors.New("only one statement is allowed")
	}
	if !sql.IsReadOnly() {
		return "read_only_violation", errors.New("only read-only statements are accepted")
	}
	return "", nil
}

func validateWriteSQL(sql sqlguard.Analysis) (string, error) {
	if sql.HasMultipleStatements() {
		return "multi_statement_rejected", errors.New("only one statement is allowed")
	}
	// The contract rejects executable comments and server-side file access for every tool.
	if sql.HasExecutableComment() {
		return "invalid_input", errors.New("executable comments (/*! ... */) are not supported")
	}
	if sql.HasFileAccess() {
		return "invalid_input", errors.New("LOAD_FILE() and INTO OUTFILE/DUMPFILE are not supported")
	}
	if !sql.IsWrite() {
		return "read_only_violation", errors.New("execute accepts write statements only")
	}
	return "", nil
}

func validateExplainSQL(sql sqlguard.Analysis) (string, error) {
	if category, err := validateReadSQL(sql); err != nil {
		return category, err
	}
	if sql.FirstKeyword() == "EXPLAIN" {
		return "read_only_violation", errors.New("explain accepts a read-only statement only, without its own EXPLAIN")
	}
	return "", nil
}

// Check and classify the SQL together after argument binding.
func validateSQL(ctx context.Context, tool string, sql string) (string, error) {
	if sql == "" {
		return "invalid_input", errors.New("sql is required")
	}
	analysis := sqlguard.Analyze(sql)
	switch tool {
	case toolExecute:
		return validateWriteSQL(analysis)
	case toolExplain:
		return validateExplainSQL(analysis)
	default:
		return validateReadSQL(analysis)
	}
}
