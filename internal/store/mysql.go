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
	DB      *sql.DB
	MaxRows int
	Timeout time.Duration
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
	return &Store{DB: sdb, MaxRows: cfg.Limits.MaxRows, Timeout: timeout}, nil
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
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	result, truncated, err := scanRows(rows, limit)
	rows.Close()
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return result, truncated, nil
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

func scanRows(rows *sql.Rows, maxRows int) ([]map[string]any, bool, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, false, err
	}
	result := make([]map[string]any, 0)
	for rows.Next() {
		// Stop at the limit so one result set cannot grow memory without bound.
		if len(result) >= maxRows {
			return result, true, nil
		}
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, false, err
		}
		row := make(map[string]any, len(columns))
		used := make(map[string]struct{}, len(columns))
		for i, name := range columns {
			// Duplicate column names would overwrite each other in a JSON object.
			key := uniqueName(used, name)
			used[key] = struct{}{}
			row[key] = normalize(values[i])
		}
		result = append(result, row)
	}
	return result, false, rows.Err()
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
