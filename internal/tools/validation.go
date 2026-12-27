package tools

import (
	"errors"
	"regexp"

	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
)

// ValidIdentifier accepts the quoted-identifier superset that metadata tools
// need: real schemas carry CJK names (订单表) and hyphens (order-table) that a
// search can find but a plain table-name check would reject on drill-down. Backtick,
// quotes and backslash stay rejected so SHOW CREATE TABLE `name` remains
// injection-safe; 64 runes is MySQL's identifier length limit.
var identifierPattern = regexp.MustCompile(`^[\p{L}\p{N}_$-]{1,64}$`)

func ValidIdentifier(name string) bool {
	return identifierPattern.MatchString(name)
}

// validateSQL is the single gate for SQL on its way to the database. The
// policy reads the whole statement and decides before any database access.
func validateSQL(policy sqlpolicy.Policy, tool, sql string) (string, error) {
	decision := policy.Decide(tool, sql)
	if decision.Reject == nil {
		return "", nil
	}
	return decision.Reject.Category, errors.New(decision.Reject.Message)
}
