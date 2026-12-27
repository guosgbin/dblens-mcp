// Package store owns MySQL access: connection setup, read-only queries and write execution.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/guosgbin/dblens-mcp/internal/config"
)

type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type Store struct {
	DB       *sql.DB
	MaxRows  int
	Timeout  time.Duration
	Database string // Database is the default database of the connection.
}

func Open(cfg *config.Config, dial DialFunc) (*Store, error) {
	mc, err := MySQLConfig(cfg)
	if err != nil {
		return nil, err
	}
	// Injecting the dialer avoids a global driver-level registration.
	if dial != nil {
		mc.DialFunc = dial
	}
	connector, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, err
	}
	sdb := sql.OpenDB(connector)
	sdb.SetMaxOpenConns(cfg.Limits.PoolMaxConnections)
	timeout, _ := time.ParseDuration(cfg.Limits.QueryTimeout)
	return &Store{
		DB:       sdb,
		MaxRows:  cfg.Limits.MaxRows,
		Timeout:  timeout,
		Database: mc.DBName,
	}, nil
}

func (s *Store) Close() error {
	return s.DB.Close()
}

func (s *Store) ReadQuery(ctx context.Context, query string) ([]map[string]any, bool, error) {
	return s.ReadQueryWithLimit(ctx, s.MaxRows, query)
}

// ReadQueryWithLimit runs a read-only query with bound arguments and an explicit row limit;
// the context drives the timeout and works with SSH tunnels.
func (s *Store) ReadQueryWithLimit(ctx context.Context, limit int, query string, args ...any) ([]map[string]any, bool, error) {
	result := make([]map[string]any, 0)
	truncated, err := s.ReadRows(ctx, limit, query, func(cols []Column, values []any) (bool, error) {
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			row[c.Name] = values[i]
		}
		result = append(result, row)
		return true, nil
	}, args...)
	if err != nil {
		return nil, false, err
	}
	return result, truncated, nil
}

// Column describes one result column in original order, with a unique JSON key.
type Column struct {
	Name string
	Text bool
}

// ReadRows lends each row to consume until it returns. Returning false stops
// consumption without probing another row. The result flag only reports a
// confirmed extra row beyond limit, not a stop requested by consume.
func (s *Store) ReadRows(ctx context.Context, limit int, query string,
	consume func([]Column, []any) (bool, error), args ...any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	truncated, err := scanRows(rows, limit, consume)
	// Close before Commit, and keep its own error even if scanning failed.
	closeErr := rows.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	// A clean scan still loses if the context was cancelled.
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return truncated, nil
}

func (s *Store) Exec(ctx context.Context, query string) (int64, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	res, err := s.DB.ExecContext(ctx, query)
	if err != nil {
		return 0, 0, err
	}
	affected, _ := res.RowsAffected()
	lastID, _ := res.LastInsertId()
	return affected, lastID, nil
}

func scanRows(rows *sql.Rows, limit int, consume func([]Column, []any) (bool, error)) (bool, error) {
	types, err := rows.ColumnTypes()
	if err != nil {
		return false, err
	}
	// Minimal column view used by the consumer; text columns get truncated later.
	cols := make([]Column, len(types))
	// Names already assigned, so duplicate column names stay distinct.
	taken := make(map[string]struct{}, len(types))
	// Scan writes through dest into values; both are reused per row, so consume must not retain them.
	values := make([]any, len(types))
	dest := make([]any, len(types))

	for i, col := range types {
		name := uniqueName(taken, col.Name())
		taken[name] = struct{}{}
		cols[i].Name = name
		switch col.DatabaseTypeName() {
		case "CHAR", "VARCHAR", "TEXT", "TINYTEXT", "MEDIUMTEXT", "LONGTEXT", "ENUM", "SET", "JSON":
			cols[i].Text = true
		}
		dest[i] = &values[i]
	}

	for n := 0; rows.Next(); n++ {
		if n >= limit {
			return true, rows.Err()
		}
		if err := rows.Scan(dest...); err != nil {
			return false, err
		}
		for i, v := range values {
			values[i] = normalize(v)
		}
		more, err := consume(cols, values)
		if err != nil {
			return false, err
		}
		if !more {
			break
		}
	}
	return false, rows.Err()
}

func normalize(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// uniqueName disambiguates duplicate column names: id, id_2, id_3, ... so no value is lost.
func uniqueName(taken map[string]struct{}, name string) string {
	if _, exists := taken[name]; !exists {
		return name
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s_%d", name, n)
		if _, exists := taken[candidate]; !exists {
			return candidate
		}
	}
}
