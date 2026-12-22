package auditviewer

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestEventsViewportLayout(t *testing.T) {
	for _, want := range []string{
		`max-w-[1800px]`, `100dvh`, `id="events-scroll"`, `sticky top-0`,
	} {
		if !strings.Contains(templateHTML, want) {
			t.Errorf("missing responsive layout marker %q", want)
		}
	}
	_, panel, _ := strings.Cut(templateHTML, `id="tab-panel-events"`)
	panel, _, _ = strings.Cut(panel, `</main>`)
	if strings.Contains(panel, `max-h-[600px]`) {
		t.Error("events table still capped at 600px")
	}
	if !regexp.MustCompile(`</table>\s*</div>\s*<footer`).MatchString(panel) {
		t.Error("pagination must stay outside the scrolling table")
	}
}

func TestTemplateHasRealPagination(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`rows.slice(start, start + state.pageSize)`,
		`data-row-index="${start + idx}"`,
		`renderTable(state.renderedRows);`,
		`id="page-numbers"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing pagination marker %q", want)
		}
	}
}

func TestTemplateInitializesPaginationControls(t *testing.T) {
	html := templateHTML
	if !strings.Contains(html, `goToPage(state.currentPage);`) {
		t.Fatal("template missing pagination initialization")
	}
	if strings.Contains(html, `renderTable(AUDIT_EVENTS);`) {
		t.Fatal("template initializes table without pagination controls")
	}
}

func TestTemplateWiresFiltersAndDateRange(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`id="filter-row"`,
		`placeholder="Search run, tool, error..."`,
		`id="range-trigger"`,
		`id="menu-time" hidden role="dialog"`,
		`id="range-search"`,
		`id="range-label">All time`,
		`Apply time range`,
		`data-filter-key=`,
		`populateFilterOptions();`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing filter marker %q", want)
		}
	}
	for _, forbidden := range []string{`id="range-dialog"`, `id="range-controls"`, `showModal()`, `Recently used`} {
		if strings.Contains(html, forbidden) {
			t.Errorf("time picker should not contain %q", forbidden)
		}
	}
}

func TestTemplateDoesNotTruncateRunIDs(t *testing.T) {
	html := templateHTML
	for _, forbidden := range []string{`shortRun`, `FULL_RUN_IDS`} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("template still contains %q", forbidden)
		}
	}
	for _, want := range []string{
		`esc(row.run_id)`,
		`textContent = row.run_id`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing full run ID marker %q", want)
		}
	}
	if !regexp.MustCompile(`id="menu-run"[^>]*\bw-(64|72)\b`).MatchString(html) {
		t.Fatal("Run dropdown needs a wide enough container")
	}
	if regexp.MustCompile(`id="drawer-run-id"[^>]*\btruncate\b`).MatchString(html) {
		t.Fatal("drawer run_id is still visually truncated")
	}
}

func TestTemplateByRunCardUses23CharLabel(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`function runLabelForCard(id) { return String(id || '').slice(0, 23) + '...'; }`,
		`label: runLabelForCard(e.label)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing By Run label marker %q", want)
		}
	}
}

func TestTemplateHasClearFiltersButton(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`id="clear-filters-btn"`,
		`onclick="clearFilters()"`,
		`function clearFilters()`,
		`document.getElementById('filter-search').value = ''`,
		`setDateRange('All')`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing clear filters marker %q", want)
		}
	}
}

func TestTemplateDrawerUsesSafeBindings(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`timestamp.textContent =`,
		`timestamp.title = timestampHint(row.timestamp)`,
		`document.getElementById('drawer-schema').textContent = row.v`,
		`document.getElementById('drawer-raw-json').textContent = JSON.stringify(row, null, 2)`,
		`closeDrawer()`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing drawer marker %q", want)
		}
	}
}

func TestTemplateStatsUseReportData(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`const REPORT = JSON.parse`,
		`REPORT.Summary.ToolStats`,
		`updateLiveCards(data)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing statistics marker %q", want)
		}
	}
}

func TestTemplateSidebarCountsAreDynamic(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`id="sidebar-tool-count"`,
		`id="sidebar-error-count"`,
		`id="sidebar-run-count"`,
		`setCount('sidebar-tool-count'`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing dynamic sidebar count marker %q", want)
		}
	}
}

func TestTemplateEscapesRenderedValues(t *testing.T) {
	html := templateHTML
	for _, want := range []string{
		`function esc(value)`,
		`esc(row.client)`,
		`esc(row.error)`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("template missing escape marker %q", want)
		}
	}
}

func TestRenderHTMLScriptData(t *testing.T) {
	const version = "</script><script>alert(1)</script>\u2028\u2029"
	var buf bytes.Buffer
	if err := renderHTML(&buf, reportData{Version: version}); err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(buf.String(), `<script id="audit-data" type="application/json">`)
	raw, _, closed := strings.Cut(rest, "</script>")
	if !found || !closed || strings.ContainsAny(raw, "<\u2028\u2029") {
		t.Fatal("missing or unsafe audit-data script")
	}
	var got struct{ Version string }
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != version || strings.Contains(buf.String(), "<script>alert(1)</script>") {
		t.Fatal("version failed to round-trip safely through HTML and JSON")
	}
}

func TestResultDetailsMarkup(t *testing.T) {
	for _, id := range []string{"drawer-size", "drawer-reasons", "drawer-cell-count", "menu-truncated"} {
		if !strings.Contains(templateHTML, `id="`+id+`"`) {
			t.Errorf("missing %s", id)
		}
	}
}
