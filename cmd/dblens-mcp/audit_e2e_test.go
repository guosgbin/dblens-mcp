package dblensmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/audit"
	"github.com/guosgbin/dblens-mcp/internal/auditviewer"
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/server"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/server"
)

// Exercise real process pipes and file shutdown with a deterministic database
// result. TestAuditShutdown separately exercises the production main entry.
func TestAuditE2E(t *testing.T) {
	const childEnv = "MYSQL_MCP_TEST_E2E_DIR"
	const query = "SELECT marker_sql FROM fixture"
	if dir := os.Getenv(childEnv); dir != "" {
		cfg, err := config.Load(filepath.Join(dir, "fixture.toml"))
		if err != nil {
			t.Fatal(err)
		}
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		if err != nil {
			t.Fatal(err)
		}
		mock.ExpectBegin()
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"marker_sql"}).AddRow("marker_row").AddRow("second"))
		mock.ExpectCommit()
		rec, err := audit.NewRecorder(audit.Options{Dir: cfg.Audit.Dir, Source: cfg.Source.Name}, os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		st := &store.Store{DB: db, MaxRows: cfg.Limits.MaxRows, Timeout: time.Second}
		srv := mcpserver.NewServer(cfg, st, "fixture", rec)
		listenErr := server.NewStdioServer(srv).Listen(t.Context(), os.Stdin, os.Stdout)
		closeErr := rec.Close()
		mockErr := mock.ExpectationsWereMet()
		db.Close()
		if listenErr != nil || closeErr != nil || mockErr != nil {
			fmt.Fprintf(os.Stderr, "fixture failed: listen=%v close=%v database=%v\n", listenErr, closeErr, mockErr)
			os.Exit(1)
		}
		os.Exit(0) // Do not write the test harness's PASS line to protocol stdout.
	}

	dir := physicalDir(t)
	cfg := strings.Replace(demoConfig, "[source]\n", "[source]\nname='e2e-source'\n", 1)
	if err := os.WriteFile(filepath.Join(dir, "fixture.toml"), []byte(cfg+"[limits]\nmax_rows=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAuditE2E$")
	cmd.Env = append(os.Environ(), childEnv+"="+dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	rd := bufio.NewReader(out)
	send := func(frame string) {
		t.Helper()
		if _, err := fmt.Fprintln(in, frame); err != nil {
			t.Fatal(err)
		}
	}
	type reply struct {
		JSONRPC string
		ID      int
		Result  struct {
			IsError bool
			Content []struct{ Text string }
		}
		Error json.RawMessage
	}
	request := func(id int, frame string) reply {
		t.Helper()
		send(frame)
		line, err := rd.ReadBytes('\n')
		var r reply
		if err != nil || json.Unmarshal(line, &r) != nil || r.JSONRPC != "2.0" || r.ID != id {
			t.Fatalf("response to %d: %q (%v)", id, line, err)
		}
		return r
	}
	if r := request(1, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"e2e-client","version":"1"}}}`); r.Error != nil {
		t.Fatal(r)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if r := request(2, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); r.Error != nil {
		t.Fatal(r)
	}
	assertNoAuditFiles(t, dir)
	r := request(3, fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"query","arguments":{"sql":%q}}}`, query))
	if r.Error != nil || r.Result.IsError || len(r.Result.Content) != 1 ||
		r.Result.Content[0].Text != `{"rows":[{"marker_sql":"marker_row"}],"row_count":1,"truncated":true,"truncation_reasons":["rows"]}` {
		t.Fatal(r)
	}
	if r := request(4, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"execute"}}`); r.Error == nil {
		t.Fatal("disabled tool had no protocol error")
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if extra, err := rd.ReadByte(); err != io.EOF {
		t.Fatalf("unexpected trailing stdout: %q (%v)", extra, err)
	}
	if err := cmd.Wait(); err != nil || stderr.Len() != 0 {
		t.Fatalf("shutdown: %v, stderr: %s", err, &stderr)
	}

	path := onlyLog(t, dir)
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.HasSuffix(raw, []byte("\n")) || bytes.Contains(raw, []byte("marker_")) {
		t.Fatalf("invalid or unredacted audit file: %v %q", err, raw)
	}
	report, err := auditviewer.Generate(auditviewer.Options{Dir: filepath.Dir(path), MaxEvents: 10, MaxEmbedBytes: 1 << 20})
	if err != nil || report.EmbeddedEvents != 1 {
		t.Fatal(report, err)
	}
	html, err := os.ReadFile(report.Path)
	if err != nil || bytes.Contains(html, []byte("marker_")) || bytes.Contains(html, []byte("truncated_cells")) {
		t.Fatal("invalid or unredacted HTML", err)
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	// One record: the query. The disabled execute call yields a protocol error
	// but no audit record under the 004 audit scope.
	if len(lines) != 1 {
		t.Fatalf("want one audit line (management frames excluded), got %d", len(lines))
	}
	for i, line := range lines {
		var e struct {
			RunID                                  string `json:"run_id"`
			V, Seq, Rows                           int
			Client, Source, Tool, Operation, Error string
			OK                                     bool
			Truncated                              *bool
		}
		if err := json.Unmarshal(line, &e); err != nil || e.V != 2 || e.Seq != i+1 ||
			e.Client != "e2e-client" || e.Source != "e2e-source" || e.RunID == "" || filepath.Base(path) != "dblens-mcp-"+e.RunID+".jsonl" {
			t.Fatalf("invalid audit envelope: %s (%v)", line, err)
		}
		if i == 0 {
			if !e.OK || e.Tool != "query" || e.Operation != "SELECT" || e.Rows != 1 || e.Error != "" || e.Truncated == nil || !*e.Truncated {
				t.Fatalf("query audit: %s", line)
			}
		} else if e.OK || e.Tool != "execute" || e.Operation != "" || e.Rows != 0 || e.Error != "tool_disabled" || e.Truncated != nil {
			t.Fatalf("rejected call audit: %s", line)
		}
	}
}
