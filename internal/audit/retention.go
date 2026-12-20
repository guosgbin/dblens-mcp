package audit

import (
	"os"
	"path/filepath"
	"time"
)

// pruneHistory removes audit files whose last write is older than days.
// It never touches files written after this run started.
func pruneHistory(dir string, started time.Time, days int64) error {
	if days <= 0 {
		return nil
	}
	cutoff := started.Add(-time.Duration(days) * 24 * time.Hour)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if err := pruneHistory(path, started, days); err != nil {
				return err
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}
