// Package sqlguard owns the SQL policy: it classifies statements and rejects unsafe input.
package sqlguard

import (
	"regexp"
	"strings"
)

var tableName = regexp.MustCompile(`^[A-Za-z0-9_$]+$`)

// sideEffectReads are valid SELECT syntax but read or write server-side files.
// The check runs on the structure view from scanSQL, so comments and string data
// can neither hide the pattern nor trigger it.
var sideEffectReads = regexp.MustCompile(`(?i)\bINTO\s+(OUTFILE|DUMPFILE)\b|LOAD_FILE\s*\(`)

// Keyword classification is a guardrail; database privileges remain the real write boundary.
var readKeywords = map[string]bool{
	"SELECT":   true,
	"SHOW":     true,
	"DESCRIBE": true,
	"DESC":     true,
	"EXPLAIN":  true,
	"WITH":     true,
}

var writeKeywords = map[string]bool{
	"INSERT":   true,
	"UPDATE":   true,
	"DELETE":   true,
	"REPLACE":  true,
	"CREATE":   true,
	"ALTER":    true,
	"DROP":     true,
	"TRUNCATE": true,
	"RENAME":   true,
}

// stripComments removes comments the way MySQL parses them; string literals are kept.
func stripComments(sql string) string {
	return strings.Join(scanSQL(sql, true).parts, ";")
}

func (s scanned) multipleStatements() bool {
	found := false
	for _, part := range s.parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		if found {
			return true
		}
		found = true
	}
	return false
}

func (a Analysis) IsReadOnly() bool {
	return !a.HasExecutableComment() && readKeywords[keyword(a.strict.parts, 0)] &&
		!a.HasFileAccess() && !a.isExplainAnalyze()
}

func (a Analysis) HasFileAccess() bool {
	return sideEffectReads.MatchString(a.strict.structure) ||
		sideEffectReads.MatchString(a.bare.structure)
}

// Analysis contains the two SQL views with and without backslash escapes.
// The server's sql_mode is unknown, so the policy checks both where needed.
type Analysis struct {
	strict scanned
	bare   scanned
}

func Analyze(sql string) Analysis {
	return Analysis{
		strict: scanSQL(sql, true),
		bare:   scanSQL(sql, false),
	}
}

func (a Analysis) HasExecutableComment() bool {
	return a.strict.exec || a.bare.exec
}

func (a Analysis) HasMultipleStatements() bool {
	return a.strict.multipleStatements()
}

func (a Analysis) FirstKeyword() string {
	return keyword(a.strict.parts, 0)
}

func (a Analysis) IsWrite() bool {
	return writeKeywords[keyword(a.strict.parts, 0)]
}

func (a Analysis) isExplainAnalyze() bool {
	return keyword(a.strict.parts, 0) == "EXPLAIN" && keyword(a.strict.parts, 1) == "ANALYZE"
}

// Table identifiers cannot be parameterized, so they must be checked before interpolation.
func ValidTableName(name string) bool {
	return tableName.MatchString(name)
}

// scanned is the MySQL-parsed view of the SQL text.
type scanned struct {
	parts     []string // statements: comments removed, string literals kept
	structure string   // one text: comments removed, string contents blanked, "/*! */" bodies kept
	exec      bool     // a "/*! ... */" comment appeared outside strings
}

// scanSQL walks the text the way MySQL tokenizes it: "--" (with a space) and "#"
// start line comments, "/* */" comments are removed, "/*! ... */" bodies are kept
// as SQL, and quoted tokens are consumed as units. backslashEscape selects between
// the server's two string-literal grammars.
func scanSQL(sql string, backslashEscape bool) scanned {
	var preserved, structure strings.Builder
	s := scanned{parts: make([]string, 0, 1)}
	inExec := false
	// Comments are token separators for MySQL: every skipped span leaves one space behind,
	// so "INTO/*c*/OUTFILE" can neither merge into "INTOOUTFILE" nor glue other keywords.
	gap := func() {
		preserved.WriteByte(' ')
		structure.WriteByte(' ')
	}
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			i = copyToken(&preserved, &structure, sql, i, c != '`', backslashEscape)
		case c == '#':
			i = skipLine(sql, i)
			gap()
		case strings.HasPrefix(sql[i:], "--"):
			// MySQL treats "--" as a comment only when whitespace or a control character follows.
			if i+2 == len(sql) || sql[i+2] <= ' ' {
				i = skipLine(sql, i)
				gap()
			} else {
				preserved.WriteString(sql[i : i+2])
				structure.WriteString(sql[i : i+2])
				i += 2
			}
		case strings.HasPrefix(sql[i:], "/*"):
			if i+2 < len(sql) && sql[i+2] == '!' {
				// The body is SQL: keep scanning it, remembering where it came from.
				s.exec = true
				inExec = true
				i += 3
				for i < len(sql) && sql[i] >= '0' && sql[i] <= '9' {
					i++
				}
				gap()
				continue
			}
			if end := strings.Index(sql[i+2:], "*/"); end >= 0 {
				i += end + 4
			} else {
				i = len(sql)
			}
			gap()
		case inExec && strings.HasPrefix(sql[i:], "*/"):
			inExec = false
			i += 2
			gap()
		case c == ';':
			s.parts = append(s.parts, preserved.String())
			preserved.Reset()
			structure.WriteByte(';')
			i++
		default:
			preserved.WriteByte(c)
			structure.WriteByte(c)
			i++
		}
	}
	s.parts = append(s.parts, preserved.String())
	s.structure = structure.String()
	return s
}

// keyword returns the index-th whitespace-separated word of the preserved statements,
// so "EXPLAIN" and its second word can be checked without touching string data.
func keyword(parts []string, index int) string {
	for field := range strings.FieldsSeq(strings.Join(parts, ";")) {
		if index == 0 {
			return strings.ToUpper(strings.Trim(field, "(`\""))
		}
		index--
	}
	return ""
}

// copyToken copies the quoted token at sql[i] into both views; when blank is true
// the token's contents stay out of the structure view because they are data, not SQL.
// With backslashEscape the "\”" pair keeps the string open; without it the quote closes.
func copyToken(preserved, structure *strings.Builder, sql string, i int, blank, backslashEscape bool) int {
	quote := sql[i]
	preserved.WriteByte(quote)
	structure.WriteByte(quote)
	for i++; i < len(sql); i++ {
		c := sql[i]
		preserved.WriteByte(c)
		switch {
		case backslashEscape && c == '\\' && quote != '`' && i+1 < len(sql):
			preserved.WriteByte(sql[i+1])
			i++
		case c == quote && i+1 < len(sql) && sql[i+1] == quote:
			// A doubled quote is part of the token.
			preserved.WriteByte(sql[i+1])
			i++
		case c == quote:
			structure.WriteByte(quote)
			return i + 1
		case !blank:
			structure.WriteByte(c)
		}
	}
	structure.WriteByte(quote)
	return i
}

// skipLine moves past the line comment that starts at sql[i].
func skipLine(sql string, i int) int {
	if end := strings.IndexByte(sql[i:], '\n'); end >= 0 {
		return i + end + 1
	}
	return len(sql)
}
