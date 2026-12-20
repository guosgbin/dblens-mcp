package tools

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"

	"github.com/go-sql-driver/mysql"
)

// category maps a database failure to the error categories of the tool contract.
func category(err error) string {
	var dbErr *mysql.MySQLError
	if errors.As(err, &dbErr) && dbErr.Number == 1792 {
		// MySQL refused the statement because the tool opened a read-only transaction.
		return "read_only_violation"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "query_timeout"
	}
	return "database_error"
}

// Classify the returned cause, not the request context (which may already
// have been cancelled during cleanup) or text supplied by the database.
func auditCategory(err error) string {
	var op *net.OpError
	var dns *net.DNSError
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "query_timeout"
	case errors.Is(err, driver.ErrBadConn),
		errors.Is(err, sql.ErrConnDone),
		errors.Is(err, mysql.ErrInvalidConn),
		errors.As(err, &op),
		errors.As(err, &dns):
		return "connection_error"
	default:
		return category(err)
	}
}
