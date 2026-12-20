package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var deviceName = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)`)

// An unavailable home must not turn into a relative path. An explicit absolute
// path in the TOML can still override it without a home directory.
func defaultAuditDir() string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".dblens-mcp", "audit")
}

func resolveAudit(cfg *Config, path string) error {
	if cfg.Audit.RetentionDays < 0 {
		return errors.New("audit.retention_days must be non-negative")
	}
	dir := cfg.Audit.Dir
	if strings.TrimSpace(dir) == "" {
		return errors.New("set audit.dir to a non-empty local path")
	}
	// Reject traversal and device forms before Join/Clean can hide them.
	if !localAuditPath(dir) {
		return errors.New("audit.dir must be a local path without device names or '..'")
	}
	switch {
	case strings.HasPrefix(dir, "~/"):
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return errors.New("cannot expand audit.dir without an absolute home directory")
		}
		dir = filepath.Join(home, dir[2:])
	case strings.HasPrefix(dir, "~"):
		return errors.New("audit.dir only supports ~/ for home expansion")
	case !filepath.IsAbs(dir):
		abs, err := filepath.Abs(path)
		if err != nil {
			return errors.New("audit.dir did not resolve to a local absolute path")
		}
		dir = filepath.Join(filepath.Dir(abs), dir)
	}
	if !localAuditPath(dir) || !filepath.IsAbs(dir) {
		return errors.New("audit.dir did not resolve to a local absolute path")
	}
	cfg.Audit.Dir = filepath.Clean(dir)
	return nil
}

func localAuditPath(path string) bool {
	slash := strings.ReplaceAll(path, `\`, "/")
	if strings.HasPrefix(slash, "//") || strings.ContainsRune(path, 0) {
		return false
	}
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(slash, "/") {
			return false
		}
		if filepath.IsAbs(path) {
			slash = slash[len(filepath.VolumeName(path)):]
		}
	}
	if strings.Contains(slash, ":") {
		return false
	}
	for part := range strings.SplitSeq(slash, "/") {
		if part == ".." || deviceName.MatchString(part) {
			return false
		}
		if runtime.GOOS == "windows" && part != "." && (strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || (part != "" && !filepath.IsLocal(part))) {
			return false
		}
	}
	return true
}
