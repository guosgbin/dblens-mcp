# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.2.0] - 2026-12-21

### Added
- Add audit-viewer subcommand
- Generate interactive HTML audit reports
- Add JSONL audit log reader

### Fixed
- Defer log file creation until the first valid event

## [0.1.0] - 2026-12-20

### Added
- Wire dblens-mcp command lifecycle
- Register MCP tools and stdio server
- Add bounded JSONL audit recorder
- Add MySQL store and SSH tunnel
- Add strict config loading and SQL guardrails
