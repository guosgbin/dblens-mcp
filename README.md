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
- In server mode, stdout carries only MCP messages. Diagnostics go to stderr.

## Requirements

- To build from source: Go 1.27.2 or newer.
- To use the MCP server: a MySQL account and database, and an MCP client that can launch a stdio server.

## Quick start

```bash
go build -o dblens-mcp ./cmd/dblens-mcp
cp config.example.toml config.toml
export DB_PASSWORD='your-password'
./dblens-mcp --config ./config.toml
```

The MCP server requires `--config` and supports only `--transport stdio` in v1.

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

Relative `audit.dir` paths resolve against the config file directory. Restart the server after changing the config.

> **Use a dedicated audit directory.** At startup, the server deletes **all files** in this directory and its subdirectories last modified more than `retention_days` days ago, including HTML reports. Save reports you want to keep outside this directory. Set `retention_days = 0` to disable cleanup without disabling logging.

## Audit log

At startup the server checks directory writability with a temporary file and
immediately removes it. Connecting, initializing, or listing tools does not
create a JSONL log. The first valid audit record creates the run's JSONL file;
subsequent calls reuse it.

Each call that reaches a tool handler produces one record, whether it succeeds
or fails. Fields:

```text
v, timestamp, run_id, seq, client, source, tool, operation, rows,
duration_ms, ok, truncated, error
```

```json
{"v":1,"timestamp":"2026-12-20T08:30:00.123Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","rows":1,"duration_ms":2,"ok":true,"truncated":false}
```

This is local operation history, not compliance audit evidence. It never stores SQL text, result values, credentials, or raw errors. Write failures are warned on stderr and never change tool responses.

## Audit log viewer
![Audit Viewer - Events](docs/images/audit-viewer-events.png)

![Audit Viewer - Statistics](docs/images/audit-viewer-statistics.png)

Generate a searchable HTML report with event details, filters, and statistics.
The viewer reads local JSONL files and prints the report path to stdout.
It needs no `--config`, MySQL connection, or running MCP server.

```bash
./dblens-mcp audit-viewer
./dblens-mcp audit-viewer -dir /path/to/audit -output ./report.html
./dblens-mcp audit-viewer -open=false
```

| Flag | Default | Description |
|---|---|---|
| `-dir` | `~/.dblens-mcp/audit` | Directory to scan for JSONL files |
| `-output` | Timestamped `audit-viewer-*.html` in the audit directory | The default name avoids collisions. A custom path must end in `.html` and **overwrites an existing file**. |
| `-max-events` | `50000` | Maximum number of embedded events |
| `-max-embed-mb` | `32` | Maximum size of embedded event JSON in MB (1 MB = 1,048,576 bytes) |
| `-open` | `true` | Open the report in the browser |

The viewer embeds the newest events until either limit is reached. Set either limit to `0` for a summary-only report. Unfiltered statistics cover all valid events; pagination and filtered statistics use only embedded events.

## Development

```bash
go build ./...
go test ./... -timeout 180s
```

## Roadmap

- MySQL syntax-tree parsing
- SQL optimization hints and scoring
- Redis support
