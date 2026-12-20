package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// Platform data-directory variables are decoys: the default uses only home.
	unused := filepath.Join(home, "unused")
	t.Setenv("LOCALAPPDATA", unused)
	t.Setenv("XDG_DATA_HOME", unused)
	t.Setenv("FIXTURE_SECRET", "not-for-logs")
	const source = "[source]\nhost='localhost'\ndatabase='demo'\n"
	cfg, err := Load(writeConfig(t, source))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Source.Name != "unknown" || cfg.Audit.RetentionDays != 30 || cfg.Audit.Dir != filepath.Join(home, ".dblens-mcp", "audit") {
		t.Fatalf("defaults: %q %+v", cfg.Source.Name, cfg.Audit)
	}
	for _, name := range []string{"A", "db._-01", strings.Repeat("a", 64)} {
		path := writeConfig(t, "[source]\ndsn='demo@tcp(localhost)/test'\nname='"+name+"'\n[audit]\ndir='log/${FIXTURE_SECRET}'\nretention_days=0")
		got, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Source.Name != name || got.Audit.RetentionDays != 0 || got.Audit.Dir != filepath.Join(filepath.Dir(path), "log", "${FIXTURE_SECRET}") {
			t.Fatalf("wrong alias or explicit options: %q %+v", got.Source.Name, got.Audit)
		}
	}
	for _, dir := range []string{"~/logs", filepath.Join(home, "logs")} {
		got, err := Load(writeConfig(t, source+"[audit]\ndir='"+dir+"'\nretention_days=7"))
		if err != nil {
			t.Fatal(err)
		}
		if got.Audit.Dir != filepath.Join(home, "logs") || got.Audit.RetentionDays != 7 {
			t.Fatalf("wrong override: %+v", got.Audit)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "logs")); !os.IsNotExist(err) {
		t.Fatal("config loading must not create directories")
	}
}

func TestAuditDefaultWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	const source = "[source]\nhost='localhost'\ndatabase='demo'\n"
	if _, err := Load(writeConfig(t, source)); err == nil || !strings.Contains(err.Error(), "set audit.dir") {
		t.Fatalf("expected missing audit dir error, got %v", err)
	}
	explicit := t.TempDir()
	cfg, err := Load(writeConfig(t, source+"[audit]\ndir='"+filepath.ToSlash(explicit)+"'\n"))
	if err != nil || cfg.Audit.Dir != explicit {
		t.Fatalf("explicit absolute directory should not need a home: %v %+v", err, cfg)
	}
}

func TestAuditConfigInvalid(t *testing.T) {
	t.Setenv("FIXTURE_ALIAS", "valid")
	for _, bad := range []string{
		"name=''",
		"name='${FIXTURE_ALIAS}'",
		"name='a b'",
		"name='bad+name'",
		"name='café'",
		"name='" + strings.Repeat("x", 65) + "'",
		"name='db'\ndsn='demo@tcp(localhost)/test'",
		"[audit]\ntypo=1",
		"[audit]\nretention_days=-1",
		"[audit]\nretention_days=1.5",
		"[audit]\nretention_days='1'",
		"[audit]\nretention_days=false",
	} {
		if _, err := Load(writeConfig(t, "[source]\nhost='localhost'\ndatabase='demo'\n"+bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, dir := range []string{
		"", " ", "..", "logs/../hidden", `logs\..\hidden`, "~other/logs", "//server/share",
		`\\host\share`, `\\?\C:\log`, `\\.\pipe\log`, `C:logs`, "NUL", "logs/COM1.txt", "smb://host/share",
	} {
		if _, err := Load(writeConfig(t, "[source]\ndsn='demo@tcp(localhost)/test'\n[audit]\ndir='"+dir+"'")); err == nil {
			t.Errorf("accepted directory %q", dir)
		}
	}
}
