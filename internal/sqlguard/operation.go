package sqlguard

import "strings"

// Operation reports a fixed audit label from the two lexical views.
// Neither the label nor uncertainty about it changes the execution policy.
func (a Analysis) Operation() string {
	if a.HasExecutableComment() || a.HasMultipleStatements() || a.bare.multipleStatements() {
		return "OTHER"
	}
	first, rest := operationWord(a.strict.structure)
	switch first {
	case "DESC", "DESCRIBE":
		return "DESCRIBE"
	case "EXPLAIN":
		if second, _ := operationWord(rest); second == "ANALYZE" {
			return "EXPLAIN_ANALYZE"
		}
		return "EXPLAIN"
	case "SELECT":
		return "SELECT"
	case "SHOW":
		return "SHOW"
	case "INSERT":
		return "INSERT"
	case "UPDATE":
		return "UPDATE"
	case "DELETE":
		return "DELETE"
	case "REPLACE":
		return "REPLACE"
	case "CREATE":
		return "CREATE"
	case "ALTER":
		return "ALTER"
	case "DROP":
		return "DROP"
	case "TRUNCATE":
		return "TRUNCATE"
	case "RENAME":
		return "RENAME"
	default:
		return "OTHER"
	}
}

// A statement keyword is an unquoted ASCII word. Identifiers such as
// SELECT_col and SELECT$ must not be confused with the keyword.
func operationWord(s string) (word, rest string) {
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 && (c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'):
			return "", s
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9', c == '_', c == '$', c >= 0x80:
			return "", s
		default:
			return strings.ToUpper(s[:i]), s[i:]
		}
	}
	return strings.ToUpper(s), ""
}
