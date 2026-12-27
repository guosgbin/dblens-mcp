package tools

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/sqlpolicy"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

func TestQueryTimeoutBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, _, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		held, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
		st := &store.Store{DB: db, MaxRows: 1000, Timeout: 10 * time.Second}
		for _, tc := range []struct {
			seconds      int
			parent, want time.Duration
		}{{3, 2, 2}, {3, 12, 3}, {30, 12, 10}, {0, 12, 10}} {
			ctx, cancel := context.WithTimeout(t.Context(), tc.parent*time.Second)
			start := time.Now()
			var seconds *int
			if tc.seconds != 0 {
				seconds = &tc.seconds
			}
			got, err := query(st, 1000, 262144, sqlpolicy.Policy{})(ctx, mcp.CallToolRequest{}, queryReq{SQL: "SELECT 1", TimeoutSecs: seconds})
			cancel()
			if err != nil || !got.IsError || !strings.HasPrefix(got.Content[0].(mcp.TextContent).Text, "[query_timeout]") || time.Since(start) != tc.want*time.Second {
				t.Fatalf("%+v: waited %v, %v %v", tc, time.Since(start), got, err)
			}
		}
	})
}
