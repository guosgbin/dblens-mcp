# DB Lens MCP Server (`dblens-mcp`)

[English](README.md)

`dblens-mcp` 是一个 Go 编写的 MySQL MCP server。它通过 stdio 暴露一组默认只读的工具，并写入有界的本地调用日志。

> 当前范围：仅支持 MySQL 的 stdio MCP server。SQL 语法树解析、优化建议、打分和 Redis 支持是规划方向，尚未实现。

## 功能

- 基于 `mcp-go` v1.10.0 的 MCP stdio 传输。
- 默认只读；写入工具和 `EXPLAIN ANALYZE` 工具需要显式开启。
- SQL 护栏：只允许单语句，禁止可执行注释，禁止服务端文件访问。
- 支持直连 MySQL 或通过 SSH 跳板机连接。
- 严格 TOML 配置，使用 `${ENV_VAR}` 注入敏感信息。
- 本地 JSONL 调用日志只包含有界字段。
- MCP Server 模式下，stdout 只承载 MCP 协议消息，诊断信息写入 stderr。

## 环境要求

- 从源码构建：Go 1.27.2 或更高版本。
- 使用 MCP Server：可连接的 MySQL 账号和数据库，以及支持启动 stdio 服务的 MCP 客户端。

## 快速开始

```bash
go build -o dblens-mcp ./cmd/dblens-mcp
cp config.example.toml config.toml
export DB_PASSWORD='your-password'
./dblens-mcp --config ./config.toml
```

启动 MCP Server 时必须指定 `--config`。v1 只支持 `--transport stdio`。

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
| `list_tables` | 始终可用 | 列出表名，支持游标分页 |
| `describe_table` | 始终可用 | 查看列和索引 |
| `query` | 始终可用 | 执行只读 SQL 查询 |
| `execute` | `capabilities.write = true` | 执行写入 SQL |
| `explain` | `capabilities.explain_analyze = true` | 执行 `EXPLAIN ANALYZE`；查询会真实执行 |

只有已开启的工具会被注册。未注册的工具会在到达处理器之前被拒绝。

## 配置

将 `config.example.toml` 复制为 `config.toml`。未知字段会导致启动失败。

- `[source]`：`dsn` 和逐项配置二选一；`name` 是可选的审计标签；密钥使用 `${ENV_VAR}`。
- `[limits]`：默认值为 `query_timeout = "10s"`、`max_rows = 1000`、`pool_max_connections = 10`。
- `[capabilities]`：`write` 和 `explain_analyze` 默认为 `false`。
- `[audit]`：默认目录为 `<home>/.dblens-mcp/audit`；`retention_days` 默认为 `30`。

`audit.dir` 的相对路径以配置文件所在目录为基准。修改配置后需重启服务。

> **请使用独立的审计目录。** 服务启动时会递归清理该目录及其子目录中超过 `retention_days` 天未修改的**所有文件**，包括 HTML 报告。需要长期保留的报告请保存到审计目录之外。设置 `retention_days = 0` 可关闭自动清理，不影响日志写入。

## 审计日志

启动时会用临时文件检查审计目录是否可写，检查后立即删除该临时文件。仅连接、握手或列出工具不会创建 JSONL 日志。首次写入有效审计记录时才创建本次运行的 JSONL 文件，后续调用共用该文件。

每个到达工具处理器的调用，无论成功还是失败，都记录一条审计事件。字段：

```text
v, timestamp, run_id, seq, client, source, tool, operation, rows,
duration_ms, ok, truncated, error
```

```json
{"v":1,"timestamp":"2026-12-20T08:30:00.123Z","run_id":"9619a1de-5f3a-7fef-8dd7-bc689964d033","seq":2,"client":"demo","source":"mysql-dev","tool":"query","operation":"SELECT","rows":1,"duration_ms":2,"ok":true,"truncated":false}
```

这是本地操作历史，不是合规审计证据。它不会记录 SQL 原文、结果值、凭据或原始错误。写入失败只会在 stderr 告警，不会改变工具响应。

## 审计日志查看器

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

## 开发

```bash
go build ./...
go test ./... -timeout 180s
```

## 路线图

- MySQL 语法树解析
- SQL 优化建议和打分
- Redis 支持
