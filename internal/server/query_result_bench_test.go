package mcpserver

import (
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

// Keep this benchmark source-compatible with v0.2.0. Both versions load the
// same legacy config, so each gets its own production defaults.
func BenchmarkQueryResult(b *testing.B) {
	for _, tc := range []struct {
		name              string
		rows, cols, chars int
	}{
		{"Small10", 10, 3, 12},
		{"Normal1000", 1000, 3, 32},
		{"LargeText", 1, 1, 1 << 20},
		{"Wide", 10, 128, 256},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.StopTimer()
			file := filepath.Join(b.TempDir(), "legacy.toml")
			if err := os.WriteFile(file, []byte("[source]\nhost='localhost'\ndatabase='fixture'\n[audit]\ndir='logs'\n"), 0600); err != nil {
				b.Fatal(err)
			}
			cfg, err := config.Load(file)
			if err != nil {
				b.Fatal(err)
			}
			rec, err := audit.NewRecorder(audit.Options{Dir: cfg.Audit.Dir, Source: "benchmark"}, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer rec.Close()
			timeout, err := time.ParseDuration(cfg.Limits.QueryTimeout)
			if err != nil {
				b.Fatal(err)
			}
			st := &store.Store{MaxRows: cfg.Limits.MaxRows, Timeout: timeout}
			srv := NewServer(cfg, st, "benchmark", rec)
			// ListTools returns the raw handler; wrap it exactly once, like the SDK.
			handle := auditMiddleware(rec)(srv.ListTools()["query"].Handler)
			const statement = "SELECT * FROM fixture"
			req := mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "query", Arguments: map[string]any{"sql": statement}}}
			columns := make([]*sqlmock.Column, tc.cols)
			values := make([]driver.Value, tc.cols)
			for i := range columns {
				columns[i] = sqlmock.NewColumn(fmt.Sprintf("col_%d", i)).OfType("LONGTEXT", "")
				values[i] = strings.Repeat("a", tc.chars)
			}
			b.ReportAllocs()
			b.ResetTimer()
			// Iteration zero warms the handler and encoder caches. Fresh mocks avoid
			// retaining consumed rows or scanning prior expectations across iterations.
			for i := 0; i <= b.N; i++ {
				db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
				if err != nil {
					b.Fatal(err)
				}
				st.DB = db
				rows := sqlmock.NewRowsWithColumnDefinition(columns...)
				for range tc.rows {
					rows.AddRow(values...)
				}
				mock.ExpectBegin()
				mock.ExpectQuery(statement).WillReturnRows(rows)
				mock.ExpectCommit()
				mock.ExpectClose()
				if i > 0 {
					b.StartTimer()
				}
				result, err := handle(b.Context(), req)
				b.StopTimer()
				if err != nil || result == nil || result.IsError {
					b.Fatalf("query: %v %v", result, err)
				}
				if err := db.Close(); err != nil {
					b.Fatal(err)
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					b.Fatal(err)
				}
			}
			// Draining the asynchronous audit queue and syncing disk are not timed.
			if err := rec.Close(); err != nil {
				b.Fatal(err)
			}
			if st := rec.Stats(); st.Written != uint64(b.N+1) || st.Lost != 0 {
				b.Fatalf("audit: %+v", st)
			}
		})
	}
}
