package auditviewer

import (
	_ "embed"
	"encoding/json"
	"html/template"
	"io"
	"strings"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

//go:embed template.html
var templateHTML string

var reportTemplate = template.Must(template.New("audit-viewer").Parse(templateHTML))

type reportData struct {
	VersionWarning   string
	ProjectName      string
	Version          string
	GeneratedAt      string
	FileCount        int
	EmptyFileCount   int
	EarliestEventAt  string
	LatestEventAt    string
	TotalEvents      int
	FailedEvents     int
	BadLines         int
	AvgDurationMS    float64
	P95DurationMS    float64
	EmbeddedEvents   []audit.Event
	EmbeddedBytes    int
	TruncatedDetails bool
	Summary          summaryStatistics
	DataJSON         template.JS `json:"-"`
}

func (data *reportData) NonEmptyFileCount() int {
	return data.FileCount - data.EmptyFileCount
}

func renderHTML(w io.Writer, data reportData) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// Only embed JSON after escaping it for the template's script context.
	data.DataJSON = template.JS(escapeJSONForScript(raw))
	return reportTemplate.Execute(w, &data)
}

func escapeJSONForScript(raw []byte) []byte {
	s := string(raw)
	s = strings.ReplaceAll(s, "<", "\\u003c")
	s = strings.ReplaceAll(s, "\u2028", "\\u2028")
	s = strings.ReplaceAll(s, "\u2029", "\\u2029")
	return []byte(s)
}
