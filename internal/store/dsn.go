package store

import (
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/go-sql-driver/mysql"
	"github.com/guosgbin/dblens-mcp/internal/config"
)

const MYSQL_PORT = 3306

// MySQLConfig converts the user config into a driver config; DialFunc is set by the caller as needed.
func MySQLConfig(cfg *config.Config) (*mysql.Config, error) {
	if cfg.Source.DSN != "" {
		mc, err := mysql.ParseDSN(cfg.Source.DSN)
		if err != nil {
			return nil, fmt.Errorf("cannot parse source.dsn: %w", err)
		}
		// A DSN without a database name would give the tools every database the account can reach.
		if mc.DBName == "" {
			return nil, errors.New("source.dsn must include a database name")
		}
		mc.ParseTime = true
		mc.MultiStatements = false
		return mc, nil
	}
	port := cfg.Source.Port
	if port == 0 {
		port = MYSQL_PORT
	}
	mc := mysql.NewConfig()
	mc.User = cfg.Source.User
	mc.Passwd = cfg.Source.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(cfg.Source.Host, strconv.Itoa(port))
	mc.DBName = cfg.Source.Database
	mc.ParseTime = true
	mc.MultiStatements = false
	return mc, nil
}
