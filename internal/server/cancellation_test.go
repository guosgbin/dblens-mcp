package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestToolFailureCategories(t *testing.T) {
	cfg := legacyConfig(t)
	cfg.Capabilities.Write = true
	cfg.Capabilities.ExplainAnalyze = true
	s, mock, rec, dir := fixtureServer(t, cfg)
	w := initializedWire(t, s, rec)
	var want []expected
	for _, tool := range []struct{ name, args, query, op, risk string }{
		{"execute", `{"sql":"UPDATE t SET n=1 WHERE id=1"}`, "UPDATE t SET n=1 WHERE id=1", "UPDATE", "write"},
		{"list_tables", `{}`, "SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin > ? ORDER BY TABLE_NAME LIMIT ?", "", ""},
		{"describe_table", `{"table":"t"}`, "SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin = ? ORDER BY ORDINAL_POSITION", "", ""},
		{"explain", `{"sql":"SELECT 1"}`, "EXPLAIN ANALYZE SELECT 1", "EXPLAIN_ANALYZE", "read_only"},
		{"query", `{"sql":"SELECT 1"}`, "SELECT 1", "SELECT", "read_only"},
	} {
		for _, failure := range []struct {
			err  error
			code string
		}{
			{fmt.Errorf("SECRET: %w", context.Canceled), "cancelled"}, {fmt.Errorf("SECRET: %w", context.DeadlineExceeded), "query_timeout"},
			{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("SECRET user:password@host")}, "database_error"},
			{&mysql.MySQLError{Number: 1054, Message: "SECRET"}, "database_error"},
		} {
			if tool.name == "execute" {
				mock.ExpectExec(tool.query).WillReturnError(failure.err)
			} else {
				mock.ExpectBegin()
				mock.ExpectQuery(tool.query).WillReturnError(failure.err)
				mock.ExpectRollback()
			}
			w.send(t, rpcCall(len(want)+2, tool.name, tool.args))
			text := toolText(t, w.read(t), true)
			if !strings.HasPrefix(text, "["+failure.code+"]") || strings.Contains(text, "SECRET") {
				t.Errorf("%s: unexpected diagnostic %q for %s", tool.name, text, failure.code)
			}
			if _, ok := failure.err.(*mysql.MySQLError); ok && (!strings.Contains(text, "1054") || !strings.Contains(strings.ToLower(text), "unknown column")) {
				t.Errorf("missing useful diagnostic: %s", text)
			}
			want = append(want, expected{tool.name, tool.op, failure.code, 0, nil, tool.risk})
		}
	}
	w.close(t)
	rec.Close()
	assertAuditFile(t, dir, want)
}

func TestStdioCancellation(t *testing.T) {
	for _, id := range []string{`"job"`, `7`, `EOF`} {
		t.Run(id, func(t *testing.T) {
			s, mock, rec, dir := fixtureServer(t, legacyConfig(t))
			entered := make(chan context.Context, 1)
			barrier := make(chan struct{}, 1)
			s.AddNotificationHandler("notifications/barrier", func(context.Context, mcp.JSONRPCNotification) { barrier <- struct{}{} })
			s.Use(func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
				return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					if req.GetString("sql", "") == "SELECT 1" {
						entered <- ctx
						<-ctx.Done()
					}
					return next(ctx, req)
				}
			})
			w := initializedWire(t, s, rec)
			wireID := id
			if id == "EOF" {
				wireID = `9`
			}
			w.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":"query","arguments":{"sql":"SELECT 1","max_rows":1}}}`, wireID))
			var ctx context.Context
			select {
			case ctx = <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("blocked call not started")
			}
			if id != "EOF" {
				w.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"unrelated"}}`)
				mock.ExpectBegin()
				mock.ExpectQuery("SELECT 2").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1).AddRow(2).AddRow(3))
				mock.ExpectCommit()
				w.send(t, rpcCall(10, "query", `{"sql":"SELECT 2","max_rows":2}`))
				if text := toolText(t, w.read(t), false); !strings.Contains(text, `"row_count":2`) || ctx.Err() != nil {
					t.Errorf("concurrent call: %s, blocked context %v", text, ctx.Err())
				}
				w.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%s}}`, id))
				w.send(t, `{"jsonrpc":"2.0","method":"notifications/barrier"}`)
				select {
				case <-barrier:
				case <-time.After(3 * time.Second):
					t.Fatal("notification barrier not reached")
				}
				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatalf("SDK did not forward cancellation for %s", id)
				}
				if got := toolText(t, w.read(t), true); !strings.HasPrefix(got, "[cancelled]") {
					t.Errorf("handler: %s", got)
				}
			}
			w.close(t)
			rec.Close()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("not canceled after EOF: %v", ctx.Err())
			}
			events := auditLines(t, dir)
			n := 1
			if id != "EOF" {
				n = 2
			}
			if len(events) != n || events[n-1]["error"] != "cancelled" {
				t.Errorf("audit: %v", events)
			}
		})
	}
}

func TestQueryFailureRecovery(t *testing.T) {
	s, mock, rec, dir := fixtureServer(t, legacyConfig(t))
	w := initializedWire(t, s, rec)
	var want []expected
	for _, tc := range []struct {
		err  error
		code string
	}{{context.Canceled, "cancelled"}, {context.DeadlineExceeded, "query_timeout"}, {errors.New("read failed"), "database_error"}} {
		for i := 0; i <= 20; i++ {
			rows := sqlmock.NewRows([]string{"n"}).AddRow(1).AddRow(2).AddRow(3)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT n FROM t").WillReturnRows(rows)
			ok := i == 20
			if ok {
				mock.ExpectCommit()
			} else {
				rows.RowError(2, tc.err)
				mock.ExpectRollback()
			}
			w.send(t, rpcCall(2+len(want), "query", `{"sql":"SELECT n FROM t"}`))
			text := toolText(t, w.read(t), !ok)
			if ok {
				trunc := false
				want = append(want, expected{"query", "SELECT", "", 3, &trunc, "read_only"})
			} else {
				if !strings.HasPrefix(text, "["+tc.code+"]") || strings.Contains(text, `"rows"`) {
					t.Fatalf("unexpected partial result: %s", text)
				}
				want = append(want, expected{"query", "SELECT", tc.code, 0, nil, "read_only"})
			}
		}
	}
	w.close(t)
	rec.Close()
	assertAuditFile(t, dir, want)
}
