package auditviewer

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

// Keep the Go smoke test independent of CSS and JavaScript implementation.
// Interaction tests run against the generated report in audit_viewer_time.test.cjs.
func TestRenderHTMLControls(t *testing.T) {
	var buf bytes.Buffer
	if err := renderHTML(&buf, reportData{}); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, id := range []string{
		"tab-panel-events", "tab-panel-statistics", "events-scroll", "audit-table-body", "page-numbers",
		"filter-search", "range-form", "clear-filters-btn", "menu-truncated", "sidebar-toggle",
		"drawer-sql", "copy-sql-btn", "drawer-raw-json", "drawer-size", "drawer-reasons", "drawer-cell-count",
	} {
		if n := strings.Count(html, `id="`+id+`"`); n != 1 {
			t.Errorf("expected one %s control, got %d", id, n)
		}
	}
}

func TestRenderHTMLScriptData(t *testing.T) {
	const version = "</script><script>alert(1)</script>\u2028\u2029"
	const sql = "SELECT '</script><b>text</b> & \u2028'"
	var buf bytes.Buffer
	data := reportData{Version: version, EmbeddedEvents: []audit.Event{{V: 3, Tool: "query", RecordSQL: true, SQL: sql}}}
	if err := renderHTML(&buf, data); err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(buf.String(), `<script id="audit-data" type="application/json">`)
	raw, _, closed := strings.Cut(rest, "</script>")
	if !found || !closed || strings.ContainsAny(raw, "<\u2028\u2029") {
		t.Fatal("missing or unsafe audit-data script")
	}
	var got reportData
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != version || strings.Contains(buf.String(), "<script>alert(1)</script>") {
		t.Fatal("version failed to round-trip safely through HTML and JSON")
	}
	if len(got.EmbeddedEvents) != 1 || got.EmbeddedEvents[0].SQL != sql {
		t.Fatal("SQL failed to round-trip safely through HTML and JSON")
	}
}
