# B 站动态提醒

盯住一个 B 站账号的动态。新动态发到飞书群；同一条被编辑时，用红字标删除、绿字标新增，配图变更时同时展示精确摘要与「➕ 新增配图 / ➖ 删除配图 / 🔀 调整顺序」分组缩略图对比（并通过 SQLite `image_cache` 表持久化飞书 `image_key`，即使重启或删图后原链失效仍可展示被删原图），再发一条。进程用 tRPC-Go 拉起，本机回环上提供状态和健康接口。

现在这份配置盯的是 **史诗级韭菜**（mid `322005137`）。2026-12-10 那条「现在市场对物业股的态度」就是这个账号，接口写着「编辑于 2026年12月10日 12:22」。卡片标题沿用原来群里的「呆咪」，要改只动 `config.yaml` 的 `display_name`。

和开播提醒是两套服务、两个群。不要把开播提醒的 Webhook 填到这里。

日常命令统一走仓库根的 **`./bin/monitor`**（内部执行 `dist/monitor`）。改代码后先 `make build`。

## 本机

需要 Go 1.26.12 或兼容的更高版本。launchd 跑的是 `dist/monitor`。

```sh
make build
cp .env.example .env

> B 站请求默认使用 **纯匿名优先** 的 Chrome `uTLS` TLS 指纹模拟（HTTP/1.1 ALPN）与长期稳定设备指纹（`buvid3`/`buvid4`/`bili_ticket` 仅在真实 TTL 过期或硬风控 `-352`/`412` 且满足 ≥30 分钟冷却时刷新）。在本地 `.env`（`chmod 600`）配置 `BILIBILI_SESSDATA` 后，日常轮询、详情和置顶仍全部走匿名隔离会话；仅当匿名连续遇到 `empty_feed`（≥2 次）或距上次 `list_ok` ≥150 秒时，才由独立 CookieJar 的登录态客户端触发**单次按需兜底**，并受严格账号安全护栏约束（最小冷却 ≥180 秒、滚动 60 分钟上限 ≤12 次、遇到 `-101`/`-352`/`-412`/`412`/`403`/`429` 立即熔断 1–6 小时并切回匿名绝不重试）。
>
> **关于 B 站登录态健康探测与全自动 Cookie 续期**：服务会在启动时及每 12 小时低频只读调用一次 `passport.bilibili.com/x/passport-login/web/cookie/info`（暴露 `dynamic_monitor_sessdata_status`、`dynamic_monitor_auth_fallback_total` 与 `dynamic_monitor_sessdata_refresh_total`）。当检测到 `refresh: true` 时：
> - 若 `.env` 同时配置了 `BILIBILI_SESSDATA`、`BILIBILI_BILI_JCT` 与 `BILIBILI_REFRESH_TOKEN`（也兼容 `BILIBILI_AC_TIME_VALUE`），引擎会自动按 B 站官方 4 步流程（RSA-OAEP SHA-256 `CorrespondPath` → `correspond/1/...` → `cookie/refresh` → `confirm/refresh`）完成无感续期、原子回写 `.env`（`0600` 权限，可选通过 `BILIBILI_SYNC_ENV_PATH` 同步到转写服务 `.env`）并线程安全热重载内存 `CookieJar`（零重启），且带 ≥12h 最小冷却与失败熔断保护；
> - 若仅配置了 `BILIBILI_SESSDATA`，则自动优雅降级为只读探测模式（记录 `dynamic_monitor_sessdata_refresh_total{result="skipped_missing_creds"}` 且保持 `status=2` 供 Grafana 告警）。
chmod 600 .env
# 在「史诗级韭菜」群添加自定义机器人，打开签名校验，把地址和密钥写入 .env
# 配图预览还要把飞书自建应用的 FEISHU_APP_ID 和 FEISHU_APP_SECRET 写入 .env
./bin/monitor check-config --probe
./bin/monitor test-notification
./bin/monitor service install
./bin/monitor service health
./bin/monitor status
```

已经装过服务时，更新代码后：

```sh
git pull
make build
./bin/monitor service start
./bin/monitor service health
./bin/monitor check-config
```

`service stop` 会 `disable` 再 `bootout`，下次登录不会因为 `RunAtLoad` 自动拉起；`service start` 会先 `enable`，任务还在 launchd 里则 `kickstart`，否则重新 `bootstrap`。

首次启动会把最近一天里还没发过的动态补进群，更早的只记成基线。之后的新动态和编辑会发。要补最近几条：

```sh
./bin/monitor catchup --limit 5
./bin/monitor catchup --limit 5 --force
```

状态接口只听 `127.0.0.1:19039`（管理端口 `19038`），和开播提醒的端口错开。

```sh
curl -f http://127.0.0.1:19039/healthz
curl -f http://127.0.0.1:19039/readyz
curl -f http://127.0.0.1:19039/livez
curl http://127.0.0.1:19039/status
curl http://127.0.0.1:19039/metrics
```

`/livez` 只看进程还在轮询。`/readyz` 要求进程处于运行中且心跳未过期。`/healthz` 在最近错误非空，或最近一次成功拉到列表的时间过旧时返回 503。`/metrics` 输出 Prometheus 指标。`service health` 会显示 launchd 是否在跑、业务进程是否在跑及 PID，再打印状态，并按同样规则决定是否失败。`status` 与 JSON 状态里也有运行中、PID；最近一条非置顶若是视频，会带上可读的总时长。

状态接口默认只听本机回环。若设置 `MONITOR_STATUS_TOKEN`，`/status` 与 `/metrics` 需要 `Authorization: Bearer <token>`；留空保持本机默认开放。`/livez`、`/readyz`、`/healthz` 仍可直接探测，方便 Docker 健康检查。

同一数据目录只允许一个发送进程。`run`、`catchup` 和 `test-notification` 会锁住 `var/monitor.lock`。锁已被占用时进程直接退出，不会双发。

launchd 把标准输出和标准错误追加到 `var/monitor.log`、`var/monitor.err.log`，并一直打开这两个文件。进程启动后每 30 秒检查一次：`monitor.log`、`monitor.err.log`、`events.log` 任一达到 2 MiB 就复制成 `.1`，旧备份依次后移，最多保留 3 个备份，再把当前文件截断。

业务事件写在 `var/events.log`（JSON 行），包括：每轮列表成功或失败及原因、卡片入队、发送成功或失败。不会写入 Webhook、密钥或 Cookie。

`.env` 权限宽于 `600` 时，启动、检查配置和发送都会失败。报错只说权限，不打印密钥。没有 `.env`、只靠环境变量注入时可以启动。

停掉：

```sh
./bin/monitor service stop
```

## 迁到云主机

Mac 和云上只能留一个发送端，否则同一条动态会发两次。

1. 停掉 Mac：`./bin/monitor service stop`
2. 把仓库放到云主机，单独准备 `.env`（不要把 Mac 的密钥拷进 Git）
3. 把 `var/state.db` 拷过去，避免把已经发过的动态再发一遍
4. 任选一种启动方式

Docker Compose（在仓库根目录准备好 `.env`）：

```sh
docker compose -f deploy/cloud/compose.yaml up -d --build
docker compose -f deploy/cloud/compose.yaml ps
```

没有 Docker 时，用同一份代码编出的 Linux 二进制。单元文件在 `deploy/cloud/dynamic-monitor.service`，改掉里面的安装目录后：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/monitor-linux-amd64 ./cmd/monitor
# 拷到云主机后
./monitor-linux-amd64 --root /opt/dynamic-monitor run
```

容器里的健康检查访问容器自己的 `127.0.0.1:19039/healthz`。最近错误非空，或最近成功拉到列表的时间过旧时，检查失败。状态接口不对外网开放。

云上的 `service install` 会提示改用 compose 或 systemd。业务命令相同：`./bin/monitor check-config --probe`、`./bin/monitor test-notification`、`./bin/monitor catchup`。

## 行为

支持完整 B 站动态与卡片类型：绿色「发布了新动态」、橙色「发布了充电专属动态」（带 `⚡ 【充电专属】` 标识并保留真实标题/正文与解锁提示）、黄色「编辑了动态 / 编辑了充电专属动态」（红字删除、绿字新增）、橙色「新置顶评论」、蓝色「发布了新视频」/ 橙色「发布了充电专属视频」、靛蓝「转发了动态」、浅蓝「发布了新专栏」、红色「分享了直播」。按钮打开这一条动态或这一条视频，不跳到空间首页。没在截图里见过的类型，例如取消置顶、普通评论、删除动态，不会发。动态带附加卡片时，正文下方会多出一个紧凑子块：`📅 预约`（如「直播预约：每周聊聊天」、开播时间、预约人数）、`📊 投票`、`🎁 互动抽奖`、`⚡ 充电抽奖`、`🛍️ 相关商品`（最多列 3 件）、`🎬 相关视频`、`🔗 相关卡片`、`🏆 赛事`。附加卡片信息存在 SQLite `additional` 字段，不参与编辑判断，预约人数变化不会被当成编辑。

视频卡片会写明总时长（支持秒数或 `duration_text` 如 `05:14` / `30:21`）。

配图和视频封面要出现在卡片里，并且能点开预览。单张动态配图做成 160×160 居中方图缩略图（`scale_type: "crop_center"` + `size: "large"`），长竖图不再撑满聊天高度，点击仍可预览原图；一条动态有 2 张及以上配图时改用飞书分栏组件 column_set 排成每行 3 列的网格（末行不足 3 张用空列补齐，2 张图也只占 1/3 宽度；列间距 8px；每格是独立 img 且 preview: true，点击可看原图）；上传时顺带读取图片尺寸，竖图/方图用 crop_center 方图缩略，横向宽图用 fit_horizontal 完整展示、不裁掉左右文字，单张横向宽图同样完整展示；视频封面仍用 `fit_horizontal` 铺满卡片。飞书自定义机器人不能直接引用 B 站外链图，也不能用「查看配图」这种文字链接代替。发送前会把图片下载下来，用飞书自建应用上传成 `image_key`，再放进卡片的 `img` 组件。这需要 `.env` 里的 `FEISHU_APP_ID` 和 `FEISHU_APP_SECRET`，应用要开通机器人能力和上传图片权限。凭证还没配好时，文字卡片照常发，配图不会假装已经显示。

飞书要单独建一个群，不要用开播提醒那个群。自定义机器人不能由程序建群：在飞书新建群，添加自定义机器人并打开签名校验，把 Webhook 和密钥写入本仓库 `.env`，再执行 `./bin/monitor service start`。

- 每 60 秒拉一页动态列表。摘要没变就不读详情。列表为空或 B 站拒绝请求时拉长间隔，不会连续重试。
- 最近 8 条（含视频、转发、直播分享等列表直出动态）每 3 分钟查一次置顶评论。置顶从无到有，或换成另一条，才发「新置顶评论」，卡片附带所属动态摘要与评论发布时间。首次看到的现有置顶只记下来，不补发。
- 最新 3 条即使摘要没变，也每 3 分钟回读一次详情，避免只改了后半段却漏掉。
- 自动通过 `/x/frontend/finger/spi` 与 `GenWebTicket` 维护持久化浏览器会话（`buvid3`/`buvid4`/`b_nut`/`bili_ticket` + `cookiejar` + Chrome-on-macOS 一致请求头），轮询自带 ±12% 自然抖动与 300–600ms 请求间隔。
- `empty_feed` 软风控采用 **<=180s（3 分钟）硬上限**退避（`75s → 110s → 150s → 上限 180s`，±10% 抖动且绝不超过 180s），并配合近 20 次轮询滑动窗口自适应调速（基础周期在 `60s → 75s → 90s → 上限 110s` 间平滑调节，恢复后自动回落 `60s`），通过 `dynamic_monitor_adaptive_interval_seconds` 与 `dynamic_monitor_policy_advisory{reason="need_sessdata"}` 暴露策略状态；明确硬风控（HTTP 412/429、业务 -412/-352 等）指数退避最长 15 分钟。
- 夜间静默时段默认开启：`Asia/Shanghai` **01:30–05:00** 将轮询间隔放缓到约 195 秒（含抖动不超过 210 秒），05:00 起恢复正常轮询；可通过 `config.yaml` 的 `quiet_hours` 关闭或调整，参见 `config.example.yaml`。
- 业务健康检查（`/healthz`）对 4 分钟内的瞬时 `empty_feed` 保持 `HEALTHY`（防止频繁抖动），超过 4 分钟无有效 `list_ok` 或任意硬错误（`412`/`-352`/飞书/DB）立即转 `UNHEALTHY`。
- 可选：在 `.env` 里配置 `BILIBILI_SESSDATA` 或 `BILIBILI_COOKIE` 作为自定义 Cookie（自动与会话指纹合并，不会被覆盖）；默认匿名自动引导会话。
- 发送失败会留在本地队列里，下次轮询继续发，不会把同一条记成已经通知。
- 凭证只在 `.env`，权限必须不宽于 `600`。仓库里没有 Webhook。
- 同一数据目录同时只能有一个发送进程。日志按 2 MiB 轮转，保留 3 个备份。

## 可选：把新视频交给转写服务

飞书卡片链路默认不变。要在发现新投稿视频时，用原生 tRPC 调用独立服务 `trpc.transcript.v1.TranscriptService` 的 `SubmitVideoJob`：

1. 把 `config.yaml` 里 `transcript.enabled` 改成 `true`。`target` 默认 `ip://127.0.0.1:19049`，超时 15 秒。
2. 如需鉴权，在 `.env` 写入 `TRANSCRIPT_API_TOKEN`。请求会带 `authorization: Bearer <token>`；token 为空则不带该 metadata。
3. Docker 里可把目标改成转写容器，例如环境变量 `TRANSCRIPT_TARGET=ip://transcript-monitor:19049`。
4. 重新 `make build` 并启动。转写调用在后台进行：失败只记 `var/events.log`，不会挡住飞书发送，也不会改 SQLite 待发队列。

未打开 `transcript.enabled` 时，行为和现在完全一样。

## 链路追踪与日志脱敏

- 打开 `transcript.enabled` 后，提交新视频时会通过 tRPC metadata 透传 `trace_id` / `x-trace-id` / `traceparent`，转写服务的任务、事件日志和 `/metrics` 会沿用同一个 `trace_id`。
- `var/events.log`、`status.json`、`/status` 的 `last_error` 以及启动失败日志会脱敏飞书/Lark Webhook、Cookie/SESSDATA、`app_secret`、`api_key`、`token`、`secret`、`password`、`authorization`/`Bearer`/`Basic` 和 `ghp_`/`sk-` 令牌形态，结构化字段递归处理。
- HTTP 处理 panic 由 tRPC `monitor_recovery` 过滤器兜底，返回系统错误而不拖垮进程；轮询、日志轮转和转写提交协程的 panic 会被隔离并记下脱敏后的堆栈。

## macOS 服务

`service stop` 会 `disable` LaunchAgent。`service start` 和 `service install` 都会先 `enable` 再 `bootstrap`，所以 `stop` 之后再 `install` 也能正常加载。

## 开发与检查

```sh
make install-hooks
```

| 命令 | 作用 |
| --- | --- |
| `make install-hooks` | 启用 `.githooks`（先串接本机全局 hook，再做仓库检查） |
| `make tools` | 安装固定版本的 golangci-lint、govulncheck、gitleaks 等工具 |
| `make fmt` | gofumpt / goimports / gofmt |
| `make lint` | golangci-lint、gofmt 与 `go vet` |
| `make test-all` | `go test`、`go test -race`、`go vet` |
| `make verify` | 格式、golangci-lint、race 测试、`govulncheck` 与密钥扫描 |

- `pre-commit`：全局 hook → 暂存 Go 文件 gofmt → 密钥泄露检查（`.env`、非空密钥赋值、`ghp_`/`sk-` 令牌、飞书 Webhook）→ `go vet` → `gitleaks`（本机已安装时）。
- `pre-push`：全局 hook → 待推送提交密钥检查 → gofmt → `go vet` → `CGO_ENABLED=0 go test -count=1 ./...` → `golangci-lint run`（含 `gocyclo <= 20` 圈复杂度硬上限）。
- GitHub Actions 以 `contents: read` 执行 gofmt、Linux + `GOOS=darwin GOARCH=arm64` 双平台 `go vet`、golangci-lint（含 `gocyclo <= 20`）、`govulncheck ./...`、gitleaks（含历史扫描）、测试、race 测试和双平台构建；PR 改了代码却没更新 `CHANGELOG.md`、`README.md` 或 `docs/` 时失败。
- `/metrics` 暴露业务黄金指标、B 站风控（`412`/`403`/`429`/`-352`/`-401`/`-412`/`-509`/`-799`/`empty_feed`）、飞书耗时与图床缓存命中率、进程 RSS/启动时间；默认启用 `512 MiB` 软内存上限（可通过 `GOMEMLIMIT` 覆盖），`var/events.log` 与 `var/monitor.log` 自动按 10 MB / 5 备份 / 14 天轮转清理。

变更记录见 [CHANGELOG.md](CHANGELOG.md)。每次合入 `master` 请同步更新。

## Staging 验收与生产蓝绿发布门禁

- 生产发布前必须先执行 `./scripts/verify-staging.sh`：在隔离临时目录完成 `APP_ENV=staging`（`CGO_ENABLED=0`）编译、`check-config` 环境隔离校验（不触碰生产配置、SQLite 或 NATS `:4222`），并向测试群发送一条 HMAC-SHA256 签名交互卡片，校验通过后写入 `var/.staging-verified-sha`。
- `./scripts/deploy-local.sh` 内置硬门禁：要求 `var/.staging-verified-sha` 与当前 `git rev-parse HEAD` 一致才允许构建与蓝绿切换；仅在紧急止血时可显式传入 `--emergency-skip-staging` 跳过。
