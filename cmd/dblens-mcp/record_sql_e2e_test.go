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
	"github.com/guosgbin/dblens-mcp/internal/config"
	"github.com/guosgbin/dblens-mcp/internal/server"
	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/server"
)

// stdio end-to-end proof that [audit] record_sql reaches the local audit file
// through newRecorder without leaking SQL into stderr or tool responses.
func TestRecordSQLSwitchE2E(t *testing.T) {
	const childEnv = "MYSQL_MCP_RECORD_SQL_DIR"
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
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"marker_sql"}).AddRow("marker_row"))
		mock.ExpectCommit()
		rec, err := newRecorder(cfg)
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
		os.Exit(0)
	}

	run := func(recordSQL bool, auditDir string) (string, string) {
		t.Helper()
		dir := physicalDir(t)
		cfg := "[source]\nhost='127.0.0.1'\nport=1\ndatabase='unused'\n" +
			"[audit]\ndir='" + filepath.Join(auditDir, "logs") + "'\nretention_days=0\n"
		if recordSQL {
			cfg += "record_sql = true\n"
		}
		cfg += "[limits]\nmax_rows=10\n[capabilities]\nwrite=true\n"
		if err := os.WriteFile(filepath.Join(dir, "fixture.toml"), []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRecordSQLSwitchE2E$")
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
		calls := []struct {
			id       int
			frame    string
			wantText string
		}{
			{2, fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"query","arguments":{"sql":%q}}}`, query), ""},
			{3, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"execute","arguments":{"sql":"DELETE FROM fixture"}}}`, "[dangerous_write_rejected]"},
			{4, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"query","arguments":{}}}`, "[invalid_input]"},
			{5, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_tables","arguments":{}}}`, ""},
		}
		for _, c := range calls {
			r := request(c.id, c.frame)
			if r.Error != nil || (c.wantText != "" && (len(r.Result.Content) != 1 || !strings.HasPrefix(r.Result.Content[0].Text, c.wantText))) {
				t.Fatalf("call %d: %+v", c.id, r)
			}
			if text := fmt.Sprint(r); strings.Contains(text, query) || strings.Contains(text, "DELETE FROM fixture") {
				t.Fatalf("call %d leaked SQL into the tool response: %+v", c.id, r)
			}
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
		return onlyLog(t, auditDir), stderr.String()
	}

	root := physicalDir(t)
	onDir, offDir := filepath.Join(root, "on"), filepath.Join(root, "off")
	onPath, _ := run(true, onDir)
	lines := readAuditLines(t, onPath)
	if len(lines) != 4 {
		t.Fatalf("want 4 audit lines, got %d", len(lines))
	}
	for i, row := range lines {
		if row["v"] != float64(3) {
			t.Errorf("line %d: version = %v, want 3", i+1, row["v"])
		}
		if row["tool"] == "list_tables" {
			if _, ok := row["sql"]; ok {
				t.Errorf("list_tables recorded sql")
			}
			if _, ok := row["record_sql"]; ok {
				t.Errorf("list_tables recorded record_sql")
			}
			continue
		}
		if row["record_sql"] != true {
			t.Errorf("line %d: record_sql = %v, want true", i+1, row["record_sql"])
		}
		if i == 0 && row["sql"] != query {
			t.Errorf("query sql = %v, want %q", row["sql"], query)
		}
		if i == 1 && row["sql"] != "DELETE FROM fixture" {
			t.Errorf("refused sql = %v, want %q", row["sql"], "DELETE FROM fixture")
		}
		if i == 2 {
			if _, ok := row["sql"]; ok {
				t.Errorf("empty SQL call recorded a sql field")
			}
		}
	}
	// Switch back off: a new run writes new events without SQL and leaves old lines untouched.
	offPath, _ := run(false, offDir)
	after := readAuditLines(t, onPath)
	after = append(after, readAuditLines(t, offPath)...)
	if len(after) != 8 {
		t.Fatalf("want 8 audit lines after restart, got %d", len(after))
	}
	for i := 4; i < 8; i++ {
		if _, ok := after[i]["sql"]; ok {
			t.Errorf("line %d: unexpected sql field with switch off", i+1)
		}
		if _, ok := after[i]["record_sql"]; ok {
			t.Errorf("line %d: unexpected record_sql field with switch off", i+1)
		}
	}
	if after[0]["sql"] != query {
		t.Fatal("earlier log was modified")
	}
}

func readAuditLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for i, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		out = append(out, row)
	}
	return out
}
