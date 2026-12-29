<h1 align="center">DB Lens MCP Server</h1>

<p align="center">让 AI 助手直接查找 MySQL 表和字段、查看索引、执行查询。<br>默认只读，写入需授权，工具调用可在本地回看。</p>

<p align="center">
  <a href="https://github.com/guosgbin/dblens-mcp/releases"><img alt="下载发行版" src="https://img.shields.io/badge/GitHub-Releases-24292f"></a>
  <a href="go.mod"><img alt="从源码构建需要 Go 1.27.3 或更高版本" src="https://img.shields.io/badge/Go-1.27.3%2B-007d9c"></a>
  <a href="LICENSE"><img alt="MIT 许可证" src="https://img.shields.io/badge/License-MIT-yellow"></a>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> · <a href="#使用示例">使用示例</a> · <a href="#mcp-工具">MCP 工具</a> · <a href="#安全与权限">安全与权限</a> · <a href="#审计查看器">审计查看器</a> · <a href="#参考文档">参考文档</a>
</p>

<p align="center"><a href="README.md">English</a> · <strong>简体中文</strong></p>

## 核心特性

- **默认只读**：接入后即可查看表结构和查询数据。写入和 `EXPLAIN ANALYZE` 需要显式开启，高风险写入还需额外授权。
- **结构检索**：不知道表名也能按字段名或注释查找，一次最多获取 8 张表的结构。
- **SQL 检查**：按语句结构判断操作类型、风险等级和访问范围，拒绝多条语句和带锁查询。
- **结果限制**：分别限制返回行数、单元格字符数和响应大小，避免一次查询占用过多上下文。
- **内网访问**：支持直连 MySQL，也可以通过 SSH 跳板机连接，使用私钥或 SSH Agent 认证。
- **本地审计**：记录工具调用、耗时和错误类别，默认不保存 SQL 原文或查询结果值。
- **本地 HTML 报告**：将本地调用记录生成 HTML 文件，在浏览器中搜索、筛选和查看统计。

## 产品预览

为什么 `EXPLAIN ANALYZE` 一次失败、一次成功？下图最后两行给出了线索：`query` 拒绝了请求，而单独授权的 `explain` 实际执行了查询。在 **Events** 中点击一行即可查看调用详情。

![审计查看器的事件明细：按时间查看工具、操作、返回行数、耗时和状态](docs/images/audit-viewer-events.png)

## 快速开始

准备一个可访问 MySQL 的**专用只读账号**，以及一个能启动本地 `stdio` 服务的 MCP 客户端。以下步骤以直连 MySQL 为例。

### 1. 获取 DB Lens

从 [GitHub Releases](https://github.com/guosgbin/dblens-mcp/releases) 下载适合系统和架构的压缩包，解压得到 `dblens-mcp`（Windows 为 `dblens-mcp.exe`）。使用预编译版本不需要安装 Go。

本文描述当前源码。使用发行版时，请对照同一版本的 README 和示例配置；旧版遇到不认识的配置项会拒绝启动。

<details>
<summary>从源码构建（Go 1.27.3 或更高版本）</summary>

```bash
git clone https://github.com/guosgbin/dblens-mcp.git
cd dblens-mcp
go build -o dblens-mcp .
```

Windows 上将输出文件名改为 `dblens-mcp.exe`。

</details>

### 2. 配置 MySQL

新建 `config.toml`，将下面的地址、端口、数据库和用户名换成自己的连接信息。保留 `${DB_PASSWORD}`，由 DB Lens 在启动时读取环境变量。

```toml
[source]
host = "127.0.0.1"
port = 3306
database = "appdb"
user = "app_ro"
password = "${DB_PASSWORD}"
```

需要使用 DSN 或 SSH 跳板机？参见[完整配置示例](config.example.toml)。修改配置后需重启 DB Lens。

> [!WARNING]
> 审计日志默认保存在 `~/.dblens-mcp/audit`。如需修改 `audit.dir`，请选用独立目录。服务启动时会递归删除该目录及子目录中超过 30 天未修改的**所有文件**，包括 HTML 报告。可用 `retention_days` 调整保留天数，设为 `0` 只关闭清理，不关闭日志。

### 3. 接入 MCP 客户端

在客户端中添加本地 `stdio` 服务。对于使用 `mcpServers` 的客户端，可参考以下配置。请将程序和配置文件的路径都替换为**绝对路径**。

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

通过客户端的密钥或环境变量设置，将 `DB_PASSWORD` 传给它启动的 DB Lens 进程。变量缺失或为空时，服务不会启动。仅在另一个终端中执行 `export` 不会改变已运行客户端的环境。

保存配置并重新连接。**由客户端启动 DB Lens**，不需要另开终端常驻运行。

### 4. 验证第一次调用

向 AI 助手发送：

> 请调用 `list_tables`，列出当前数据库中可见的表及其注释。只查看结构，不查询表里的数据。

在客户端中确认 `list_tables` 调用成功。返回结果包含表名、类型和注释；没有可见表时，列表可以为空。

- **找不到工具**：检查两个绝对路径、进程是否获得 `DB_PASSWORD`，以及客户端记录的标准错误输出。
- **能看到工具，但调用失败**：检查 MySQL 地址、账号权限和网络连通性。客户端发现工具并不代表已经连通数据库。

## 使用示例

假设你要查最近的订单，但不清楚表名。可以分几步让助手先了解结构，再按需读取数据：

| 目的 | 可以这样问 |
| --- | --- |
| 找表 | 搜索名称或注释包含「订单」的表和字段，列出可能的订单主表和明细表。 |
| 核对关联 | 查看这两张表的字段、索引和外键。哪些关联有外键约束，哪些只是根据字段名推测的？ |
| 取少量数据 | 从刚才确认的订单主表中，按创建时间倒序取最近 10 条，只返回订单编号、状态和创建时间。 |
| 检查执行计划 | 对刚才的查询使用普通 `EXPLAIN`，说明预估扫描行数和使用的索引。不要执行 `EXPLAIN ANALYZE`。 |

## MCP 工具

默认注册以下 5 个工具：

| 工具 | 用途 |
| --- | --- |
| `list_tables` | 分页列出表、类型和注释 |
| `describe_table` | 查看字段、索引、外键和表注释，可选返回建表语句 |
| `search_schema` | 按关键词搜索表名、字段名及注释 |
| `get_schema_context` | 一次获取最多 8 张表的结构 |
| `query` | 执行只读查询，或用普通 `EXPLAIN` 查看预估计划 |

另有 2 个工具仅在[显式授权](#安全与权限)后注册：

| 工具 | 用途 | 所需开关 |
| --- | --- | --- |
| `execute` | 执行写入；高风险语句需要额外授权 | `write`；高风险另需 `dangerous_write` |
| `explain` | 运行 `EXPLAIN ANALYZE`，**会实际执行查询** | `explain_analyze` |

<details>
<summary>查询结果不完整？查看默认限制和续取方式</summary>

`query` 默认超时 10 秒，最多返回 1,000 行，每个文本单元格最多 1,000 个 Unicode 码点，结果 JSON 最多 256 KiB。单次调用可用 `max_rows` 和 `timeout_secs` 降低行数与超时上限。`max_rows` 不会为 SQL 添加 `LIMIT`，也不保证减少数据库扫描量。

`row_count` 是实际返回的行数。若 `truncated` 为 `true`，请检查 `truncation_reasons` 中的**所有原因**：

| 原因 | 如何继续 |
| --- | --- |
| `rows` | 按主键等稳定且唯一的排序键，从上一批最后一条记录之后继续取数。 |
| `cell_chars` | 文本只返回了前缀，可用 `SUBSTRING` 分段读取。不要把截断的 JSON 当作完整文档解析。 |
| `result_bytes` | 减少列或行数。若第一行就超过上限，返回 0 行也不代表查询没有匹配结果。 |

</details>

## 安全与权限

DB Lens 默认不开放写入。即使客户端请求调用未启用的工具，也不会进入工具处理器。请同时限制 MySQL 账号的权限，不要用管理员账号代替授权配置。

| `[capabilities]` 开关 | 默认值 | 开启后允许的操作 |
| --- | --- | --- |
| `write` | `false` | 普通写入，例如单条 `INSERT ... VALUES` |
| `dangerous_write` | `false` | 配合 `write` 允许表结构变更、无有效条件的更新或删除等高风险操作；单独开启无效 |
| `explain_analyze` | `false` | 通过 `explain` 获取实际执行计划；`query` 仍拒绝 `EXPLAIN ANALYZE` |
| `cross_database` | `false` | 访问配置库之外的数据库；`information_schema` 默认即可访问 |

> [!CAUTION]
> 写入请求取消或超时，**不代表数据库已经回滚**。请先核对实际结果，不要自动重试写入。

## 审计查看器

完成第一次工具调用后，在可执行文件所在目录运行：

```bash
./dblens-mcp audit-viewer
```

命令会读取默认目录的本地 JSONL 日志，输出 HTML 文件路径并尝试在浏览器中打开。生成报告不需要 `--config`，也不需要连接 MySQL。仅连接客户端或列出可用工具不会创建日志。

生成报告无需联网。打开报告时，浏览器会从 CDN 加载 Tailwind CSS，从 Google Fonts 加载字体和图标。断网时，部分样式和图标可能无法显示。

想找出耗时较长的工具？在 **Statistics** 中按工具对比调用次数、成功率和 P95 耗时。响应大小和截断率只统计成功的 `query` 调用。

![审计查看器的统计页：调用趋势、耗时分布、成功率和查询响应大小](docs/images/audit-viewer-statistics.png)

> [!WARNING]
> 默认不记录 SQL 原文。开启 `[audit]` 下的 `record_sql = true` 后，本地日志可能包含敏感数据或凭据，包括被拒绝的 SQL。分享日志或 HTML 报告前请检查内容。调用记录不能证明数据库事务已提交。

<details>
<summary>指定日志目录、保存报告或在无浏览器的环境中运行</summary>

若自定义了 `audit.dir`，请用 `-dir` 指向该目录。需长期保存的报告应放在审计目录之外。指定 `-output` 会覆盖同名文件。

```bash
./dblens-mcp audit-viewer -dir /path/to/audit -output ./report.html -open=false
```

</details>

### 日志版本与报告范围

当前源码的查看器只读取 v3 日志，混合目录中的其他版本会被跳过。查看 v1 日志请使用 v0.2.0 查看器，查看 v2 日志请使用 v0.4.0 查看器。

报告默认从最新事件开始嵌入明细，最多 50,000 条或 32 MiB，以先达到的上限为准。未筛选时，统计覆盖全部有效事件；筛选后的统计只覆盖已嵌入的事件。相对时间以浏览器当前时间为准，查看旧报告时可选择 **All time**。

## 参考文档

- [配置示例](config.example.toml) — 数据库连接、SSH 跳板机、查询限制、权限与审计保留策略。
- [更新日志](CHANGELOG.md) — 各版本的功能变化与修复记录。
- [发行版本](https://github.com/guosgbin/dblens-mcp/releases) — 下载对应平台的程序或查找旧版查看器。

## 本地开发

在仓库根目录构建并运行测试：

```bash
go build ./...
go test ./... -timeout 180s
```
