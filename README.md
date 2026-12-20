# DB Lens MCP Server (`dblens-mcp`)

[中文版](README.zh-CN.md)

`dblens-mcp` is a Go-based MySQL MCP server. It exposes a small, read-only-by-default tool set over stdio and writes a bounded local call log.

> Current scope: a stdio MCP server for MySQL. SQL AST parsing, optimization hints, scoring, and Redis support are planned directions, not shipped features.

## Features

- MCP stdio transport built on `mcp-go` v1.10.0.
- Read-only by default; write and `EXPLAIN ANALYZE` tools are opt-in.
- SQL guardrails: one statement, no executable comments, no server-side file access.
- Direct MySQL connections or SSH-bastion connections.
- Strict TOML config with `${ENV_VAR}` expansion for secrets.
- Local JSONL audit log with bounded fields only.
- Diagnostics go to stderr; stdout carries MCP protocol messages only.

## Requirements

- Go 1.27.2 or newer.
- A MySQL account and database.
- An MCP client that can launch a stdio server.

## Quick start

```bash
go build -o dblens-mcp ./cmd/dblens-mcp
cp config.example.toml config.toml
export DB_PASSWORD='your-password'
./dblens-mcp --config ./config.toml
```

`--config` is required. v1 only supports `--transport stdio`.

Exit codes: `0` success, `1` runtime failure, `2` bad arguments or config.

## MCP client config

```json
{
  "mcpServers": {
    "dblens-mcp": {
      "command": "/absolute/path/to/dblens-mcp",
      "args": ["--config", "/absolute/path/to/config.toml"],
      "env": {
        "DB_PASSWORD": "your-password"
      }
    }
  }
}
```

Inject secrets through the client environment instead of storing plaintext passwords.

## Tools

| Tool | Availability | Description |
|---|---|---|
| `list_tables` | Always | List table names with keyset pagination |
| `describe_table` | Always | Show columns and indexes |
| `query` | Always | Run a read-only SQL query |
| `execute` | `capabilities.write = true` | Run write SQL |
| `explain` | `capabilities.explain_analyze = true` | Run `EXPLAIN ANALYZE`; the query is actually executed |

Only enabled tools are registered. Unregistered tools are rejected before reaching a handler.

## Configuration

Copy `config.example.toml` to `config.toml`. Unknown fields fail startup.

- `[source]`: use either `dsn` or individual fields, not both. `name` is an optional audit label; secrets use `${ENV_VAR}`.
- `[limits]`: defaults are `query_timeout = "10s"`, `max_rows = 1000`, `pool_max_connections = 10`.
- `[capabilities]`: `write` and `explain_analyze` default to `false`.
- `[audit]`: default directory is `<home>/.dblens-mcp/audit`; `retention_days` defaults to `30`.

Relative audit paths resolve against the config file directory. Config is loaded once at startup; reconnect after changes.

## Audit log

One JSONL record is written per reachable tool call. Fields:

```text
v, timestamp, run_id, seq, client, source, tool, operation, rows,
duration_ms, ok, truncated, error
```

```json
{"v":1,"timestamp":"2026-12-20T08:30:00.123Z","run_id":"9619a1de-...","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","rows":1,"duration_ms":2,"ok":true,"truncated":false}
```

This is local operation history, not compliance audit evidence. It never stores SQL text, result values, credentials, or raw errors. Write failures are warned on stderr and never change tool responses.

## Development

```bash
go build ./...
go test ./... -timeout 180s
```

## Roadmap

- MySQL syntax-tree parsing
- SQL optimization hints and scoring
- Redis support
