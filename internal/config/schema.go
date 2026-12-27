// Package config loads, defaults and validates the user's TOML configuration.
package config

type Config struct {
	Audit        Audit        `toml:"audit"`
	Source       Source       `toml:"source"`
	Limits       Limits       `toml:"limits"`
	Capabilities Capabilities `toml:"capabilities"`
}

type Audit struct {
	Dir           string `toml:"dir"`
	RetentionDays int64  `toml:"retention_days"`
	RecordSQL     bool   `toml:"record_sql"`
}

type Source struct {
	Name     string     `toml:"name"`
	DSN      string     `toml:"dsn"`
	Host     string     `toml:"host"`
	Port     int        `toml:"port"`
	Database string     `toml:"database"`
	User     string     `toml:"user"`
	Password string     `toml:"password"`
	SSH      *SSHConfig `toml:"ssh"`
}

type SSHConfig struct {
	Host               string `toml:"host"`
	Port               int    `toml:"port"`
	User               string `toml:"user"`
	Key                string `toml:"key"`
	Agent              string `toml:"agent"`
	Passphrase         string `toml:"passphrase"`
	HostKeyFingerprint string `toml:"host_key_fingerprint"`
}

type Limits struct {
	MaxCellChars       int    `toml:"max_cell_chars"`
	MaxResultBytes     int    `toml:"max_result_bytes"`
	QueryTimeout       string `toml:"query_timeout"`
	MaxRows            int    `toml:"max_rows"`
	PoolMaxConnections int    `toml:"pool_max_connections"`
}

type Capabilities struct {
	Write          bool `toml:"write"`
	DangerousWrite bool `toml:"dangerous_write"`
	ExplainAnalyze bool `toml:"explain_analyze"`
	CrossDatabase  bool `toml:"cross_database"`
}
