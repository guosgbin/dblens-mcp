package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guosgbin/dblens-mcp/internal/config"
)

// The shipped example is the first thing a user copies, so it has to load.
func TestExampleDSNLoads(t *testing.T) {
	t.Setenv("DB_PASSWORD", "secret")
	example := filepath.Join("..", "..", "config.example.toml")
	direct, err := config.Load(example)
	if err != nil {
		t.Fatalf("load example configuration: %v", err)
	}
	want, err := MySQLConfig(direct)
	if err != nil {
		t.Fatalf("parse individual connection fields: %v", err)
	}
	data, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, candidate := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(candidate, "# dsn = ") {
			line = strings.TrimPrefix(candidate, "# ")
			break
		}
	}
	if line == "" {
		t.Fatal("config.example.toml has no commented dsn example")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	body := "[source]\n" + line + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	mc, err := MySQLConfig(cfg)
	if err != nil {
		t.Fatalf("the example DSN is rejected by the driver: %v", err)
	}
	if mc.User != "app_ro" || mc.DBName != "appdb" || mc.Addr != "127.0.0.1:3306" || mc.Passwd != "secret" {
		t.Fatalf("example DSN parsed as user=%q db=%q addr=%q", mc.User, mc.DBName, mc.Addr)
	}
	if mc.User != want.User || mc.DBName != want.DBName || mc.Addr != want.Addr || mc.Passwd != want.Passwd {
		t.Fatal("example DSN and individual fields must describe the same connection")
	}
}

func TestMySQLConfigRejectsDSNWithoutDatabase(t *testing.T) {
	_, err := MySQLConfig(&config.Config{Source: config.Source{DSN: "u:p@tcp(127.0.0.1:3306)/"}})
	if err == nil || !strings.Contains(err.Error(), "database") {
		t.Fatalf("expected a missing-database error, got %v", err)
	}
}
