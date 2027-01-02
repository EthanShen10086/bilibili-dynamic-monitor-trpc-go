## 2027-01-02（Staging 验收闭环与生产发布硬门禁）

- `scripts/verify-staging.sh` 改用系统 `curl` 发起飞书 HTTPS POST（`python3` 仅负责 HMAC-SHA256 签名与响应 JSON 校验），兼容 macOS Python 3.15 / OpenSSL 严格证书校验。
- 新增 `scripts/verify-staging.sh`：加载本地 `0600` 权限 `.env.staging`，在隔离临时目录校验 `APP_ENV=staging` 编译与 `check-config`（不触碰生产 `:4222` 与生产库），向测试群发送 HMAC-SHA256 签名验收卡片并写入 `var/.staging-verified-sha`。
- `scripts/deploy-local.sh` 增加硬门禁：上线前强制校验 `var/.staging-verified-sha` 与 `git rev-parse HEAD` 一致，支持紧急参数 `--emergency-skip-staging`；同步完善 `.gitignore`（`.env.*`）与 `README.md`。

## 2027-01-02（缩短默认夜间静默时段）

- 默认 `quiet_hours` 结束时间由 `07:00` 提前到 `05:00`，默认静默时段为 `Asia/Shanghai` **01:30–05:00**，05:00 起恢复正常轮询间隔；同步更新 `config.example.yaml`、`README.md` 与 `TestQuietHours_*`。

## 2027-01-02 (-352 SESSDATA 兜底、盲区退避上限、自愈 -352 指标拆分、夜间静默时段与 AIMD 风控调节)

- **匿名硬风控立即走 SESSDATA 兜底（`internal/monitor/service.go`、`internal/monitor/auth_fallback.go`）**：
  - 修复 2027-01-02 03:42:20（UTC+8）匿名 `feed_space` 刷新会话后仍 `-352` 时直接进入约 4 分 46 秒指数退避、未调用健康 SESSDATA 兜底，导致盲区 9 分 05 秒并触发 `Blind Spot > 5m` 与「动态监控同步中断」的问题。
  - 匿名列表返回 `-352`/`412` 等硬风控且 SESSDATA 已配置、健康、未熔断时，立即尝试一次 `auth_fallback`（仍受 180 秒冷却、每小时 12 次预算约束）；成功时记录 `list_ok`（`source: auth_fallback`，`reason: risk_control`）并复位退避。
- **失败后退避睡眠的盲区上限（`internal/monitor/backoff.go`、`internal/monitor/service.go`）**：
  - 硬风控退避在健康 SESSDATA 可用时被截断；并且任何失败轮询（含 `empty_feed`）之后的睡眠都会被限制在 `lastListOK + 270s` 之前发起下一次轮询（最少保留 30 秒礼貌间隔），避免夜间 195–210 秒间隔叠加一次失败把盲区推过 300 秒。
- **自愈 `-352` 与未恢复硬风控拆分（`internal/monitor/bilibili.go`）**：
  - 匿名签名请求的 `-352` 延迟到会话刷新重试之后再计数：重试成功记为 `dynamic_monitor_bili_risk_events_total{code="-352_recovered"}`，只有重试后仍失败才计入 `code="-352"`，因此 Grafana Hard Risk 告警只对真实未恢复的 `-352` 触发。`NoRiskRetry` 的登录态客户端仍即时计数。
- **Asia/Shanghai 夜间静默时段自适应轮询（`internal/monitor/quiet_hours.go`、`internal/monitor/config.go`）**：
  - 新增可选 `quiet_hours` 配置（`enabled` 默认 `true`、`timezone` 默认 `Asia/Shanghai`、`start` 默认 `01:30`、`end` 默认 `07:00`、`interval_seconds` 默认 `195`，允许 60–210），静默时段内匿名轮询间隔放缓到约 3–3.5 分钟，抖动后上限 210 秒。
- **滑动窗口 AIMD 风控调节器（`internal/monitor/risk_governor.go`）**：
  - 统计最近 10 次匿名列表结果中 `empty_feed`/硬风控比例；样本 ≥ 6 且比例 ≥ 35% 时把间隔提升到 180 秒（≥ 60% 时 210 秒），并在遵守会话刷新冷却的前提下主动刷新匿名 `buvid3`/`buvid4`/`bili_ticket`（至少间隔 10 分钟）；连续 3 次干净 `list_ok` 逐级回落。
- **SESSDATA 账号安全护栏（`internal/monitor/auth_fallback.go`）**：
  - 在既有 180 秒冷却、每小时 12 次预算、风控熔断 1 小时、登录失效熔断 6 小时之外，新增滚动 24 小时最多 48 次的日预算（`daily_budget_skipped`）。
- **回归测试**：`TestRisk352_*`、`TestQuietHours_*`、`TestRiskGovernor_*`、`TestAuthFallback_DailyBudgetGuard` 与 `TestChaos_OvernightRiskStormSelfHealing`（模拟 03:00–05:00 约 50% `empty_feed` 与间歇 `-352`，断言最大盲区 < 5 分钟、SESSDATA 调用在预算内、风暴中发布的真实动态正常送达）。

## 2027-01-02 (common-go 接入、APP_ENV 环境硬隔离与本地蓝绿回滚发布)

- **接入公共库 `github.com/EthanShen10086/bilibili-common-go@v0.1.0`**：
  - `internal/monitor/redact.go` 委托至 `bilibili-common-go/redact`（`RedactText`、`RedactURL`、`RedactError`、`SanitizeDetails`），保留原有包内封装签名以保持 100% 兼容。
  - `internal/monitor/mq_nats.go` 委托至 `bilibili-common-go/natsutil`（`IsDefaultLiveNATSURL`、`CheckTestLiveNATSGuard`、`SafeClose`、`DialOptions`）。
  - `internal/observability/rss.go` 委托至 `bilibili-common-go/procutil`（`ProcessRSSBytes`），移除重复的 OS 平台 RSS 实现文件。
  - `internal/monitor/metrics.go` 委托 B 站风控码分类至 `bilibili-common-go/biliutil`（`IsRiskControl`）。
- **`APP_ENV`（`dev|staging|prod`）环境硬隔离（`internal/monitor/env_isolation.go`、`internal/monitor/config.go`、`config.staging.example.yaml`）**：
  - 新增 `APP_ENV` 环境变量支持（默认 `prod`，现有 LaunchAgent 零改动兼容）与 `CONFIG_FILE` 配置文件覆盖。
  - 新增 `ValidateEnvIsolation(env, natsURL, feishuWebhook)` 硬门禁：非 `prod` 环境下硬拒绝连接默认生产 NATS `:4222`，硬拒绝生产 `FEISHU_WEBHOOK` 或未显式通过 `STAGING_FEISHU_WEBHOOK` 声明的飞书 Webhook，并自动将测试环境流名隔离至 `BILI_STAGING_DYNAMIC`（支持 `MQ_STREAM_PREFIX` / `NATS_STREAM` 覆盖）。
  - 新增 `config.staging.example.yaml`（专用测试群 Webhook、独立测试 NATS 端口/流与独立 `var/staging-state.db`）及完整单元测试覆盖。
- **本地蓝绿发布与 `.prev` 自动回滚（`scripts/deploy-local.sh`）**：
  - 新增 `scripts/deploy-local.sh`：以 `CGO_ENABLED=0` 构建 `dist/monitor.new` → 无发送执行 `check-config` → 备份当前 `dist/monitor` 至 `dist/monitor.prev` → 原子替换 → 重启 `com.ethanshen.bilibili-dynamic-monitor` → 重试探测 `http://127.0.0.1:19039/healthz`；若探活失败自动回滚 `.prev` 并重启服务后以非零状态退出。

## [Unreleased] - 2027-01-01 (Business Coverage >= 88% & 88% CI Floor)
- Raised business-package test coverage (`internal/monitor`, `internal/observability`, `internal/trpchost`) from 82.3% to >= 88.8% with real behavioural tests: tRPC host `Run` lifecycle start/graceful shutdown and instance-lock rejection, admin DLQ store-failure 500s, client-disconnect writes, nil/negative-value telemetry guards, Bilibili pinned-comment and cookie-info client branches, outbox error paths on a closed store, Feishu delivery/image failure branches, cookie-refresh atomic `.env` writes, backfill of missing list metadata, forward-origin labels/links, log rotation defaults, and `Loop` with an embedded in-process JetStream server stopping on cancel.
- All new tests use `t.TempDir()`, mock HTTP servers, a dead local proxy and embedded `nats-server` (`Port: -1`); none touch live Bilibili, Feishu, NATS, `.env` or the local `config.yaml`.
- Raised the CI business-package coverage floor in `scripts/quality.py` from `82.0%` to `88.0%`.

## [Unreleased] - 2027-01-01 (Commercial DLQ, NATS Auth/TLS & Coverage Floor)
- Added `config.example.yaml` and verified test isolation from local uncommitted `config.yaml`.
- Added Dead-Letter Queue (DLQ) self-service operations: CLI `dlq list [--limit N]` / `dlq replay [--key <event_key> | --all]` and Bearer-protected local HTTP endpoints `GET /admin/dlq` & `POST /admin/dlq/replay`.
- Extended `MQConfig` and NATS JetStream client with optional `token` (`NATS_AUTH_TOKEN`) and `tls_ca_file` (`NATS_TLS_CA_FILE`) for cloud/multi-node TLS deployments.
- Extracted feed DTO structs from `internal/monitor/bilibili_parse.go` into `internal/monitor/bilibili_types.go` and added CI business-package coverage floor (`>= 82.0%`) in `scripts/quality.py` and `Makefile`.

## [Unreleased]

### 修复（NATS JetStream 持久化消费者防重放、数据库幂等兜底与测试隔离护栏）
- **保留 JetStream 持久化消费位点（`internal/monitor/mq_nats.go`）**：
  - 移除 `Close()` 与 `resetSub()` 中的 `sub.Unsubscribe()`，避免 `nats.go` 在重启或重连时删除服务端持久化消费者 `dynamic-feishu-deliverer` 及其 `ack_floor` 导致历史消息重放。
  - 关闭连接前通过 `nc.FlushTimeout(2 * time.Second)` 刷出待确认 ACK，再关闭连接。
- **SQLite Outbox 消费幂等兜底（`internal/monitor/outbox.go`、`internal/monitor/mq_nats.go`）**：
  - 新增 `store.IsOutboxDelivered(eventKey)`，`handleMessage` 在投递飞书前先查库；已 `delivered` 的 `event_key` 直接 ACK 跳过（记录 `mq_duplicate_skipped` 与 `consume:dedup` 指标），真实新动态/编辑/置顶拥有唯一 `event_key`，100% 正常推送。
- **测试隔离护栏与双侧回归测试（`internal/monitor/mq_nats.go`、`internal/monitor/mq_nats_test.go`）**：
  - 新增 `checkTestLiveNATSGuard`，在 `go test` 环境下硬拒绝连接本机默认 `127.0.0.1/localhost:4222`。
  - 新增 `TestSmoke_RestartDoesNotReplayDeliveredJetStreamEvents`、`TestSmoke_NewDynamicStillDeliversAfterRestart` 与 `TestGuard_RefusesDefaultLiveNATSInTests`。

### 新增与优化
- **Outbox 端到端投递耗时直方图（`dynamic_monitor_outbox_delivery_duration_seconds`）**：
  - 新增 Prometheus Histogram `dynamic_monitor_outbox_delivery_duration_seconds{kind}`（桶位 `0.05..300s`），统计从 Outbox 事件创建（`created_at`）到最终飞书送达确认（`delivered` ACK）的端到端延迟，同时覆盖直连 SQLite Outbox Worker 与 NATS JetStream 持久化消费者链路（通过 `mqOutboxEnvelope.created_at` 透传）。
  - 补充单元、NATS 冒烟与 HTTP `/metrics` 契约测试断言。
- **NATS JetStream 轻量 MQ 接入（`SQLite Outbox → NATS JetStream → Durable Consumer / DLQ`）**：
  - 新增可选 `mq:` 配置段（`internal/monitor/config.go`、`config.yaml`），默认关闭向后兼容；开启后由 SQLite WAL Outbox 原子落盘并携带 `Nats-Msg-Id` 幂等去重键发布至 JetStream `BILI_DYNAMIC` Stream（`bili.dynamic.events`），由持久化消费者（`dynamic-feishu-deliverer`）按指数退避重试投递飞书，超限自动转入死信主题 `bili.dlq.dynamic` 并同步标记 SQLite `dead_letter`。
  - NATS 临时不可用或重启时，事件安全滞留本地 SQLite Outbox（零丢数、不误入死信），重连后自动续传。
  - 新增 Prometheus 指标 `dynamic_monitor_mq_connected` 与 `dynamic_monitor_mq_messages_total{direction,status}`，并在 `/status` 暴露 `mq_enabled`、`mq_connected`、`mq_stream`。
  - 新增基于进程内嵌入式 `nats-server` 的 `TestSmoke_NATSJetStreamOutboxDeliveryAndDLQ` 与 `TestEdge_NATSOutageFallbackAndRecovery` 端到端测试（零外部 CI 依赖）。
- **SQLite WAL 事务性 Outbox + 异步投递 Worker + 死信队列（DLQ）与非阻塞降级（`internal/monitor/outbox.go`、`internal/monitor/store.go`、`internal/monitor/service.go`）**：
  - 新增持久化 `outbox_events` 表（幂等 `event_key`、`pending/delivering/delivered/dead_letter` 状态机、指数退避重试与死信隔离），启动自动迁移旧 `outbox` 表并将崩溃遗留的 `delivering` 行恢复为 `pending`，零丢数且不重复推送。
  - 采集循环与飞书投递彻底解耦：后台异步 worker 并发消费 `outbox_events`，飞书 429/5xx/超时永不阻塞 B 站空间动态轮询；置顶评论补全增加紧界超时与优雅降级，避免拖慢或丢弃主动态。
- **数据完整性 SLI Prometheus 埋点与 `/status` 汇总（`internal/observability/telemetry.go`、`internal/monitor/metrics.go`）**：
  - 新增 `dynamic_monitor_delivery_total{kind,status}`、`dynamic_monitor_outbox_depth{state}`、`dynamic_monitor_blind_spot_seconds`、`dynamic_monitor_poll_total{source,outcome}` 指标，并在 `/status` 暴露 `dead_letter` 与 `blind_spot_seconds`。
- **完整后端测试金字塔（契约 / 边界与故障注入 / 性能基准 / 安全脱敏）**：
  - 新增 `outbox_test.go`、`contract_test.go`、`internal/trpchost/contract_test.go`、`edge_cases_test.go`、`bench_test.go`、`security_test.go` 及 `TestSmoke_OutboxAsyncDeliveryAndSLI`。

### 历史变更
- **置顶评论卡片结构化引用升级（`internal/monitor/card.go`）**：
  - 置顶评论正文独立突出展示，评论者与互动统计精简为单行 `👤 <作者> · 👍 N · 💬 M`，自动省略 `0` 计数（不再出现 `💬 0` 噪音）。
  - 复用与转发卡片一致的 `<hr>` + 结构化 `**所属动态：**` 引用块（包含原动态标题/类型徽章、最多 140 字正文摘要与原动态发布时间），无需向上翻屏即可快速定位评论上下文。
- **转发动态删除原帖容错（`internal/monitor/bilibili_parse.go`、`internal/monitor/forward.go`）**：
  - 补充解析 `MAJOR_TYPE_NONE.none.tips`（如「源动态已被作者删除」），避免转发已删原动态时引用块为空。
- **主干核心 Feature 端到端冒烟测试与提交/推送/CI 强门禁（`internal/monitor/smoke_test.go`、`Makefile`、`scripts/quality.py`、`.githooks/*`、`.github/workflows/ci.yml`）**：
  - 新增 7 组 `TestSmoke_*` 全链路冒烟测试（真实 SQLite + Mock B 站/飞书 HTTP 服务），覆盖普通动态/短标题加粗/配图、转发动态新建与编辑/删原帖、视频动态与 tRPC 转写触发、动态编辑 Diff 高亮、置顶评论新建与更新卡片、匿名优先 + `SESSDATA` 兜底与熔断、Cookie 自动续期与 `.env` 原子同步。
  - 新增 `make smoke` 并接入 `make verify`、`.githooks/pre-commit`、`.githooks/pre-push`（含 `darwin/arm64` 构建检查）与 GitHub CI 必跑步骤。

### 新增与优化
- **B 站 Cookie 全自动续期与内存热重载引擎**：
  - 纯 Go 标准库（零外部依赖）实现 B 站官方 4 步 Web Cookie 续期流程：RSA-OAEP SHA-256 `CorrespondPath` → `correspond/1/<path>` 提取 `refresh_csrf` → `cookie/refresh` 轮换 `SESSDATA`/`bili_jct`/`refresh_token` → `confirm/refresh` 注销旧令牌。
  - 仅在每 12 小时只读 `cookie/info` 返回 `refresh: true` 时按需触发，内置 ≥12 小时冷却与失败熔断；仅配置 `BILIBILI_SESSDATA` 时自动优雅降级为只读健康探测并记录 `dynamic_monitor_sessdata_refresh_total{result="skipped_missing_creds"}`。
  - 续期成功后通过同目录 `0600` 临时文件 + `os.Rename` 原子回写 `.env`（完整保留注释与其他配置项），支持可选 `BILIBILI_SYNC_ENV_PATH` 同步写入 `BILIBILI_SESSDATA`，并线程安全热重载隔离登录态 `CookieJar`（无需重启服务）。
  - 新增 Prometheus 指标 `dynamic_monitor_sessdata_refresh_total{result="ok|skipped_missing_creds|failed|circuit_open"}` 与敏感字段脱敏覆盖（`refresh_csrf`/`ac_time_value`）。

# 更新日志

本文件遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 格式。每次功能、修复或行为变更合入 `master` 时请在此记录。

## [Unreleased]

### 新增（匿名优先 + 按需限频 `SESSDATA` 兜底与账号安全护栏）
- **严格隔离的匿名优先 + 按需兜底（`internal/monitor/auth_fallback.go`、`internal/monitor/service.go`）**：
  - 主轮询、详情（`Detail`）和置顶（`Pin`）固定使用纯匿名 HTTP 客户端与独立 CookieJar，不携带 `SESSDATA`。
  - 配置 `BILIBILI_SESSDATA` 后，仅当匿名连续 `empty_feed`（`>= 2` 次）或距上次 `list_ok` `>= 150s` 时，才由完全隔离的登录态客户端触发**单次**按需兜底。
  - 账号安全护栏：最小冷却 `>= 180s`、滚动 60 分钟硬上限 `<= 12` 次；登录态请求禁发 `-352` 重试（`NoRiskRetry=true`），一旦遇到 `-101`（熔断 6h）或 `-352`/`-412`/`412`/`403`/`429`（熔断 1h）立即熔断切回匿名。
- **登录态健康与续期探测（`internal/monitor/bilibili.go`、`internal/monitor/bili_session.go`、`internal/observability/telemetry.go`）**：
  - 启动时及每 12 小时低频只读探测 `passport.bilibili.com/x/passport-login/web/cookie/info`，新增指标 `dynamic_monitor_auth_fallback_total` 与 `dynamic_monitor_sessdata_status`。

### 修复与优化（停止指纹高频轮换 + Chrome uTLS 指纹模拟）
- **停止 `empty_feed` 触发的 5 分钟高频指纹轮换（`internal/monitor/bilibili.go`、`internal/monitor/bili_session.go`）**：
  - `empty_feed` 软风控不再调用 `onRiskEvent`，避免反复请求 `/x/frontend/finger/spi`、`GenWebTicket` 与 `/x/web-interface/nav`（贴近真实浏览器长期稳定设备指纹的行为）。
  - 会话指纹仅在真实 TTL 过期（SPI 24h / `bili_ticket` 约 2.5 天）或硬风控（`-352` / `412`）时刷新，并将硬风控刷新冷却从 `5m` 收紧为 `>= 30m`。
  - WBI 签名密钥缓存 TTL 提升至 `12h` 且与会话刷新解耦，仅在 `-352`/WBI 签名失效时独立刷新。
- **接入 Chrome TLS 指纹模拟（`internal/monitor/bili_tls.go`）**：默认 `biliClient` 传输层基于 `github.com/refraction-networking/utls`（`HelloChrome_Auto`，ALPN 协商 `http/1.1`），消除 Go 标准库默认 TLS 指纹特征。

### 优化（3 分钟及时性上限、自适应轮询调速与健康状态去抖）
- **空列表软风控退避硬上限 180s（`internal/monitor/backoff.go`）**：`empty_feed` 退避收紧为 `75s → 110s → 150s → 上限 180s`（±10% 抖动并硬钳位 `<= 180s`），严格守住 3 分钟及时性红线。
- **滑动窗口自适应轮询调速与策略建议指标（`internal/monitor/adaptive_policy.go`）**：
  - 维护近 20 次 `feed_space` 结果滑动窗口；当 `empty_feed` 比例 > 40%（>= 5 样本）时，基础轮询间隔在 `60s → 75s → 90s → 上限 110s` 间平滑调慢减压，低于 15% 时自动回落至 `60s`，每次调速记录结构化 `policy_adjusted` 事件。
  - 新增 Prometheus 指标 `dynamic_monitor_adaptive_interval_seconds` 与 `dynamic_monitor_policy_advisory{reason="need_sessdata"}`（匿名模式下持续 >=10 次轮询且 `empty_feed >= 50%` 时置 1，明确提示匿名风控已触及 B 站服务端上限、建议本机配置只读小号 `BILIBILI_SESSDATA`）。
- **修复 `Status.Health()` 瞬时 `empty_feed` 误报 UNHEALTHY（`internal/monitor/service.go`）**：仅当最近一次成功拉取列表 `LastListOK` 在 4 分钟内且错误仅为瞬时 `empty_feed` 时保持 `business` 健康；任意硬错误（`412`/`-352`/飞书/DB）或连续 `empty_feed >= 4 分钟` 立即转 `UNHEALTHY`。

### 新增与优化（B 站防风控策略升级）
- **真实浏览器会话指纹与自动 Ticket 刷新（`internal/monitor/bili_session.go`）**：
  - `biliClient` 启用持久化 `net/http/cookiejar`，完整保留 B 站响应的 `Set-Cookie`，并固定单会话 `b_nut`（不再每次请求改写当前时间戳）。
  - 自动调用 `/x/frontend/finger/spi` 引导并持久化真实 `buvid3` / `buvid4`（自动升级历史伪造时间戳 `buvid3`），并通过 `POST /bapis/bilibili.api.ticket.v1.Ticket/GenWebTicket`（标准 HMAC-SHA256 `hexsign`）自动签发与缓存 `bili_ticket`（到期前提前刷新，失败优雅降级不阻塞启动）。
  - 支持可选 `BILIBILI_COOKIE` 与既有 `BILIBILI_SESSDATA` 合并，永不覆盖用户自配认证 Cookie；触发 `empty_feed` / `412` / `-352` 时失效 WBI 并按 5 分钟冷却上限安全刷新会话，避免高频刷 `spi`/`GenWebTicket`。
  - 统一补齐 Chrome-on-macOS 一致请求头（`Sec-Ch-Ua*`、`Sec-Fetch-*`、`Origin`、`Accept-Language`），并在日志脱敏中补充屏蔽 `buvid4` 与 `bili_ticket`。
- **自然轮询抖动、空列表平滑退避与请求间隔节奏控制**：
  - 轮询间隔加入 ±12% 自然抖动（60s 周期落在约 53s–67s），消除机械整点抓取特征；单轮询内 B 站 API 请求间隔调整为 300ms–600ms 抖动节奏。
  - `empty_feed` 软风控升级为平滑自适应退避（90s → 150s → 250s → 上限 300s，配合抖动），一旦轮询恢复正常立即回到 ~60s 周期，兼顾监控及时性与低风控率。

### 新增（可观测性、风控/OOM 监控、日志轮转与硬性质量门禁）
- **业务黄金指标、B 站风控与 OOM/性能观测（`:19039/metrics`）**：
  - 新增 Prometheus 指标：`dynamic_monitor_publish_to_push_seconds`（端到端发布到推送延迟直方图，自动钳位负值）、`dynamic_monitor_poll_duration_seconds`（轮询耗时）、`dynamic_monitor_bili_api_requests_total` / `dynamic_monitor_bili_api_duration_seconds`、`dynamic_monitor_bili_risk_events_total`（显式追踪 HTTP `412`/`403`/`429`、B 站风控码 `-352`/`-401`/`-412`/`-509`/`-799` 及软风控 `empty_feed`）、`dynamic_monitor_bili_risk_backoff_seconds`（当前风控退避冷却时长）、`dynamic_monitor_feishu_requests_total` / `dynamic_monitor_feishu_duration_seconds`、`dynamic_monitor_image_cache_total`（`mem_hit`/`db_hit`/`miss`）、`dynamic_monitor_process_rss_bytes` 与 `dynamic_monitor_process_start_time_seconds`（跨平台支持 macOS RSS 与重启/疑 OOM 检测）。
  - 启动时若未设置 `GOMEMLIMIT`，默认启用 `512 MiB` Go 软内存上限（`debug.SetMemoryLimit`），主动防止本机 OOM。
- **自动日志轮转（`internal/monitor/logrotate.go`）**：
  - 实现纯 Go 线程安全的 `RotatingWriter`，统一治理 `var/events.log`、`var/monitor.log` 与 `var/monitor.err.log`：单文件超过 10 MB 自动 copy-truncate 轮转、最多保留 5 份备份、自动清理超过 14 天的历史备份，并补齐并发与过期清理单测。
- **故障注入与长稳回归测试（`internal/monitor/fault_injection_test.go`）**：
  - 覆盖 B 站 `empty_feed` / HTTP `412` / `-352` 风控退避与无误报恢复、飞书 Webhook 超时与 HTTP 500 重试零漏推/零重复、以及模拟崩溃重启重开 SQLite 后 outbox 精确排空一次。
- **硬性代码质量门禁（本地 Hooks + CI）**：
  - `.golangci.yml` 启用 `gocyclo`（硬上限 `<= 20`），同步拆分 `summarizeAdditional`、`LoadConfig` 与 `catchup` 满足全包圈复杂度 `<= 20` 零告警。
  - 更新 `.githooks/pre-commit`（新增 `gitleaks` 暂存扫描）与 `.githooks/pre-push`（新增 `golangci-lint run`）；`.github/workflows/ci.yml` 增加 `GOOS=darwin GOARCH=arm64 go vet ./...` 跨平台检查。

### 新增与优化
- **转发动态卡片结构化升级与「查看原动态」双按钮**：
  - 转发动态（`DYNAMIC_TYPE_FORWARD`）拆分为独立的结构化原动态模型（`origPost`，SQLite `dynamics` 表自动迁移 `orig` 列），主正文仅保留转发评语，不再把原动态全文和原配图整段重复塞进转发卡片。
  - 转发卡片下方通过 `<hr>` 分隔展示紧凑的「**转发内容：**」引用区（`👤 <原作者> 的<类型>` + 原动态标题，支持图文/视频/专栏/直播/充电专属动态与充电专属视频），底部操作栏提供「查看动态」与「查看原动态」双按钮直达。
  - 编辑转发动态时标题明确显示为「`✏️ <昵称> 编辑了转发动态`」，仅对转发评语做高亮 diff，并保留原动态引用区与双按钮。
  - 升级后首次轮询到历史旧格式转发动态时自动静默迁移 `orig`、剥离旧版拼接的「转发自 @...」与原配图并同步内容指纹，确保零误报编辑通知。
- **编辑动态 diff 加粗高亮与智能标题加粗**：
  - `renderDiff` 新增内容改为加粗绿字（`<font color='green'>**...**</font>`）、删除内容改为红色删除线（`<font color='red'>~~...~~</font>`），按行安全包裹防止跨换行泄露原始 Markdown 符号。
  - `splitLead` 新增标题启发式判定（`isLeadTitle`）：仅对短标题（≤45 字且非多句正文）加粗，不再把多句长首段整段误加粗。
- **代码架构与可维护性重构**：
  - 将 1,145 行 `bilibili.go` 按职责拆分为 `bilibili.go`（HTTP/WBI 客户端）、`bilibili_parse.go`（列表与详情解析）与 `forward.go`（转发动态结构化与兼容迁移）。
  - 拆解高圈复杂度函数：`syncOne`（81 → 18）、`parseSpaceFeed`（60 → 4）、`parseDetail`（31 → 4）、`Poll`（30 → 12）、`Send`（28 → 4）、`storePost`（26 → 4）、`buildCard`（25 → 14）、`do`（25 → 8），全包最高圈复杂度从 81 降至 20。
  - `store.go` 抽象共享行扫描函数（`scanRow` / `scanPost`）与 `errors.Is`；`feishu.go` 抽象 `cardAction` 按钮模型与媒体上传编排；修复 macOS `service_darwin.go` / `service_ctl_darwin.go` 的 2 处 `errcheck` 告警，`golangci-lint run` 全量 0 告警通过。

### 新增
- **编辑动态卡片可视化配图对比与 SQLite 持久化图床缓存**：
  - 编辑动态检测到配图变更时，在正文中展示精确摘要（如 `📷 配图变化：0 张 → 2 张（新增 2 张）`、`替换 1 张，保留 1 张未变`、`删除 2 张`、`调整顺序`）；若正文未改动仅改图，额外标注 `（正文未改动，仅配图变更）`。
  - 配图区改为分组可视化展示：绿色 `➕ 新增配图`、红色 `➖ 删除配图`、或 `🔀 调整后配图顺序`，复用三列分栏网格与按宽高比自适应裁剪（点击可看原图），未改动配图不重复刷屏。
  - SQLite 新增自动迁移的 `image_cache` 表持久化已上传的飞书 `image_key` 与图片宽高，即使服务重启或 UP 主删图导致原链 404，编辑卡片仍可从本地缓存渲染被删除的原图；无缓存且原链失效时优雅跳过坏图，不影响编辑卡片正常送达。

### 修复
- 多图动态配图改为三列分栏网格，并按图片宽高选择裁剪方式：此前 2 张或 4 张配图使用 img_combination 的 bisect，两张图会被撑成半张卡片宽的大方块、彼此几乎没有间隔；且所有动态配图都按 1:1 居中裁剪，横向宽图（如 2026-12-31 13:23 动态的 1320×850、1320×996 截图）左右两侧文字会被切掉。现在动态配图 2 张及以上时使用卡片 JSON 1.0 分栏组件 column_set，每行固定 3 列（flex_mode: none + 每列 width: weighted、weight: 1），末行不足 3 张用空列补齐，因此 2 张图也只占 1/3 宽度；列间距 horizontal_spacing: default（8px），相邻白底截图之间有清晰间隔。每格是独立的 img 组件并设置 preview: true，点击可查看原图。上传前已下载的图片字节会顺带读取像素尺寸（JPEG/PNG/GIF 用标准库，WebP 解析文件头，无额外网络请求）：竖图/方图仍用 scale_type: crop_center + size: large 紧凑方图；横向宽图（宽 > 高×1.05）改用 scale_type: fit_horizontal 完整展示，不再裁掉左右边缘。单张横向宽图同样完整展示；单张竖图/方图保持 160×160 方图缩略图。视频/直播封面仍为 mode: fit_horizontal 铺满展示。

### 新增
- 多图动态改为飞书原生多图混排相册：动态配图 2 张及以上时使用卡片 JSON 1.0 的 `img_combination` 组件，2 张或 4 张用 `bisect`（等分双列正方形），3 张或 5~9 张用 `trisect`（等分三列九宫格），圆角 `8px`，不再逐张竖排 160×160 缩略图，多图卡片高度明显缩短。单张动态配图仍为 `scale_type: "crop_center"` + `size: "large"` 的 160×160 方图缩略图；视频/直播封面仍为 `mode: "fit_horizontal"` 铺满展示。
- 补齐并超越旧机器人的 B 站动态类型与飞书卡片适配：
  - **充电专属动态**（`is_only_fans` / `icon_badge: 充电专属` / `MAJOR_TYPE_BLOCKED` / `MODULE_TYPE_BLOCKED`）：橙色卡片头 `⚡ <昵称> 发布了充电专属动态`、正文带 `⚡ 【充电专属】` 标识，并保留详情接口返回的真实标题/正文/配图与铁粉档位解锁提示；充电动态被编辑时显示 `✏️ <昵称> 编辑了充电专属动态`；无标题锁定态不再报错漏推。
  - **充电专属视频**：橙色卡片头 `⚡ <昵称> 发布了充电专属视频`，保留封面铺满展示、时长与「点击观看」主按钮。
  - **转发动态**（`DYNAMIC_TYPE_FORWARD`）：靛蓝卡片头 `🔁 <昵称> 转发了动态`，展示转发评语与原动态作者/正文/配图。
  - **专栏动态**（`DYNAMIC_TYPE_ARTICLE`）：浅蓝卡片头 `📝 <昵称> 发布了新专栏`，按钮为「阅读专栏」。
  - **直播分享动态**（`DYNAMIC_TYPE_LIVE_RCMD` / `DYNAMIC_TYPE_LIVE`）：红色卡片头 `🔴 <昵称> 分享了直播`，按钮为「进入直播间」。
- SQLite `dynamics` 表新增 `charging`、`charging_hint`、`kind` 字段（自动迁移），升级后对历史已发动态静默回填不触发误报编辑卡片。
- 动态附加卡片（`modules.module_dynamic.additional`，详情接口的 `MODULE_TYPE_ADDITIONAL` 与正文段落 `link_card`）：在飞书卡片正文下方追加紧凑子块，支持预约 `📅 预约`、投票 `📊 投票`、互动抽奖 `🎁 互动抽奖`、充电抽奖 `⚡ 充电抽奖`、商品 `🛍️ 相关商品`、关联视频 `🎬 相关视频`、通用卡片 `🔗 相关卡片`、赛事 `🏆 赛事`；附加卡片有独立跳转链接时附「查看」链接。没有附加卡片的动态样式不变。
- SQLite `dynamics` 表新增 `additional` 字段（自动迁移）。附加卡片不参与内容指纹，升级后对历史已发动态（如 `1286457724380381191` 的直播预约）静默回填，预约人数变化也只静默更新，不触发误报「编辑了动态」。

### 修复
- 修复视频/转发/直播等列表直出动态（`Ready: true`）在前 `detail_refresh_count`（默认 3）条期间跳过 `fillPin` 并误刷新 `pin_checked` 导致置顶评论延迟数小时推送的时序 Bug；同时在列表回填中补齐 `comment_type`/`comment_id`，并让 `syncPin` 不再覆盖 `detail_at`。
- 修复 `releaseRecent` 在 `flush` 之前重复入队已入库新动态，导致每条新动态产生两次 `card_queued` 且新视频重复提交转写的问题。
- 修复 `outbox` 出队排序：按数值 `opus_id` 升序及 `new` → `edit` → `pin` 固定顺序发送，避免字符串排序和字母序导致编辑/置顶乱序。
- 置顶评论飞书卡片补充「所属动态」摘要并将底部时间标明为「评论时间」（B 站评论接口返回评论发布时间而非置顶操作时间），避免误以为推送乱序。
- 修复飞书动态卡片竖屏配图未真正裁剪成紧凑方图的问题：改用飞书卡片 JSON 1.0 官方字段 `scale_type: "crop_center"` + `size: "large"`（160×160 居中方图缩略图，不再使用历史字段 `mode: "crop_center"` + `compact_width: true`），点击 `preview: true` 仍可预览完整原图；视频/直播封面继续使用 `mode: "fit_horizontal"` 铺满展示。

### 安全
- Dockerfile 固定 `golang:1.26.12-alpine` 与 `alpine:3.22`，以 UID 10001 非 root 运行。
- Go 升级到 1.26.12，并升级 `golang.org/x/net`、`golang.org/x/text`、`google.golang.org/protobuf` 等依赖，使 `govulncheck ./...` 可通过。
- 状态/管理端口继续只监听回环地址；可选 `MONITOR_STATUS_TOKEN` 用常量时间比较保护 `/status` 与 `/metrics`，留空保持本机默认开放。健康探针不受影响。
- 日志与 `status.json` 脱敏覆盖 Cookie、飞书/Lark Webhook、Bearer/Basic、`token`/`secret`/`password` 键名以及 `ghp_`/`sk-` 令牌形态；启动失败输出结构化 JSON 并先脱敏。

### 可观测性
- 新增 `/metrics`（Prometheus）和 `/readyz`，与现有 `/status`、`/livez`、`/healthz` 一起由 tRPC HTTP 服务提供。
- 新增 tRPC panic recovery 过滤器（返回 `errs.RetServerSystemErr`）和后台协程 panic 恢复。
- `trpc_go.yaml` 启用 `monitor_recovery`，转写客户端使用 `go-net` transport，并继续透传 `trace_id` / `x-trace-id` / `traceparent`。

### 工程化
- 新增 `.golangci.yml`、`.gitleaks.toml`、`.github/dependabot.yml` 与 `scripts/quality.py`。
- CI 以只读权限运行 golangci-lint、`govulncheck ./...`、gitleaks 历史扫描和 `go test -race ./...`。
- 脱敏单测里的假 `api_key` 夹具改为拼接写法，避免 gitleaks 把测试数据当成真实密钥。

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
