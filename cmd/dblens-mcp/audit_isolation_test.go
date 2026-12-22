package dblensmcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Start five live listeners, then restart with the same configurations. All
// requests reuse ID 7 after the preceding response, including across clients.
func TestAuditRunIsolation(t *testing.T) {
	dir := physicalDir(t)
	cwd := physicalDir(t)
	type process struct {
		cmd  *exec.Cmd
		in   io.WriteCloser
		out  *bufio.Reader
		diag bytes.Buffer
		name string
	}
	sources := []string{"dev", "pre", "unknown", "dev", "pre"}
	expected := make(map[string]string)
	for round := range 2 {
		batch := make([]*process, len(sources))
		for i, source := range sources {
			text := demoConfig
			if i%2 == 1 {
				text = "[source]\ndsn='user@tcp(127.0.0.1:1)/unused'\n[audit]\ndir='logs'\n"
			}
			if source != "unknown" {
				text = strings.Replace(text, "[source]\n", fmt.Sprintf("[source]\nname=%q\n", source), 1)
			}
			p := &process{cmd: child(t, dir, text), name: fmt.Sprintf("client-%d-%d", round, i)}
			if round == 0 && i == 2 {
				p.name = "unknown"
			}
			expected[p.name] = source
			p.cmd.Dir = cwd
			p.cmd.Stderr = &p.diag
			var err error
			p.in, err = p.cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := p.cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			p.out = bufio.NewReader(out)
			if err := p.cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if p.cmd.ProcessState == nil {
					p.in.Close()
					p.cmd.Wait()
				}
			})
			batch[i] = p
		}
		for _, method := range []string{"initialize", "query", "missing", "query"} {
			for _, p := range batch {
				frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":%q,"arguments":{"sql":"SELECT 1"}}}`, method)
				if method == "initialize" {
					info := fmt.Sprintf(`"name":%q,`, p.name)
					if p.name == "unknown" {
						info = ""
					}
					frame = fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{%s"version":"1"}}}`, info)
				}
				if _, err := fmt.Fprintln(p.in, frame); err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range batch {
				b, err := p.out.ReadBytes('\n')
				var reply struct {
					ID            int
					Result, Error json.RawMessage
				}
				if err != nil || json.Unmarshal(b, &reply) != nil || reply.ID != 7 || (reply.Error != nil) != (method == "missing") {
					t.Fatalf("%s %s: %q %v", p.name, method, b, err)
				}
			}
		}
		for _, p := range batch {
			p.in.Close()
		}
		for _, p := range batch {
			if err := p.cmd.Wait(); err != nil || p.diag.Len() != 0 {
				t.Fatalf("%s: %v %s", p.name, err, &p.diag)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(cwd, "logs")); !os.IsNotExist(err) {
		t.Fatal("logs resolved against process cwd", err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "logs", "*", "*.jsonl"))
	if err != nil || len(paths) != 10 {
		t.Fatal(paths, err)
	}
	seen := make(map[string]bool)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		// Under the 004 audit scope the missing-tool call leaves no record:
		// two query records per process.
		if len(lines) != 2 {
			t.Fatalf("%s: %s", path, raw)
		}
		var client string
		for i, line := range lines {
			var e struct {
				RunID                       string `json:"run_id"`
				Seq                         int
				Client, Source, Tool, Error string
			}
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				if seen[e.RunID] || e.RunID == "" {
					t.Fatal("duplicate or empty run", e.RunID)
				}
				seen[e.RunID] = true
				client = e.Client
			}
			source, ok := expected[client]
			if !ok || e.Client != client || e.Source != source || e.Seq != i+1 || filepath.Base(path) != "dblens-mcp-"+e.RunID+".jsonl" || e.Tool != "query" || e.Error != "database_error" {
				t.Fatalf("%s: %+v", path, e)
			}
		}
		delete(expected, client)
	}
	if len(expected) != 0 {
		t.Fatal("missing clients", expected)
	}
}
