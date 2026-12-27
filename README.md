# DB Lens MCP Server (`dblens-mcp`)

[中文版](README.zh-CN.md)

`dblens-mcp` is a Go-based MySQL MCP server. It exposes tools over stdio, read-only by default; write and `EXPLAIN ANALYZE` tools are enabled only by explicit capability switches, with a bounded local call log.

> Current scope: a stdio MCP server for MySQL. SQL optimization hints, scoring, and Redis support are planned directions, not shipped features.

## Features

- MCP stdio transport built on `mcp-go` v1.10.0.
- Read-only by default; write and `EXPLAIN ANALYZE` tools are enabled only by explicit capability switches. Write has two levels: ordinary writes need `write`, high-risk statements also need `dangerous_write`.
- Schema intelligence: `search_schema` locates tables and columns by keyword across names and comments; `get_schema_context` fetches up to 8 tables' structure in one call.
- SQL guardrails: each statement is parsed and judged by its structure, not by its first keyword. One statement only, no server-side file access; `query` rejects locking reads and `EXPLAIN ANALYZE`. Text that does not parse as one MySQL statement is refused.
- Database scope: with `cross_database` off (the default), a statement may only name the configured database; `information_schema` is always allowed.
- Direct MySQL connections or SSH-bastion connections (private key or agent).
- Strict TOML config: unknown fields fail startup; connection and SSH fields support `${ENV_VAR}`, and missing variables fail startup.
- Result limits at three levels: rows, cell characters, and total bytes; `truncation_reasons` tells the caller what to fetch next.
- Local JSONL audit log with bounded metadata only, including each statement's type and risk level. By default no SQL text, result values, credentials or raw errors are stored; setting `[audit] record_sql = true` opts into recording the submitted SQL verbatim in the local audit file only (it may contain sensitive literals).
- Audit viewer generates HTML reports from v3 logs, including response size and truncation statistics.
- In server mode, stdout carries only MCP messages. Diagnostics go to stderr.

## Requirements

- To build from source: Go 1.27.2 or newer.
- To use the MCP server: a MySQL account and database, and an MCP client that can launch a stdio server.

## Quick start

```bash
go build -o dblens-mcp .
cp config.example.toml config.toml
export DB_PASSWORD='your-password'
./dblens-mcp --config ./config.toml
```

The MCP server requires `--config` and supports only `--transport stdio`.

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
| `list_tables` | Always | List tables with type and comment, keyset pagination |
| `describe_table` | Always | Show columns with comments, indexes, foreign keys and table comment; optional DDL |
| `search_schema` | Always | Search table/column names and comments for a keyword |
| `get_schema_context` | Always | Fetch structure for up to 8 tables in one call |
| `query` | Always | Run a read-only SQL query |
| `execute` | `capabilities.write = true`; high-risk statements also need `capabilities.dangerous_write = true` | Run write SQL |
| `explain` | `capabilities.explain_analyze = true` | Run `EXPLAIN ANALYZE`; the query is actually executed |

Only enabled tools are registered. Unregistered tools are rejected before reaching a handler.

By default `tools/list` returns the first five tools. Each switch adds one, for seven with both enabled. Annotations are hints, not permissions. Use `query` with plain `EXPLAIN SELECT ...` for estimates. `query` rejects `EXPLAIN ANALYZE` even when the separate `explain` tool is enabled to execute the query.

### Query result control

Select only the columns you need, then limit the sample. These `tools/call` parameters assume `orders.id` is the primary key:

```json
{"name":"query","arguments":{"sql":"SELECT id, note FROM orders ORDER BY id","max_rows":2,"timeout_secs":3}}
```

Only `sql` is required. `max_rows` and `timeout_secs` (seconds) must be positive integers when supplied; `null` behaves like omission, and zero, negative numbers, fractions, booleans or strings return `invalid_input`. Omitted values inherit the global limits; larger values are capped. An earlier parent deadline wins. `max_rows` does not add `LIMIT` to SQL or guarantee less work for MySQL.

Complete results still contain only `rows`, `row_count` (rows delivered, not a total) and `truncated: false`. `truncated: true` means more than a row limit. Check **all** entries in `truncation_reasons`:

| Reason | Example recovery |
|---|---|
| `rows` | Continue by stable key. If the last id was 2: `SELECT id, note FROM orders WHERE id > 2 ORDER BY id LIMIT 2` |
| `cell_chars` | Text is a prefix; a JSON prefix may not parse. With the default limit, read the next slice: `SELECT SUBSTRING(note, 1001, 1000) FROM orders WHERE id = 1` |
| `result_bytes` | Only whole rows fit, possibly none if the first is too large. Select fewer columns and rows: `SELECT id FROM orders WHERE id = 1` |

With `cell_chars`, `truncated_cell_count` counts all shortened cells in delivered rows. If space permits, `truncated_cells` lists up to the first 20 positions (zero-based `row` and disambiguated `column`). Cancellation (`[cancelled]`) and timeout (`[query_timeout]`) return no partial results. **Neither guarantees rollback of a write. Never retry a write automatically.**

## Configuration

Copy `config.example.toml` to `config.toml`. Unknown fields fail startup.

- `[source]`: use either `dsn` or individual fields, not both. `name` is an optional audit label; secrets use `${ENV_VAR}`.
- `[limits]`: `query_timeout = "10s"` (1s–5m), `max_rows = 1000` (1–10000), `pool_max_connections = 10`.
- Old configurations inherit these `query`-only defaults on restart. Neither can be overridden per request:
  - `max_cell_chars = 1000` (0–100000 Unicode code points; 0 disables only text shortening).
  - `max_result_bytes = 262144` (1024–16777216; cannot be disabled). Counts UTF-8 bytes of the result JSON in `content[0].text`, including escapes and truncation metadata, not the MCP envelope.
- `[capabilities]`: `write`, `dangerous_write`, `explain_analyze` and `cross_database` default to `false`. `dangerous_write` has no effect unless `write` is on. With `cross_database` off, statements may only name the configured database (compared with regard to letter case); `information_schema` is exempt.
- `[audit]`: default directory is `<home>/.dblens-mcp/audit`; `retention_days` defaults to `30`; `record_sql` defaults to `false`. Setting `record_sql = true` records the verbatim SQL submitted to `query`, `execute` and `explain` (including refused calls) in the local JSONL file, and adds optional `sql` / `record_sql` fields to the v3 format. The recorded SQL may contain business-sensitive data or credentials; you are responsible for managing the local audit files. Diagnostic logs, tool responses and error messages still never print raw SQL.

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
v, timestamp, run_id, seq, client, source, tool, operation, sql_risk, sql, record_sql, rows,
duration_ms, ok, error, truncated, response_bytes, truncation_reasons, truncated_cell_count
```

```json
{"v":3,"timestamp":"2026-12-20T08:30:00.123Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","rows":1,"duration_ms":2,"ok":true,"truncated":false,"response_bytes":51,"truncation_reasons":[],"truncated_cell_count":0}
```

`sql_risk` is the risk level of the statement (`read_only`, `write` or `dangerous`). It is left out when the statement has none, for example because it could not be parsed.

`sql` and `record_sql` are optional v3 fields written only when `[audit] record_sql = true`: `record_sql: true` marks every SQL-tool call, and `sql` holds the verbatim submitted SQL when the call had SQL text up to 1 MiB. The report shows a one-line, 50-codepoint SQL preview in the events table and the full SQL in the event drawer.

This is local operation history, not compliance audit evidence. By default it never stores SQL text; with `record_sql = true` it stores the submitted SQL only, never result values, credentials or raw errors. Write failures are warned on stderr and never change tool responses.

Only successful `query` calls include the last four fields. Failures record the error category, not the diagnostic text. Column names and `truncated_cells` positions never enter logs or reports.

## Audit log viewer

**Upgrade:** The v0.5.0 Viewer reads only v3 logs. Mixed directories skip other versions and show counts by version on stderr and in the report. If other versions are found without any valid v3 events, the Viewer exits with code 1 without creating, opening or overwriting a report. For v1, use the v0.2.0 Viewer or existing HTML; for v2, use the v0.4.0 Viewer; for other versions, use a matching Viewer. `--version` changes only the displayed program version.

Events shows Size and filters by Truncated for successful queries only. Open Details for exact bytes, reasons and counts. Statistics uses only successful queries for total size, average size and truncation rate, displaying `—` without samples.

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
