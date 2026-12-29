<h1 align="center">DB Lens MCP Server</h1>

<p align="center">Let your AI assistant find MySQL tables and columns, inspect indexes, and run queries.<br>Read-only by default. Writes require explicit permission. Review tool calls locally.</p>

<p align="center">
  <a href="https://github.com/guosgbin/dblens-mcp/releases"><img alt="Download a release" src="https://img.shields.io/badge/GitHub-Releases-24292f"></a>
  <a href="go.mod"><img alt="Building from source requires Go 1.27.3 or later" src="https://img.shields.io/badge/Go-1.27.3%2B-007d9c"></a>
  <a href="LICENSE"><img alt="MIT License" src="https://img.shields.io/badge/License-MIT-yellow"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> · <a href="#usage-examples">Usage examples</a> · <a href="#mcp-tools">MCP tools</a> · <a href="#security-and-permissions">Security and permissions</a> · <a href="#audit-viewer">Audit viewer</a> · <a href="#reference">Reference</a>
</p>

<p align="center"><strong>English</strong> · <a href="README.zh-CN.md">简体中文</a></p>

## Highlights

- **Read-only by default** — Inspect schemas and query data as soon as you connect. Writes and `EXPLAIN ANALYZE` require explicit opt-in. High-risk writes require additional permission.
- **Schema discovery** — Find tables by column name or comment, even if you don't know the table name. Fetch schemas for up to 8 tables at once.
- **SQL checks** — DB Lens analyzes statement structure to determine the operation, risk level, and database scope. It rejects multiple statements in a single request and queries that lock rows.
- **Result limits** — Cap rows, characters per cell, and response size separately so one query doesn't fill your assistant's context window.
- **Private network access** — Connect directly to MySQL or through an SSH bastion host using a private key or SSH agent.
- **Local auditing** — Track tool calls, duration, and error categories. By default, logs contain neither SQL text nor query result values.
- **Local HTML reports** — Generate an HTML report from local logs to search events, apply filters, and explore statistics in your browser.

## Preview

Why did `EXPLAIN ANALYZE` fail once and succeed the next time? The last two rows below tell the story: `query` rejected the request, while the separately enabled `explain` tool ran the query. Click any row in **Events** to inspect the call.

![Audit viewer events in chronological order, showing the tool, operation, rows returned, duration, and status](docs/images/audit-viewer-events.png)

## Quick start

You'll need a **dedicated read-only MySQL account** and an MCP client that can launch a local `stdio` server. The steps below use a direct MySQL connection.

### 1. Get DB Lens

Download the archive for your operating system and CPU architecture from [GitHub Releases](https://github.com/guosgbin/dblens-mcp/releases). Extract `dblens-mcp` (`dblens-mcp.exe` on Windows). You don't need Go to run a prebuilt binary.

This README describes the current source tree. If you're using a release, follow the README and example configuration for that version. Older versions refuse to start if they encounter unknown configuration fields.

<details>
<summary>Build from source (Go 1.27.3 or later)</summary>

```bash
git clone https://github.com/guosgbin/dblens-mcp.git
cd dblens-mcp
go build -o dblens-mcp .
```

On Windows, use `dblens-mcp.exe` as the output filename.

</details>

### 2. Configure MySQL

Create `config.toml` and replace the host, port, database, and username with your connection details. Leave `${DB_PASSWORD}` as written. DB Lens reads the environment variable at startup.

```toml
[source]
host = "127.0.0.1"
port = 3306
database = "appdb"
user = "app_ro"
password = "${DB_PASSWORD}"
```

Using a DSN or an SSH bastion host? See the [full example configuration](config.example.toml). Restart DB Lens after changing the configuration.

> [!WARNING]
> Audit logs go to `~/.dblens-mcp/audit` by default. If you change `audit.dir`, choose a dedicated directory. At startup, the server deletes **all files** in that directory and its subdirectories that were last modified more than 30 days ago, including HTML reports. Adjust `retention_days` to change this period. Set it to `0` to disable cleanup without disabling logging.

### 3. Connect your MCP client

Add DB Lens as a local `stdio` server. If your client uses `mcpServers`, start with the example below. Replace both paths with **absolute paths** to the executable and configuration file.

```json
{
  "mcpServers": {
    "dblens-mcp": {
      "command": "/absolute/path/to/dblens-mcp",
      "args": ["--config", "/absolute/path/to/config.toml"]
    }
  }
}
```

Use your client's secret or environment settings to pass `DB_PASSWORD` to the DB Lens process it launches. The server won't start if the variable is missing or empty. Running `export` in another terminal won't change the environment of a client that's already running.

Save the configuration and reconnect. **Your client starts DB Lens** for you. You don't need to keep a separate terminal open.

### 4. Verify your first tool call

Ask your AI assistant:

> Use `list_tables` to list the tables visible in the current database and their comments. Inspect the schema only. Don't read any data from the tables.

Check that `list_tables` succeeded in your client. The result includes table names, types, and comments. An empty list is valid if no tables are visible.

- **No tools listed?** Check both absolute paths, verify that the server process receives `DB_PASSWORD`, and review the server's standard error output in your client logs.
- **Tools appear but the call fails?** Check the MySQL address, account permissions, and network connectivity. Discovering tools doesn't verify the database connection.

## Usage examples

Suppose you want to see recent orders but don't know the table names. Ask your assistant to explore the schema first, then read only the data you need:

| Goal | Example prompt |
| --- | --- |
| Find tables | Search table and column names and comments for “order”. Which tables are likely to hold orders and line items? |
| Check relationships | Inspect the columns, indexes, and foreign keys of those two tables. Which relationships have foreign key constraints, and which are you inferring from column names alone? |
| Fetch a small sample | From the orders table we identified, fetch the 10 most recent orders, newest first. Return only the order number, status, and creation time. |
| Inspect the query plan | Run plain `EXPLAIN` on that query. Explain how many rows MySQL expects to scan and which indexes it plans to use. Don't run `EXPLAIN ANALYZE`. |

## MCP tools

DB Lens registers five tools by default:

| Tool | Purpose |
| --- | --- |
| `list_tables` | List tables, types, and comments with pagination |
| `describe_table` | Inspect columns, indexes, foreign keys, and table comments, optionally including the `CREATE TABLE` statement |
| `search_schema` | Search table and column names and comments by keyword |
| `get_schema_context` | Fetch schemas for up to 8 tables in one call |
| `query` | Run read-only queries or use plain `EXPLAIN` to see an estimated query plan |

Two more tools are registered only when you [explicitly enable them](#security-and-permissions):

| Tool | Purpose | Required settings |
| --- | --- | --- |
| `execute` | Run writes, with additional authorization for high-risk statements | `write` for all writes, plus `dangerous_write` for high-risk writes |
| `explain` | Run `EXPLAIN ANALYZE`, which **actually executes the query** | `explain_analyze` |

<details>
<summary>Incomplete results? Check the default limits and how to fetch the rest</summary>

By default, `query` times out after 10 seconds and returns up to 1,000 rows, 1,000 Unicode code points per text cell, and 256 KiB of result JSON. Use `max_rows` and `timeout_secs` to lower the row limit and timeout for a single call. `max_rows` doesn't add a `LIMIT` clause to your SQL or guarantee that MySQL scans fewer rows.

`row_count` is the number of rows actually returned. If `truncated` is `true`, check **every reason** in `truncation_reasons`:

| Reason | How to continue |
| --- | --- |
| `rows` | Use a stable, unique sort key such as the primary key. Fetch the next batch starting after the last key returned. |
| `cell_chars` | Only the beginning of the text was returned. Use `SUBSTRING` to fetch it in chunks. Don't parse truncated JSON as a complete document. |
| `result_bytes` | Request fewer columns or rows. If the first row alone exceeds the limit, you may get zero rows even when the query has matches. |

</details>

## Security and permissions

DB Lens disables writes by default. Requests for disabled tools never reach their handlers. Restrict the MySQL account's privileges as well. Don't use an administrator account in place of configuring permissions.

| `[capabilities]` setting | Default | What it allows |
| --- | --- | --- |
| `write` | `false` | Ordinary writes, such as a single `INSERT ... VALUES` statement |
| `dangerous_write` | `false` | With `write` enabled, permits high-risk operations such as schema changes and updates or deletes without an effective `WHERE` clause. Has no effect on its own. |
| `explain_analyze` | `false` | Get actual execution plans through `explain`. The `query` tool still rejects `EXPLAIN ANALYZE`. |
| `cross_database` | `false` | Access databases other than the configured one. `information_schema` is accessible by default. |

> [!CAUTION]
> Cancelling a write or reaching a timeout **does not guarantee a rollback**. Check what actually changed before taking further action. Never retry a write automatically.

## Audit viewer

After your first tool call, run this command from the directory containing the executable:

```bash
./dblens-mcp audit-viewer
```

The viewer reads local JSONL logs from the default directory, prints the HTML report path, and tries to open the report in your browser. It doesn't need `--config` or a MySQL connection. Connecting a client or listing available tools alone doesn't create a log file.

You can generate the report without a network connection. When you open it, your browser loads Tailwind CSS from a CDN and fonts and icons from Google Fonts. Some styles and icons may be missing offline.

Which tools take the longest? In **Statistics**, compare call counts, success rates, and 95th-percentile (P95) durations by tool. Response size and truncation rate metrics include only successful `query` calls.

![Audit viewer statistics showing call trends, duration distribution, success rates, and query response sizes](docs/images/audit-viewer-statistics.png)

> [!WARNING]
> SQL text logging is off by default. If you set `record_sql = true` under `[audit]`, local logs may contain sensitive data or credentials, even in rejected SQL statements. Review logs and HTML reports before sharing them. A tool call record does not prove that a database transaction committed.

<details>
<summary>Choose a log directory, save a report, or run without a browser</summary>

If you customized `audit.dir`, point `-dir` to that directory. Save reports you want to keep outside the audit directory. Specifying `-output` overwrites any existing file at that path.

```bash
./dblens-mcp audit-viewer -dir /path/to/audit -output ./report.html -open=false
```

</details>

### Log versions and report coverage

The viewer built from the current source reads only v3 logs and skips other versions in mixed directories. Use viewer v0.2.0 for v1 logs and viewer v0.4.0 for v2 logs.

By default, the report embeds event details newest first, up to 50,000 events or 32 MiB, whichever comes first. Unfiltered statistics cover all valid events. Filtered statistics cover only embedded events. Relative time ranges use your browser's current time. Select **All time** when reviewing an older report.

## Reference

- [Example configuration](config.example.toml) — Database connections, SSH bastion hosts, query limits, permissions, and audit log retention.
- [Changelog](CHANGELOG.md) — Features and fixes by version.
- [Releases](https://github.com/guosgbin/dblens-mcp/releases) — Download a binary for your platform or find an older viewer.

## Local development

Build and run the tests from the repository root:

```bash
go build ./...
go test ./... -timeout 180s
```
