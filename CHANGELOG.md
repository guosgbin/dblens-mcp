# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.0] - 2026-12-23

### Added
- Report response size and truncation stats
- Write v2 events with query result metrics
- Add MCP annotations and split tool constructors
- Add bounded, explainable result control
- Add query result limits

### Changed
- Move entry point to root main
- Stream rows with confirmed extra detection

### Fixed
- Standardize cancellation and timeout codes

## [0.2.0] - 2026-12-21

### Added
- Add audit-viewer subcommand by @guosgbin
- Generate interactive HTML audit reports by @guosgbin
- Add JSONL audit log reader by @guosgbin

### Fixed
- Defer log file creation until the first valid event by @guosgbin

## [0.1.0] - 2026-12-20

### Added
- Wire dblens-mcp command lifecycle by @guosgbin
- Register MCP tools and stdio server by @guosgbin
- Add bounded JSONL audit recorder by @guosgbin
- Add MySQL store and SSH tunnel by @guosgbin
- Add strict config loading and SQL guardrails by @guosgbin

### New Contributors
* @guosgbin made their first contribution

[0.3.0]: https://github.com/guosgbin/dblens-mcp/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/guosgbin/dblens-mcp/compare/v0.1.0...v0.2.0

