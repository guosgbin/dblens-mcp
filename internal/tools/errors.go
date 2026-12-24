package tools

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/go-sql-driver/mysql"
)

// NotFoundError marks a user-visible miss (table not found). The name is the
// caller's own input, not database data, so echoing it stays within the
// redaction rules; the generic database_error would hide a trivial mistake.
type NotFoundError struct {
	Kind string // "table"
	Name string
}

func (e *NotFoundError) Error() string {
	return e.Kind + " " + strconv.Quote(e.Name) + " not found"
}

// Classify the actual cause, not a context that might have been canceled during
// cleanup. Driver messages may contain credentials, SQL or data values.
func databaseDiagnostic(err error) (string, string) {
	var dbErr *mysql.MySQLError
	var network net.Error
	var nf *NotFoundError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled", "request cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "query_timeout", "query deadline exceeded"
	case errors.As(err, &nf):
		return "not_found", nf.Error()
	case errors.As(err, &dbErr):
		code, hint := "database_error", "statement failed"
		switch dbErr.Number {
		case 1792:
			code, hint = "read_only_violation", "statement not allowed in a read-only transaction"
		case 1054:
			hint = "unknown column; check column names and aliases"
		case 1064:
			hint = "syntax error; check SQL syntax"
		case 1146:
			hint = "table not found; check table name"
		case 1062:
			hint = "duplicate entry for a unique key"
		case 1045:
			hint = "access denied; check database credentials"
		}
		return code, fmt.Sprintf("MySQL %d: %s", dbErr.Number, hint)
	case errors.As(err, &network), errors.Is(err, driver.ErrBadConn), errors.Is(err, sql.ErrConnDone), errors.Is(err, mysql.ErrInvalidConn):
		return "database_error", "database connection failed"
	default:
		return "database_error", "database operation failed"
	}
}
