package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// envRef matches the only interpolation form the config supports: ${NAME}.
var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read configuration; check path and permissions")
	}
	// A UTF-8 BOM (Windows editors add one) would break the TOML parse.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	cfg := defaultConfig()
	dec := toml.NewDecoder(bytes.NewReader(data))
	// Strict decoding turns typos into startup errors instead of unsafe defaults.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, errors.New("check TOML syntax, field names and required environment variables")
	}
	if err := expandEnv(&cfg); err != nil {
		return nil, err
	}
	if err := validate(&cfg); err != nil {
		return nil, err
	}
	if err := resolveAudit(&cfg, path); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func defaultConfig() Config {
	return Config{
		Source: Source{Name: "unknown"},
		Audit: Audit{
			Dir:           defaultAuditDir(),
			RetentionDays: 30,
		},
		Limits: Limits{
			MaxCellChars:       1000,
			MaxResultBytes:     256 << 10,
			QueryTimeout:       "10s",
			MaxRows:            1000,
			PoolMaxConnections: 10,
		},
		Capabilities: Capabilities{},
	}
}

// expandEnv substitutes ${NAME} in the connection fields after parsing, so a literal "$" in the
// file and quotes inside an environment value are both kept as written. A missing variable is an
// error: using an empty value could connect with the wrong credentials.
func expandEnv(cfg *Config) error {
	fields := []*string{
		&cfg.Source.DSN, &cfg.Source.Host, &cfg.Source.Database,
		&cfg.Source.User, &cfg.Source.Password,
	}
	if ssh := cfg.Source.SSH; ssh != nil {
		fields = append(fields, &ssh.Host, &ssh.User, &ssh.Key, &ssh.Agent, &ssh.Passphrase, &ssh.HostKeyFingerprint)
	}
	for _, field := range fields {
		var missing []string
		expanded := envRef.ReplaceAllStringFunc(*field, func(ref string) string {
			name := envRef.FindStringSubmatch(ref)[1]
			// An empty value would silently connect with empty credentials; an
			// intentional empty value is written as a literal "" in the config.
			if value, ok := os.LookupEnv(name); ok && value != "" {
				return value
			}
			missing = append(missing, name)
			return ref
		})
		if len(missing) > 0 {
			return fmt.Errorf("environment variable %s is not set or is empty", strings.Join(missing, ", "))
		}
		*field = expanded
	}
	return nil
}

// validSource bounds the configured source label.
func validSource(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

// Validation fails closed: an invalid config must never enable writes implicitly.
var (
	errCellLimit = errors.New("limits.max_cell_chars must be an integer between 0 and 100000")
	errByteLimit = errors.New("limits.max_result_bytes must be an integer between 1024 and 16777216")
)

func validate(cfg *Config) error {
	if cfg.Limits.MaxCellChars < 0 || cfg.Limits.MaxCellChars > 100000 {
		return errCellLimit
	}
	if cfg.Limits.MaxResultBytes < 1024 || cfg.Limits.MaxResultBytes > 16<<20 {
		return errByteLimit
	}
	if !validSource(cfg.Source.Name) {
		return errors.New("source.name must be 1-64 ASCII letters, digits, underscores, dots or hyphens")
	}
	if cfg.Source.DSN == "" && cfg.Source.Host == "" {
		return errors.New("source requires dsn or host")
	}
	// Every connection field must come from one place: the DSN or the individual fields.
	if cfg.Source.DSN != "" && (cfg.Source.Host != "" || cfg.Source.User != "" || cfg.Source.Password != "" ||
		cfg.Source.Database != "" || cfg.Source.Port != 0) {
		return errors.New("source.dsn cannot be combined with individual connection fields")
	}
	// Without a database the tools would reach every database the account can see.
	if cfg.Source.DSN == "" && cfg.Source.Database == "" {
		return errors.New("source requires database")
	}

	// Port 0 means "unset" and takes the driver default; anything else must be a real port.
	if p := cfg.Source.Port; p < 0 || p > 65535 {
		return errors.New("source.port must be between 1 and 65535")
	}
	if ssh := cfg.Source.SSH; ssh != nil && (ssh.Port < 0 || ssh.Port > 65535) {
		return errors.New("source.ssh.port must be between 1 and 65535")
	}

	d, err := time.ParseDuration(cfg.Limits.QueryTimeout)
	if err != nil || d < time.Second || d > 5*time.Minute {
		return errors.New("limits.query_timeout must be between 1s and 5m")
	}
	if cfg.Limits.MaxRows < 1 || cfg.Limits.MaxRows > 10000 {
		return errors.New("limits.max_rows must be between 1 and 10000")
	}
	if cfg.Limits.PoolMaxConnections < 1 || cfg.Limits.PoolMaxConnections > 100 {
		return errors.New("limits.pool_max_connections must be between 1 and 100")
	}

	if ssh := cfg.Source.SSH; ssh != nil {
		if ssh.Host == "" || ssh.User == "" {
			return errors.New("source.ssh requires host and user")
		}
		if ssh.Key != "" && ssh.Agent != "" {
			return errors.New("source.ssh requires key or agent, not both")
		}
		// With neither field set, the SSH client falls back to the agent named by the environment.
		if ssh.Key == "" && ssh.Agent == "" && os.Getenv("SSH_AUTH_SOCK") == "" {
			return errors.New("source.ssh requires key, agent, or the SSH_AUTH_SOCK environment variable")
		}
		if ssh.Port == 0 {
			ssh.Port = 22
		}
	}
	return nil
}
