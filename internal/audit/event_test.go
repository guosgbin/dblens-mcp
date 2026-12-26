package audit

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A category a tool can return must reach the audit record unchanged; an
// unknown one is rewritten to internal_error and hides the real cause.
func TestNotFoundKeepsCategory(t *testing.T) {
	out := outcomeFrom("describe_table", "", `[not_found] table "nope" not found`, true)
	if out.Error != "not_found" {
		t.Fatalf("error = %q; want not_found", out.Error)
	}
}

func TestAuditV2Contract(t *testing.T) {
	schema := jsonschema.NewCompiler().MustCompile("testdata/audit-v2.schema.json")
	r, err := newRun(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, op, text string
		failed         bool
	}{
		{"query", "SELECT", `{"rows":[],"row_count":0,"truncated":false}`, false},
		{"query", "SELECT", `{"rows":[{"secret":"中文"}],"row_count":1,"truncated":true,"truncation_reasons":["rows","cell_chars"],"truncated_cell_count":1,"truncated_cells":[{"row":0,"column":"secret"}]}`, false},
		{"query", "SELECT", "[cancelled] secret", true}, {"execute", "UPDATE", `{"rows_affected":1}`, false}, {"list_tables", "", `{"tables":[]}`, false}, {"describe_table", "", `{"columns":[]}`, false}, {"explain", "EXPLAIN_ANALYZE", `{"plan":[]}`, false},
		{"describe_table", "", `[not_found] table "nope" not found`, true},
	} {
		out := outcomeFrom(tc.tool, tc.op, tc.text, tc.failed)
		e := r.begin(tc.tool, "demo").completed(out, time.Now()).event()
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(v); err != nil {
			t.Errorf("%s: %v", tc.tool, err)
		}
		if strings.Contains(string(b), "secret") || strings.Contains(string(b), "truncated_cells") {
			t.Fatal(string(b))
		}
		if tc.tool == "query" && !tc.failed && v["response_bytes"] != float64(len(tc.text)) {
			t.Errorf("length: %s", b)
		}
	}
}

func TestInvalidSummaries(t *testing.T) {
	raw, err := os.ReadFile("testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	full, cut := lines[0], lines[1]
	bad := []string{strings.Replace(cut, `"rows","cell_chars"`, `"cell_chars","rows"`, 1), strings.Replace(cut, `"rows","cell_chars"`, `"cell_chars","cell_chars"`, 1), strings.Replace(cut, `"truncated_cell_count":1`, `"truncated_cell_count":0`, 1), strings.Replace(full, `"truncated":false`, `"truncated":true`, 1), strings.Replace(full, `"response_bytes":1024`, `"response_bytes":0`, 1), strings.Replace(full, `"truncation_reasons":[]`, `"truncation_reasons":null`, 1), strings.Replace(lines[4], `"ok":true`, `"ok":true,"truncated":false`, 1)}
	for _, line := range bad {
		var e event
		if json.Unmarshal([]byte(line), &e) == nil && e.valid() {
			t.Errorf("accepted invalid summary: %s", line)
		}
	}
}
