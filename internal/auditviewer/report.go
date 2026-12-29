// Package auditviewer generates standalone HTML reports from local audit logs.
package auditviewer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guosgbin/dblens-mcp/internal/audit"
)

// Options configures report generation. Non-positive limits omit all event
// details without changing the summary or the time range.
type Options struct {
	Dir           string // Defaults to ~/.dblens-mcp/audit.
	Output        string // Defaults to a timestamped HTML file in Dir.
	MaxEvents     int
	MaxEmbedBytes int64
	Version       string
}

// Result describes the written report without retaining its events.
type Result struct {
	VersionWarning string
	Path           string
	Files          int
	ValidEvents    int
	BadLines       int
	EmbeddedEvents int
}

// ErrIncompatibleVersion means an older or newer log was found without any usable v3 events.
var ErrIncompatibleVersion = errors.New("no supported audit events")

// versionWarning explains how many records were skipped for having another
// format version and names the program version whose viewer can open each older one.
func versionWarning(skipped map[int]int) string {
	if len(skipped) == 0 {
		return ""
	}
	var counts []string
	total := 0
	other := false
	for _, v := range slices.Sorted(maps.Keys(skipped)) {
		counts = append(counts, fmt.Sprintf("v%d: %d", v, skipped[v]))
		total += skipped[v]
		other = other || (v != 1 && v != 2)
	}
	record, verb, file, bad := "record", "was", "file", "a bad line"
	if total > 1 {
		record, verb, file, bad = "records", "were", "files", "bad lines"
	}
	msg := "Only audit events with format v3 are counted and shown. "
	msg += fmt.Sprintf("%d %s with another format version %s skipped (not counted as %s, and left unchanged in the JSONL %s): %s.",
		total, record, verb, bad, file, strings.Join(counts, ", "))
	if skipped[1] > 0 {
		msg += " To view v1 records, use the v0.2.0 Viewer or an existing HTML report."
	}
	if skipped[2] > 0 {
		msg += " To view v2 records, use the v0.4.0 Viewer or an existing HTML report."
	}
	if other {
		msg += " For other versions, use a matching Viewer."
	}
	return msg
}

// Generate summarizes all valid events and embeds the newest details that fit.
func Generate(opts Options) (Result, error) {
	if opts.Output != "" && !strings.EqualFold(filepath.Ext(opts.Output), ".html") {
		return Result{}, errors.New("output file must have an .html extension")
	}
	dir, err := resolveAuditDir(opts.Dir)
	if err != nil {
		return Result{}, err
	}
	read, err := audit.ReadEvents(dir)
	if err != nil {
		return Result{}, err
	}
	warning := versionWarning(read.SkippedVersions)
	if warning != "" && len(read.Events) == 0 {
		return Result{}, fmt.Errorf("%w: %s", ErrIncompatibleVersion, warning)
	}
	events := read.Events
	summary := buildSummary(events)
	embedded, embeddedBytes := selectEmbedded(events, opts.MaxEvents, opts.MaxEmbedBytes)

	generatedAt := time.Now().UTC()
	data := reportData{
		VersionWarning:   warning,
		ProjectName:      "dblens-mcp",
		Version:          opts.Version,
		GeneratedAt:      generatedAt.Format(time.RFC3339),
		FileCount:        read.Files,
		EmptyFileCount:   read.EmptyFiles,
		TotalEvents:      len(events),
		FailedEvents:     summary.Errors,
		BadLines:         read.BadLines,
		AvgDurationMS:    summary.AvgDurationMS,
		P95DurationMS:    summary.P95DurationMS,
		EmbeddedEvents:   embedded,
		EmbeddedBytes:    embeddedBytes,
		TruncatedDetails: len(embedded) < len(events),
		Summary:          summary,
	}
	// ReadEvents returns chronologically sorted events. Use the full log, not
	// just the newest details that fit in the HTML, for the report bounds.
	if len(events) > 0 {
		data.EarliestEventAt = events[0].Timestamp
		data.LatestEventAt = events[len(events)-1].Timestamp
	}

	path, err := resolveOutputPath(dir, opts.Output, generatedAt)
	if err != nil {
		return Result{}, err
	}
	var buf bytes.Buffer
	if err := renderHTML(&buf, data); err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return Result{}, err
	}
	return Result{
		VersionWarning: warning,
		Path:           path,
		Files:          read.Files,
		ValidEvents:    len(events),
		BadLines:       read.BadLines,
		EmbeddedEvents: len(embedded),
	}, nil
}

func resolveAuditDir(dir string) (string, error) {
	if strings.TrimSpace(dir) != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve default audit dir: %w", err)
	}
	return filepath.Join(home, ".dblens-mcp", "audit"), nil
}

func resolveOutputPath(dir, output string, now time.Time) (string, error) {
	if strings.TrimSpace(output) != "" {
		return filepath.Abs(output)
	}
	base := filepath.Join(dir, "audit-viewer-"+now.Format("20060102-150405")+".html")
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base, nil
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d.html", strings.TrimSuffix(base, ".html"), i)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate, nil
		}
	}
}

func selectEmbedded(events []audit.Event, maxEvents int, maxBytes int64) ([]audit.Event, int) {
	if maxEvents <= 0 || maxBytes <= 0 || len(events) == 0 {
		return []audit.Event{}, 0
	}
	selected := make([]audit.Event, 0, min(maxEvents, len(events)))
	var total int
	for i := len(events) - 1; i >= 0 && len(selected) < maxEvents; i-- {
		raw, err := json.Marshal(events[i])
		if err != nil {
			continue
		}
		size := int64(len(raw))
		if int64(total)+size > maxBytes {
			break
		}
		selected = append(selected, events[i])
		total += len(raw)
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return selected, total
}
