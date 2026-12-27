// Package sqlpolicy owns the SQL policy: it parses each statement and decides
// whether a tool may run it.
package sqlpolicy

import (
	"strings"

	"github.com/pingcap/tidb/pkg/parser"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/mysql"
	// The parser panics without this driver: it registers the value constructors.
	_ "github.com/pingcap/tidb/pkg/parser/test_driver"
)

// MaxTextBytes is the largest statement text the policy accepts.
const MaxTextBytes = 1 << 20

// Rejection categories. They appear in tool responses and in audit events.
const (
	InvalidInput           = "invalid_input"
	MultiStatementRejected = "multi_statement_rejected"
	UnparseableSQL         = "unparseable_sql"
	CrossDatabaseRejected  = "cross_database_rejected"
	ReadOnlyViolation      = "read_only_violation"
	DangerousWriteRejected = "dangerous_write_rejected"
)

// Risk levels, from least to most severe. A statement outside all three
// levels has an empty risk and is never allowed.
const (
	RiskReadOnly  = "read_only"
	RiskWrite     = "write"
	RiskDangerous = "dangerous"
)

// Rejection messages are fixed text; none of them contains statement text.
const (
	msgRequired     = "sql is required"
	msgOneStatement = "only one statement is allowed"
	msgSyntax       = "statement is not valid MySQL syntax or is not supported"
	msgTooLarge     = "statement exceeds the supported size limit"
	msgFile         = "LOAD_FILE() and INTO OUTFILE/DUMPFILE are not supported"
	msgCrossDB      = "statement accesses a database other than the configured one; enable cross_database to allow it"
	msgUnsupported  = "this statement type is not supported by any capability"
	msgReadOnly     = "only read-only statements are accepted"
	msgWriteOnly    = "execute accepts write statements only"
	msgDangerous    = "statement is high-risk and requires capabilities.dangerous_write = true"
	msgNoExplain    = "explain accepts a read-only statement only, without its own EXPLAIN"
)

// Tools that send SQL to the database.
const (
	Query   = "query"
	Execute = "execute"
	Explain = "explain"
)

// Policy is what a group of SQL tools runs with.
type Policy struct {
	DangerousWrite bool   // lets the execute tool run high-risk statements
	CrossDatabase  bool   // lets statements name databases other than Database
	Database       string // the database statements are limited to
}

// Rejection explains why a statement was refused.
type Rejection struct {
	Category string
	Message  string
}

// Decision is the result of looking at one statement.
type Decision struct {
	Operation string     // audit label of the statement type
	Risk      string     // risk level, or empty when the statement has none
	Reject    *Rejection // nil when the statement is allowed
}

// Inspect parses and classifies sql without judging whether a tool may run it.
func Inspect(sql string) Decision {
	d, _ := inspect(sql)
	return d
}

// inspect classifies sql and also returns the facts behind the decision.
func inspect(sql string) (Decision, statementFacts) {
	if sql == "" {
		return Decision{Reject: &Rejection{InvalidInput, msgRequired}}, statementFacts{}
	}
	if len(sql) > MaxTextBytes {
		return reject(UnparseableSQL, msgTooLarge), statementFacts{}
	}
	trees := parseTrees(sql)
	if len(trees) == 0 {
		return reject(UnparseableSQL, msgSyntax), statementFacts{}
	}
	for _, tree := range trees {
		if len(tree) != 1 {
			return reject(MultiStatementRejected, msgOneStatement), statementFacts{}
		}
	}
	facts := classify(trees[0][0])
	for _, tree := range trees[1:] {
		facts = facts.merge(classify(tree[0]))
	}
	return Decision{Operation: facts.operation, Risk: facts.risk}, facts
}

// Decide judges whether a tool may run sql. When several rules are broken,
// the first one in this order is reported.
func (p Policy) Decide(tool, sql string) Decision {
	d, facts := inspect(sql)
	if d.Reject != nil {
		return d
	}
	if tool == Execute && facts.file {
		return refused(d, InvalidInput, msgFile)
	}
	if !p.CrossDatabase && p.namesOtherDatabase(facts.databases) {
		return refused(d, CrossDatabaseRejected, msgCrossDB)
	}
	switch {
	case tool == Explain && (d.Operation == opExplain || d.Operation == opExplainAnalyze):
		return refused(d, ReadOnlyViolation, msgNoExplain)
	case tool != Execute && (d.Risk != RiskReadOnly || d.Operation == opExplainAnalyze):
		return refused(d, ReadOnlyViolation, msgReadOnly)
	case tool == Execute && d.Risk == "":
		return refused(d, ReadOnlyViolation, msgUnsupported)
	case tool == Execute && d.Risk == RiskReadOnly:
		return refused(d, ReadOnlyViolation, msgWriteOnly)
	case tool == Execute && d.Risk == RiskDangerous && !p.DangerousWrite:
		return refused(d, DangerousWriteRejected, msgDangerous)
	}
	return d
}

// refused keeps the classification and adds the reason the tool may not run
// the statement.
func refused(d Decision, category, message string) Decision {
	d.Reject = &Rejection{category, message}
	return d
}

// namesOtherDatabase reports whether a statement names a database other than
// the configured one. information_schema is a catalog rather than a user
// database, and MySQL accepts its name in any case.
func (p Policy) namesOtherDatabase(databases []string) bool {
	for _, name := range databases {
		if name != p.Database && !strings.EqualFold(name, "information_schema") {
			return true
		}
	}
	return false
}

// reject describes input that was refused before it could be classified, so
// it has no risk level and no more specific label than OTHER.
func reject(category, message string) Decision {
	return Decision{Operation: "OTHER", Reject: &Rejection{category, message}}
}

// parseTrees parses sql once per string-escape mode the server may use and
// returns the statement list of each mode that parses it. A mode in which the
// text is not valid SQL is left out: a server in that mode rejects the text
// itself, so it cannot run anything there.
func parseTrees(sql string) (trees [][]ast.StmtNode) {
	modes := []mysql.SQLMode{0}
	if strings.Contains(sql, `\`) {
		modes = append(modes, mysql.ModeNoBackslashEscapes)
	}
	for _, mode := range modes {
		p := parser.New()
		p.SetSQLMode(mode)
		stmts, _, err := p.ParseSQL(sql)
		if err == nil && len(stmts) > 0 {
			trees = append(trees, stmts)
		}
	}
	return trees
}
