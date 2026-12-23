# 更新日志

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 格式。每次功能、修复或行为变更合入 `master` 时请在此记录。

## [Unreleased]

## [0.4.0] - 2026-12-23

### 安全
- `events.log` 脱敏 `app_secret`、`api_key`、`token`、`authorization`/`Bearer`，并支持冒号后带空格的写法；结构化事件中的 map/切片字段递归脱敏。
- `/status` 的 `last_error` 写入前脱敏。

### 测试
- 新增 `internal/monitor/backend_suite_test.go`：SQLite 重启后动态与待发队列恢复的集成测试，以及事件日志密钥泄露安全测试。

### 工程化与文档
- 新增 `CHANGELOG.md`、`.github/pull_request_template.md`（要求更新文档）。
- 新增 `.githooks/pre-commit` 与 `.githooks/pre-push`（串接本机全局 hook，执行 gofmt、go vet、密钥泄露检查和测试）。
- `Makefile` 新增 `install-hooks`、`fmt`、`lint`、`test-all`。
- CI 增加 gofmt、go vet、race 测试和 PR 文档更新检查。
- 补齐 10 个文件缺失的结尾换行（`gofmt`）。

## [0.3.0] - 2026-12-23

### 新增
- 向转写服务提交新视频时透传 `trace_id` / `traceparent`，便于串联 `dynamic-monitor → transcript` 链路。

## [0.2.0] - 2026-12

### 修复
- macOS `service install` 在重新加载 LaunchAgent 前先 `enable`，修复 `service stop` 之后再 `install` 可能失败的问题。

### 新增
- 可选：发现新投稿视频时通过 tRPC 提交到独立转写服务（`transcript.enabled`，默认关闭）。
