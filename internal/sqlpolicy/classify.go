package sqlpolicy

import (
	"github.com/pingcap/tidb/pkg/parser/ast"
)

// Audit labels of the two EXPLAIN forms. The other labels are spelled like
// the statement keyword they name.
const (
	opExplain        = "EXPLAIN"
	opExplainAnalyze = "EXPLAIN_ANALYZE"
)

// statementFacts is what the syntax tree says about one statement.
type statementFacts struct {
	operation string
	risk      string
	databases []string
	file      bool // reads or writes a file on the server
}

// classify names the statement type, sets its risk level and lists every
// database it names. Server file access and user-variable assignment are
// looked for anywhere in the statement, including the one inside EXPLAIN:
// neither can be judged from the statement alone, so they leave the statement
// without a risk level.
func classify(stmt ast.StmtNode) statementFacts {
	treeScan := newTreeScan(stmt)
	f := statementFacts{
		operation: "OTHER",
		databases: treeScan.databases,
		file:      treeScan.file,
	}
	switch s := stmt.(type) {
	case *ast.SelectStmt, *ast.SetOprStmt:
		f.operation = "SELECT"
		f.risk = RiskReadOnly
	case *ast.ShowStmt:
		f.operation = "SHOW"
		f.risk = RiskReadOnly
	case *ast.ExplainStmt:
		switch {
		case s.Analyze:
			// EXPLAIN ANALYZE runs the inner statement, so it carries that statement's risk.
			f.operation = opExplainAnalyze
			f.risk = classify(s.Stmt).risk
		default:
			if _, isShow := s.Stmt.(*ast.ShowStmt); isShow {
				f.operation = "DESCRIBE"
				f.risk = RiskReadOnly
			} else {
				f.operation = opExplain
				f.risk = RiskReadOnly
			}
		}
	case *ast.InsertStmt:
		if s.IsReplace {
			f.operation = "REPLACE"
			f.risk = RiskDangerous
		} else {
			f.operation = "INSERT"
			f.risk = RiskWrite
			if len(s.OnDuplicate) > 0 || s.Select != nil {
				f.risk = RiskDangerous
			}
		}
	case *ast.UpdateStmt:
		f.operation = "UPDATE"
		f.risk = RiskWrite
		if s.MultipleTable || !singleTable(s.TableRefs) || s.Where == nil || !validPredicate(s.Where) {
			f.risk = RiskDangerous
		}
	case *ast.DeleteStmt:
		f.operation = "DELETE"
		f.risk = RiskWrite
		multiTable := s.IsMultiTable || (s.Tables != nil && len(s.Tables.Tables) > 0) || !singleTable(s.TableRefs)
		if multiTable || s.Where == nil || !validPredicate(s.Where) {
			f.risk = RiskDangerous
		}
	case *ast.CreateTableStmt, *ast.CreateIndexStmt, *ast.CreateViewStmt:
		f.operation = "CREATE"
		f.risk = RiskDangerous
	case *ast.AlterTableStmt:
		f.operation = "ALTER"
		f.risk = RiskDangerous
	case *ast.DropIndexStmt, *ast.DropTableStmt:
		f.operation = "DROP"
		f.risk = RiskDangerous
	case *ast.TruncateTableStmt:
		f.operation = "TRUNCATE"
		f.risk = RiskDangerous
	case *ast.RenameTableStmt:
		f.operation = "RENAME"
		f.risk = RiskDangerous
	}
	if treeScan.file || treeScan.userVar {
		f.risk = ""
	}
	if treeScan.lock || treeScan.namedLock {
		f.risk = worseRisk(f.risk, RiskDangerous)
	}
	return f
}

// merge combines the readings of the same text under two string-escape modes.
// The operation label comes from the default mode, f.
func (f statementFacts) merge(other statementFacts) statementFacts {
	return statementFacts{
		operation: f.operation,
		risk:      worseRisk(f.risk, other.risk),
		databases: append(f.databases, other.databases...),
		file:      f.file || other.file,
	}
}

// worseRisk returns the higher of two risk levels. A statement outside every
// level stays there whatever the other level is.
func worseRisk(a, b string) string {
	switch {
	case a == "" || b == "":
		return ""
	case a == RiskDangerous || b == RiskDangerous:
		return RiskDangerous
	case a == RiskWrite || b == RiskWrite:
		return RiskWrite
	}
	return RiskReadOnly
}

// singleTable reports whether an UPDATE or DELETE targets exactly one named
// table. A join, a second table or a derived table makes it false.
func singleTable(refs *ast.TableRefsClause) bool {
	join := refs.TableRefs
	if join.Right != nil {
		return false
	}
	source, ok := join.Left.(*ast.TableSource)
	return ok && source != nil && isNamedTable(source.Source)
}

func isNamedTable(source ast.ResultSetNode) bool {
	_, ok := source.(*ast.TableName)
	return ok
}

// treeScan collects what matters wherever it appears in a statement.
type treeScan struct {
	databases []string
	file      bool // reads or writes a file on the server
	userVar   bool // assigns a user variable
	lock      bool // takes row locks
	namedLock bool // takes or releases a named lock
}

func newTreeScan(stmt ast.StmtNode) *treeScan {
	s := &treeScan{}
	ast.Walk(stmt, s)
	return s
}

// Enter returns false to keep walking into the node's children.
func (s *treeScan) Enter(n ast.Node) bool {
	switch v := n.(type) {
	case *ast.TableName:
		s.database(v.Schema.O)
	case *ast.FuncCallExpr:
		s.database(v.Schema.O)
		switch v.FnName.L {
		case "load_file":
			s.file = true
		case "get_lock", "release_lock", "release_all_locks":
			s.namedLock = true
		}
	case *ast.VariableExpr:
		if v.Value != nil && !v.IsGlobal && !v.IsSystem {
			s.userVar = true
		}
	case *ast.SelectStmt:
		if v.LockInfo != nil {
			s.lock = true
		}
		if v.SelectIntoOpt != nil {
			s.file = true
		}
	case *ast.ShowStmt:
		s.database(v.DBName)
	}
	return false
}

func (s *treeScan) Leave(ast.Node) bool {
	return true
}

func (s *treeScan) database(name string) {
	if name != "" {
		s.databases = append(s.databases, name)
	}
}
