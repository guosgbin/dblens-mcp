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
	out := outcomeFrom("describe_table", "", "", `[not_found] table "nope" not found`, true)
	if out.Error != "not_found" {
		t.Fatalf("error = %q; want not_found", out.Error)
	}
}

// Every event the writer produces satisfies the published v3 schema, and
// nothing but bounded classification fields reaches the record.
func TestAuditV3Contract(t *testing.T) {
	schema := jsonschema.NewCompiler().MustCompile("testdata/audit-v3.schema.json")
	r, err := newRun(Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, op, risk, text string
		failed               bool
	}{
		{"query", "SELECT", "read_only", `{"rows":[],"row_count":0,"truncated":false}`, false},
		{"query", "SELECT", "read_only", `{"rows":[{"secret":"中文"}],"row_count":1,"truncated":true,"truncation_reasons":["rows","cell_chars"],"truncated_cell_count":1,"truncated_cells":[{"row":0,"column":"secret"}]}`, false},
		{"query", "SELECT", "read_only", "[cancelled] secret", true},
		// A statement outside every risk level leaves the field out.
		{"query", "OTHER", "", "[unparseable_sql] secret", true},
		// A refused statement keeps the risk level it was refused for.
		{"execute", "DROP", "dangerous", "[dangerous_write_rejected] secret", true},
		{"execute", "UPDATE", "write", `{"rows_affected":1}`, false},
		{"list_tables", "", "", `{"tables":[]}`, false},
		{"describe_table", "", "", `{"columns":[]}`, false},
		{"explain", "EXPLAIN_ANALYZE", "read_only", `{"plan":[]}`, false},
		{"describe_table", "", "", `[not_found] table "nope" not found`, true},
	} {
		out := outcomeFrom(tc.tool, tc.op, tc.risk, tc.text, tc.failed)
		e := r.begin(tc.tool, "demo").completed(out, time.Now()).event()
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.tool, tc.text, err)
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
		got, present := v["sql_risk"]
		if present != (tc.risk != "") || present && got != tc.risk {
			t.Errorf("%s: sql_risk = %v (present %v), want %q", tc.tool, got, present, tc.risk)
		}
		if tc.tool == "query" && !tc.failed && v["response_bytes"] != float64(len(tc.text)) {
			t.Errorf("length: %s", b)
		}
	}
}

// sql_risk is required when an SQL tool succeeds, optional when it fails, and
// forbidden for the tools that do not run SQL.
func TestSQLRiskRules(t *testing.T) {
	for _, tc := range []struct {
		tool, text, risk string
		failed, want     bool
	}{
		{"query", `{"rows":[],"row_count":0,"truncated":false}`, "read_only", false, true},
		{"query", `{"rows":[],"row_count":0,"truncated":false}`, "", false, false},
		{"query", "[cancelled] x", "", true, true},
		{"query", "[cancelled] x", "dangerous", true, true},
		{"query", "[cancelled] x", "extreme", true, false},
		{"list_tables", `{"tables":[]}`, "read_only", false, false},
	} {
		op := "SELECT"
		if tc.tool != "query" {
			op = ""
		}
		out := outcomeFrom(tc.tool, op, tc.risk, tc.text, tc.failed)
		if got := out.validForTool(tc.tool); got != tc.want {
			t.Errorf("%s risk %q failed %v: validForTool = %v, want %v", tc.tool, tc.risk, tc.failed, got, tc.want)
		}
	}
}

func TestInvalidSummaries(t *testing.T) {
	raw, err := os.ReadFile("testdata/mixed.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	full, cut, plain := lines[0], lines[1], lines[4]
	bad := []string{
		strings.Replace(cut, `"rows","cell_chars"`, `"cell_chars","rows"`, 1),
		strings.Replace(cut, `"rows","cell_chars"`, `"cell_chars","cell_chars"`, 1),
		strings.Replace(cut, `"truncated_cell_count":1`, `"truncated_cell_count":0`, 1),
		strings.Replace(full, `"truncated":false`, `"truncated":true`, 1),
		strings.Replace(full, `"response_bytes":1024`, `"response_bytes":0`, 1),
		strings.Replace(full, `"truncation_reasons":[]`, `"truncation_reasons":null`, 1),
		strings.Replace(plain, `"ok":true`, `"ok":true,"truncated":false`, 1),
		// The risk level is missing, unknown, or on a tool that cannot have one.
		strings.Replace(full, `"sql_risk":"read_only",`, "", 1),
		strings.Replace(full, `"sql_risk":"read_only"`, `"sql_risk":"extreme"`, 1),
		strings.Replace(plain, `"ok":true`, `"ok":true,"sql_risk":"read_only"`, 1),
	}
	for _, line := range bad {
		var e event
		if json.Unmarshal([]byte(line), &e) == nil && e.valid() {
			t.Errorf("accepted invalid summary: %s", line)
		}
	}
}
