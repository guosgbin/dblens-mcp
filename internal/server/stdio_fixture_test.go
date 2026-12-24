package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Replay the fixture with a fresh server, database and pipes. Run sequentially:
// the native SDK shares its stdio session state between listeners in a process.
func TestStdioFixture(t *testing.T) {
	replayStdio(t, func(ctx context.Context, s *server.MCPServer, in io.Reader, out io.Writer) error {
		return server.NewStdioServer(s).Listen(ctx, in, out)
	})
}

type fixtureReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// Group replies by wire ID, keeping both uses of "job" for transport parity.
// Cross-ID order is unspecified.
func replayStdio(t *testing.T, listen func(context.Context, *server.MCPServer, io.Reader, io.Writer) error) map[string][]fixtureReply {
	t.Helper()
	data, err := os.ReadFile("testdata/stdio.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	// Preserve frame boundaries, but deliver the final ping by EOF alone.
	frames := bytes.SplitAfter(bytes.TrimRight(data, "\r\n"), []byte("\n"))
	if len(frames) != 9 {
		t.Fatalf("got %d fixture frames, want 9", len(frames))
	}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT 1 AS n").WillReturnRows(sqlmock.NewRows([]string{"n"}).AddRow(1))
	mock.ExpectCommit()
	s := NewServer(legacyConfig(t), &store.Store{DB: db, MaxRows: 10, Timeout: time.Second}, "fixture", nil)
	var initialized atomic.Int32
	s.AddNotificationHandler("notifications/initialized", func(context.Context, mcp.JSONRPCNotification) {
		initialized.Add(1)
	})

	// Hold the successful query while the rejection paths run, without sleeps.
	entered, release := make(chan struct{}), make(chan struct{})
	s.Use(func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if req.GetArguments()["sql"] == "SELECT 1 AS n" {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return next(ctx, req)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	in, send := io.Pipe()
	out, write := io.Pipe()
	defer send.Close()
	defer out.Close()
	stop := context.AfterFunc(ctx, func() {
		in.CloseWithError(ctx.Err())
		write.CloseWithError(ctx.Err())
	})
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- listen(ctx, s, in, write)
		write.Close()
		in.Close()
	}()

	reader := bufio.NewReader(out)
	replies := make(map[string][]fixtureReply)
	sendFrame := func(n int) {
		t.Helper()
		if _, err := send.Write(frames[n]); err != nil {
			t.Fatalf("send frame %d: %v", n, err)
		}
	}
	readBatch := func(ids ...string) {
		t.Helper()
		for len(ids) > 0 {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatalf("waiting for IDs %v: %v", ids, err)
			}
			var r fixtureReply
			if err := json.Unmarshal(line, &r); err != nil || r.JSONRPC != "2.0" || (r.Result == nil) == (r.Error == nil) {
				t.Fatalf("invalid JSON-RPC response: %s", line)
			}
			id := string(r.ID)
			i := slices.Index(ids, id)
			if i < 0 {
				t.Fatalf("unexpected or duplicate response, waiting for %v: %s", ids, line)
			}
			ids = slices.Delete(ids, i, i+1)
			replies[id] = append(replies[id], r)
		}
	}
	sendFrame(0)
	readBatch("1")
	sendFrame(1) // notification: no response
	sendFrame(2)
	readBatch("2")
	sendFrame(3)
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("query did not reach the blocking point")
	}
	for n := 4; n <= 6; n++ {
		sendFrame(n)
	}
	readBatch("3", "4", "5")
	close(release)
	readBatch(`"job"`)
	sendFrame(7) // reuse only after the original response
	readBatch(`"job"`)
	sendFrame(8)
	send.Close()
	readBatch("6")
	if b, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("expected clean EOF, got byte %q, err %v", b, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if initialized.Load() != 1 {
		t.Fatalf("initialized notification count = %d, want 1", initialized.Load())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	checkStdioReplies(t, replies)
	return replies
}

func checkStdioReplies(t *testing.T, replies map[string][]fixtureReply) {
	t.Helper()
	var init mcp.InitializeResult
	if err := json.Unmarshal(replies["1"][0].Result, &init); err != nil || init.ProtocolVersion != "2025-03-26" ||
		init.ServerInfo.Name != "dblens-mcp" || init.ServerInfo.Version != "fixture" || init.Capabilities.Tools == nil {
		t.Fatalf("unexpected initialization: %s", replies["1"][0].Result)
	}
	var list mcp.ListToolsResult
	if err := json.Unmarshal(replies["2"][0].Result, &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"describe_table", "get_schema_context", "list_tables", "query", "search_schema"}) {
		t.Fatalf("unexpected tools: %v", names)
	}
	checkTool := func(r fixtureReply, wantError bool, text string) {
		t.Helper()
		var result struct {
			IsError bool
			Content []mcp.TextContent
		}
		if err := json.Unmarshal(r.Result, &result); err != nil || result.IsError != wantError || len(result.Content) != 1 ||
			result.Content[0].Type != "text" || result.Content[0].Text != text {
			t.Errorf("unexpected tool reply for %s: result=%s error=%s", r.ID, r.Result, r.Error)
		}
	}
	checkTool(replies[`"job"`][0], false, `{"rows":[{"n":1}],"row_count":1,"truncated":false}`)
	checkTool(replies[`"job"`][1], true, "[invalid_input] sql is required")
	checkTool(replies["3"][0], true, "[read_only_violation] only read-only statements are accepted")
	for id, name := range map[string]string{"4": "execute", "5": "unknown_fixture"} {
		var rejection struct {
			Code    int
			Message string
		}
		r := replies[id][0]
		if err := json.Unmarshal(r.Error, &rejection); err != nil || rejection.Code != mcp.INVALID_PARAMS ||
			rejection.Message != "tool '"+name+"' not found: tool not found" {
			t.Errorf("unexpected SDK rejection for %s: result=%s error=%s", id, r.Result, r.Error)
		}
	}
	if ping := replies["6"][0]; string(ping.Result) != "{}" {
		t.Errorf("unexpected final ping: result=%s error=%s", ping.Result, ping.Error)
	}
}

// Load real defaults without any v0.3 settings or access to the user's config.
func legacyConfig(t testing.TB) *config.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.toml")
	if err := os.WriteFile(path, []byte(`[source]
host = "localhost"
database = "fixture"
[audit]
dir = "logs"
`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
