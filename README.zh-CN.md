# DB Lens MCP Server (`dblens-mcp`)

[English](README.md)

`dblens-mcp` 是一个 Go 编写的 MySQL MCP server。它通过 stdio 暴露工具，默认只读；写入和 `EXPLAIN ANALYZE` 由显式能力开关授权，并生成有界的本地调用日志。

> 当前范围：仅支持 MySQL 的 stdio MCP server。SQL 优化建议、打分和 Redis 支持是规划方向，尚未实现。

## 功能

- 基于 `mcp-go` v1.10.0 的 MCP stdio 传输。
- 默认只读；写入和 `EXPLAIN ANALYZE` 工具由显式能力开关授权。写入分为两层：普通写入需要 `write`，高危语句还需要 `dangerous_write`。
- 模式智能：`search_schema` 按关键词搜索表/字段名与注释；`get_schema_context` 一次获取最多 8 张表的结构。
- SQL 护栏：每条语句都会被解析，按语句的结构而不是开头的词判断类型。只允许单语句，禁止服务端文件访问；`query` 拒绝带行锁的查询和 `EXPLAIN ANALYZE`。无法解析为一条 MySQL 语句的文本会被拒绝。
- 数据库范围：未开启 `cross_database`（默认）时，语句只能访问配置中指定的数据库；`information_schema` 不受限制。
- 支持直连 MySQL 或通过 SSH 跳板机连接（私钥或 agent）。
- 严格 TOML 配置：未知字段启动失败；连接和 SSH 字段支持 `${ENV_VAR}`，缺失变量启动失败。
- 结果三层限流：行数、单元格字符数、总字节数；通过 `truncation_reasons` 告诉调用方下一步怎么取。
- 本地 JSONL 调用日志只记录有界元数据，包括每次 SQL 调用的语句类型和风险等级；默认不保存 SQL、结果值、凭据或原始错误。显式开启 `[audit] record_sql = true` 后，仅本地审计文件按提交原文记录 SQL（可能包含业务敏感数据或凭据），需自行管理该文件。
- 审计查看器可从 v3 日志生成 HTML 报告，展示返回大小、截断统计和开启开关时记录的 SQL 摘要与完整原文。
- MCP Server 模式下，stdout 只承载 MCP 协议消息，诊断信息写入 stderr。

## 环境要求

- 从源码构建：Go 1.27.2 或更高版本。
- 使用 MCP Server：可连接的 MySQL 账号和数据库，以及支持启动 stdio 服务的 MCP 客户端。

## 快速开始

```bash
go build -o dblens-mcp .
cp config.example.toml config.toml
export DB_PASSWORD='your-password'
./dblens-mcp --config ./config.toml
```

启动 MCP Server 时必须指定 `--config`。只支持 `--transport stdio`。

退出码：`0` 正常，`1` 运行时错误，`2` 参数或配置错误。

## MCP 客户端配置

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

建议通过客户端环境注入密钥，不要在配置文件中写明文密码。

## 工具

| 工具 | 可用条件 | 说明 |
|---|---|---|
| `list_tables` | 始终可用 | 列出表、类型与注释，支持游标分页 |
| `describe_table` | 始终可用 | 查看列（含注释）、索引、外键与表注释，可选返回建表语句 |
| `search_schema` | 始终可用 | 按关键词搜索表/字段名及注释 |
| `get_schema_context` | 始终可用 | 一次获取最多 8 张表的结构上下文 |
| `query` | 始终可用 | 执行只读 SQL 查询 |
| `execute` | `capabilities.write = true`；高危语句还需要 `capabilities.dangerous_write = true` | 执行写入 SQL |
| `explain` | `capabilities.explain_analyze = true` | 执行 `EXPLAIN ANALYZE`；查询会真实执行 |

只有已开启的工具会被注册。未注册的工具会在到达处理器之前被拒绝。

默认 `tools/list` 返回前五个工具。开启任一能力会增加一个工具，两项全开共七个。注解是给客户端的提示，不授予权限。用 `query` 执行普通 `EXPLAIN SELECT ...` 查看预估计划；`query` 拒绝 `EXPLAIN ANALYZE`，即使已开启会真实执行查询的 `explain` 工具。

### 控制查询结果

先选需要的列，再限制行数。下面是 `tools/call` 的 `params`，假设 `orders.id` 是唯一主键：

```json
{"name":"query","arguments":{"sql":"SELECT id, note FROM orders ORDER BY id","max_rows":2,"timeout_secs":3}}
```

`sql` 仍是唯一必填项。`max_rows` 和 `timeout_secs`（秒）传入时必须是正整数；`null` 等同省略，0、负数、小数、布尔值或字符串会返回 `invalid_input`。省略时用全局值，超出时取全局上限；父请求更早到期则以它为准。`max_rows` 不会自动补 `LIMIT`，也不保证减少数据库扫描量。

完整响应仍只有 `rows`、`row_count`（实际返回行数，不是总数）和 `truncated: false`。`truncated: true` 不只表示超行数。检查 `truncation_reasons` 的**所有**原因：

| 原因 | 下一步示例 |
|---|---|
| `rows` | 按稳定键继续。若上一批最后的 id 为 2：`SELECT id, note FROM orders WHERE id > 2 ORDER BY id LIMIT 2` |
| `cell_chars` | 文本只有前缀，JSON 前缀不一定能解析。默认上限下读取下一段：`SELECT SUBSTRING(note, 1001, 1000) FROM orders WHERE id = 1` |
| `result_bytes` | 只返回放得下的完整行，首行过大时可能返回 0 行。减少列和行：`SELECT id FROM orders WHERE id = 1` |

有 `cell_chars` 时，`truncated_cell_count` 是已返回行中被缩短的单元格总数。空间允许时，`truncated_cells` 最多列出前 20 个位置（从 0 开始的 `row` 和消歧后的 `column`）。主动取消为 `[cancelled]`，超时为 `[query_timeout]`，都不返回部分结果。**取消或超时不保证写入已回滚，不要自动重试写入。**

## 配置

将 `config.example.toml` 复制为 `config.toml`。未知字段会导致启动失败。

- `[source]`：`dsn` 和逐项配置二选一；`name` 是可选的审计标签；密钥使用 `${ENV_VAR}`。
- `[limits]`：`query_timeout = "10s"`（1s–5m）、`max_rows = 1000`（1–10000）、`pool_max_connections = 10`。
- 旧配置无需补键，重启后也会启用以下 `query` 专用默认值，单次请求不能覆盖：
  - `max_cell_chars = 1000`（0–100000 个 Unicode 码点；0 仅关闭文本截断）。
  - `max_result_bytes = 262144`（1024–16777216，不可关闭）。按 `content[0].text` 中业务 JSON 的 UTF-8 字节计，含转义和截断说明，不含 MCP 外层。
- `[capabilities]`：`write`、`dangerous_write`、`explain_analyze` 和 `cross_database` 默认为 `false`。`dangerous_write` 只在 `write` 开启时生效。未开启 `cross_database` 时，语句只能访问配置中指定的数据库（库名区分大小写）；`information_schema` 不受限制。
- `[audit]`：`record_sql` 默认为 `false`。设为 `true` 时，本地审计文件对 `query`、`execute`、`explain` 调用按提交原文记录 SQL（含被拒调用），并在 v3 事件中写入可选的 `sql` 与 `record_sql` 字段。SQL 原文可能含业务敏感数据或凭据，由开启者自行管理本地审计文件；诊断日志、工具响应与错误信息仍不输出原始 SQL。
- `[audit]`：默认目录为 `<home>/.dblens-mcp/audit`；`retention_days` 默认为 `30`。

`audit.dir` 的相对路径以配置文件所在目录为基准。修改配置后需重启服务。

> **请使用独立的审计目录。** 服务启动时会递归清理该目录及其子目录中超过 `retention_days` 天未修改的**所有文件**，包括 HTML 报告。需要长期保留的报告请保存到审计目录之外。设置 `retention_days = 0` 可关闭自动清理，不影响日志写入。

## 审计日志

启动时会用临时文件检查审计目录是否可写，检查后立即删除该临时文件。仅连接、握手或列出工具不会创建 JSONL 日志。首次写入有效审计记录时才创建本次运行的 JSONL 文件，后续调用共用该文件。

每个到达工具处理器的调用，无论成功还是失败，都记录一条审计事件。字段：

```text
v, timestamp, run_id, seq, client, source, tool, operation, sql_risk, sql, record_sql, rows,
duration_ms, ok, error, truncated, response_bytes, truncation_reasons, truncated_cell_count
```

```json
{"v":3,"timestamp":"2026-12-20T08:30:00.123Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","sql_risk":"read_only","rows":1,"duration_ms":2,"ok":true,"truncated":false,"response_bytes":51,"truncation_reasons":[],"truncated_cell_count":0}
```

`sql_risk` 是语句的风险等级（`read_only`、`write` 或 `dangerous`）。语句没有风险等级时不记录，例如它无法被解析。

`sql` 与 `record_sql` 是 v3 的可选字段，仅在开启 `record_sql` 时写入：`record_sql: true` 标记每次 SQL 工具调用；当该次调用带有不超过 1 MiB 的 SQL 文本时，`sql` 保存逐字原文。报告中事件明细的 SQL 列只显示开头一行、最多 50 个字符，详情面板的 SQL 框展示完整原文。

这是本地操作历史，不是合规审计证据。默认不会记录 SQL 原文；开启 `record_sql` 后仅记录提交给工具的 SQL 原文，仍不记录结果值、凭据或原始错误。写入失败只会在 stderr 告警，不会改变工具响应。

只有成功的 `query` 才记录最后四项。失败只记录错误分类，不记录诊断正文。列名和 `truncated_cells` 位置不会进入日志或报告。

## 审计日志查看器

**升级提示：** v0.5.0 查看器只读 v3 日志。混合目录会跳过其他版本，并在 stderr 和页面按版本显示跳过数。若检测到其他版本且没有有效 v3，退出码为 1，不生成、打开或覆盖报告。查看 v1 请使用 v0.2.0 查看器或已有 HTML；查看 v2 请使用 v0.4.0 查看器；其他版本请使用匹配的查看器。`--version` 仅改变显示的程序版本。

Events 的 Size 和 Truncated 筛选只适用于成功查询。打开详情可查看精确字节数、原因和计数。Statistics 的响应总量、均值和截断率也只统计成功查询，无样本时显示 `—`。

![Audit Viewer - Events](docs/images/audit-viewer-events.png)

![Audit Viewer - Statistics](docs/images/audit-viewer-statistics.png)

从本地 JSONL 日志生成 HTML 报告，支持搜索、筛选、查看事件详情和统计图表。查看器将报告路径输出到 stdout，无需指定 `--config`，也无需连接 MySQL 或启动 MCP Server。

```bash
./dblens-mcp audit-viewer
./dblens-mcp audit-viewer -dir /path/to/audit -output ./report.html
./dblens-mcp audit-viewer -open=false
```

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-dir` | `~/.dblens-mcp/audit` | 扫描 JSONL 文件的目录 |
| `-output` | 审计目录下带时间戳的 `audit-viewer-*.html` | 默认不覆盖已有文件。指定路径须以 `.html` 结尾，**同名文件会被覆盖**。 |
| `-max-events` | `50000` | 内嵌事件数上限 |
| `-max-embed-mb` | `32` | 内嵌事件 JSON 的大小上限（1 MB = 1,048,576 字节） |
| `-open` | `true` | 自动在浏览器中打开报告 |

查看器从最新事件开始嵌入明细，达到任一上限即停止。任一上限设为 `0` 时只生成汇总统计。未筛选时统计覆盖全部有效事件；分页和筛选后的统计只基于内嵌事件。
