package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaultsAndEnvInterpolation(t *testing.T) {
	t.Setenv("TEST_DB_PASSWORD", "s3cret")
	p := writeConfig(t, `
[source]
host = "127.0.0.1"
port = 3306
database = "appdb"
user = "app"
password = "${TEST_DB_PASSWORD}"
`)

	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Password != "s3cret" {
		t.Fatalf("env interpolation failed: %q", cfg.Source.Password)
	}
	if cfg.Limits.MaxRows != 1000 || cfg.Limits.QueryTimeout != "10s" || cfg.Limits.PoolMaxConnections != 10 || cfg.Limits.MaxCellChars != 1000 || cfg.Limits.MaxResultBytes != 262144 {
		t.Fatalf("wrong defaults: %+v", cfg.Limits)
	}
	if cfg.Capabilities.Write || cfg.Capabilities.ExplainAnalyze ||
		cfg.Capabilities.DangerousWrite || cfg.Capabilities.CrossDatabase {
		t.Fatalf("high-risk switches must be off by default: %+v", cfg.Capabilities)
	}
}

// dangerous_write and cross_database are optional switches. dangerous_write
// without write is accepted at load time: the execute tool is then not
// registered, so the switch simply has nothing to widen.
func TestLoadCapabilitySwitches(t *testing.T) {
	const base = "[source]\nhost='x'\ndatabase='d'\n[capabilities]\n"
	cfg, err := Load(writeConfig(t, base+"write=true\ndangerous_write=true\ncross_database=true\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Capabilities.Write || !cfg.Capabilities.DangerousWrite || !cfg.Capabilities.CrossDatabase {
		t.Fatalf("switches not loaded: %+v", cfg.Capabilities)
	}
	cfg, err = Load(writeConfig(t, base+"dangerous_write=true\n"))
	if err != nil || cfg.Capabilities.Write || !cfg.Capabilities.DangerousWrite {
		t.Fatalf("dangerous_write without write: %+v, %v", cfg.Capabilities, err)
	}
}

// [audit].record_sql defaults to false and is a strict boolean switch.
func TestLoadRecordSQLSwitch(t *testing.T) {
	const base = "[source]\nhost='x'\ndatabase='d'\n[audit]\n"
	cfg, err := Load(writeConfig(t, base+"dir='logs'\n"))
	if err != nil || cfg.Audit.RecordSQL {
		t.Fatalf("default: %+v, %v", cfg.Audit, err)
	}
	cfg, err = Load(writeConfig(t, base+"dir='logs'\nrecord_sql = true\n"))
	if err != nil || !cfg.Audit.RecordSQL {
		t.Fatalf("explicit true: %+v, %v", cfg.Audit, err)
	}
	cfg, err = Load(writeConfig(t, base+"dir='logs'\nrecord_sql = false\n"))
	if err != nil || cfg.Audit.RecordSQL {
		t.Fatalf("explicit false: %+v, %v", cfg.Audit, err)
	}
	for _, bad := range []string{`record_sql = "yes"`, `record_sql = 1`} {
		_, err := Load(writeConfig(t, base+"dir='logs'\n"+bad+"\n"))
		if err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
}

func TestLoadRejectsDangerousConfig(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown field", "[source]\nhost='x'\nbogus=1\n", "check TOML syntax, field names and required environment variables"},
		{"bad max_rows", "[source]\nhost='x'\ndatabase='d'\n[limits]\nmax_rows=0\n", "max_rows"},
		{"dsn and host", "[source]\ndsn='u:p@tcp(x)/d'\nhost='x'\n", "cannot be combined with individual connection fields"},
		{"dsn and database", "[source]\ndsn='u:p@tcp(x)/d'\ndatabase='other'\n", "cannot be combined with individual connection fields"},
		{"dsn and port", "[source]\ndsn='u:p@tcp(x)/d'\nport=3307\n", "cannot be combined with individual connection fields"},
		// Without a database the tool would look at every database the account can reach.
		{"no database", "[source]\nhost='x'\nuser='u'\n", "requires database"},
		{"ssh key and agent", "[source]\nhost='x'\ndatabase='d'\n[source.ssh]\nhost='b'\nuser='u'\nkey='k'\nagent='a'\n", "key or agent"},
		{"ssh without key, agent or env", "[source]\nhost='x'\ndatabase='d'\n[source.ssh]\nhost='b'\nuser='u'\n", "SSH_AUTH_SOCK"},
		// An out-of-range port surfaces later as an opaque dial failure; name the field instead.
		{"negative port", "[source]\nhost='x'\ndatabase='d'\nport=-1\n", "source.port"},
		{"huge port", "[source]\nhost='x'\ndatabase='d'\nport=70000\n", "source.port"},
		{"huge ssh port", "[source]\nhost='x'\ndatabase='d'\n[source.ssh]\nhost='b'\nuser='u'\nkey='k'\nport=70000\n", "ssh.port"},
		// The tool list was replaced by the write/explain_analyze switches; old configs must fail loudly.
		{"removed tools list", "[source]\nhost='x'\ndatabase='d'\n[capabilities]\ntools=['query']\n", "check TOML syntax, field names and required environment variables"},
		{"unknown capability", "[source]\nhost='x'\ndatabase='d'\n[capabilities]\nbogus=true\n", "check TOML syntax, field names and required environment variables"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// A running ssh-agent on the test machine must not satisfy the SSH check.
			t.Setenv("SSH_AUTH_SOCK", "")
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadSSHAgentFromEnvironment(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	cfg, err := Load(writeConfig(t, "[source]\nhost='x'\ndatabase='d'\n[source.ssh]\nhost='b'\nuser='u'\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.SSH.Key != "" || cfg.Source.SSH.Agent != "" {
		t.Fatalf("expected the environment agent to be used, got %+v", cfg.Source.SSH)
	}
}

func TestLoadKeepsLiteralDollarSign(t *testing.T) {
	cfg, err := Load(writeConfig(t, "[source]\nhost='x'\ndatabase='d'\nuser='u'\npassword=\"p$ssword\"\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Password != "p$ssword" {
		t.Fatalf("a literal $ changed the password: %q", cfg.Source.Password)
	}
}

func TestLoadSubstitutesEnvironmentValueVerbatim(t *testing.T) {
	t.Setenv("TEST_TOML_PASSWORD", "a\"b\\c\nd")
	cfg, err := Load(writeConfig(t, "[source]\nhost='x'\ndatabase='d'\nuser='u'\npassword=\"${TEST_TOML_PASSWORD}\"\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Password != "a\"b\\c\nd" {
		t.Fatalf("environment value was altered: %q", cfg.Source.Password)
	}
}

// Windows editors save TOML with a UTF-8 BOM; the config must still load.
func TestLoadToleratesUTF8BOM(t *testing.T) {
	cfg, err := Load(writeConfig(t, "\xef\xbb\xbf[source]\nhost='x'\ndatabase='d'\nuser='u'\npassword='p'\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Source.Host != "x" {
		t.Fatalf("BOM corrupted the config: %+v", cfg.Source)
	}
}

func TestLoadRejectsMissingEnvironmentVariable(t *testing.T) {
	const name = "MYSQL_MCP_TEST_UNSET_VARIABLE"
	os.Unsetenv(name)
	_, err := Load(writeConfig(t, "[source]\nhost='x'\ndatabase='d'\nuser='u'\npassword=\"${"+name+"}\"\n"))
	if err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("expected an error naming %s, got %v", name, err)
	}
}

// A variable that is set but empty would silently connect with empty credentials;
// an intentional empty value is written as a literal "" in the config instead.
func TestLoadRejectsEmptyEnvironmentVariable(t *testing.T) {
	t.Setenv("MYSQL_MCP_TEST_EMPTY_VARIABLE", "")
	_, err := Load(writeConfig(t, "[source]\nhost='x'\ndatabase='d'\nuser='u'\npassword=\"${MYSQL_MCP_TEST_EMPTY_VARIABLE}\"\n"))
	if err == nil || !strings.Contains(err.Error(), "MYSQL_MCP_TEST_EMPTY_VARIABLE") {
		t.Fatalf("expected an error naming the empty variable, got %v", err)
	}
}

func TestValidSource(t *testing.T) {
	for _, s := range []string{"A", "db._-01", strings.Repeat("a", 64)} {
		if !validSource(s) {
			t.Errorf("validSource(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "a b", "bad+name", "café", strings.Repeat("x", 65)} {
		if validSource(s) {
			t.Errorf("validSource(%q) = true, want false", s)
		}
	}
}

func TestResultLimits(t *testing.T) {
	const base = "[source]\nhost='localhost'\ndatabase='fixture'\n[limits]\n"
	for _, body := range []string{"max_cell_chars=0\nmax_result_bytes=1024", "max_cell_chars=100000\nmax_result_bytes=16777216"} {
		if _, err := Load(writeConfig(t, base+body)); err != nil {
			t.Error(body, err)
		}
	}
	for key, values := range map[string][]string{"max_cell_chars": {"-1", "100001"}, "max_result_bytes": {"0", "1023", "16777217"}} {
		for _, v := range values {
			_, err := Load(writeConfig(t, base+key+"="+v))
			if err == nil || !strings.Contains(err.Error(), "limits."+key) {
				t.Errorf("%s=%s: %v", key, v, err)
			}
		}
	}
	for key, values := range map[string][]string{"max_cell_chars": {"true", "'SECRET'", "1.5"}, "max_result_bytes": {"'SECRET'", "[]"}} {
		for _, v := range values {
			_, err := Load(writeConfig(t, base+key+"="+v))
			if err == nil || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("%s=%s: %v", key, v, err)
			}
		}
	}
}
