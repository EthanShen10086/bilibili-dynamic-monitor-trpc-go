# B 站动态提醒

盯住一个 B 站账号的动态。新动态发到飞书群；同一条被编辑时，用红字标删除、绿字标新增，再发一条。进程用 tRPC-Go 拉起，本机回环上提供状态和健康接口。

现在这份配置盯的是 **史诗级韭菜**（mid `322005137`）。2026-12-10 那条「现在市场对物业股的态度」就是这个账号，接口写着「编辑于 2026年12月10日 12:22」。卡片标题沿用原来群里的「呆咪」，要改只动 `config.yaml` 的 `display_name`。

和开播提醒是两套服务、两个群。不要把开播提醒的 Webhook 填到这里。

## 本机

需要 Go 1.26 或更新。

```sh
make build
cp .env.example .env
chmod 600 .env
# 在目标飞书群添加自定义机器人，打开签名校验，把地址和密钥写入 .env
./bin/monitor check-config --probe
./bin/monitor test-notification
./bin/monitor service install
./bin/monitor service health
```

首次启动只把当前已经能看到的动态记成基线，不会把历史动态灌进群。之后的新动态和编辑会发。要补最近几条：

```sh
./bin/monitor catchup --limit 5
./bin/monitor catchup --limit 5 --force
```

状态接口只听 `127.0.0.1:19039`（管理端口 `19038`），和开播提醒的端口错开。

```sh
curl -f http://127.0.0.1:19039/livez
curl http://127.0.0.1:19039/status
```

`/livez` 只看进程还在轮询。`/healthz` 在最近一次拉动态失败时返回 503。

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

容器里的健康检查访问容器自己的 `127.0.0.1:19039/livez`。状态接口不对外网开放。

云上的 `service install` 会提示改用 compose 或 systemd。业务命令相同：`check-config --probe`、`test-notification`、`catchup`。

## 行为

截图里出现过的三种卡片都会发：新动态、编辑（红字删除、绿字新增）、UP 主新置顶评论。没在截图里见过的类型，例如取消置顶、普通评论、删除动态，不会发。

飞书要单独建一个群，不要用开播提醒那个群。自定义机器人不能由程序建群：在飞书新建群，添加自定义机器人并打开签名校验，把 Webhook 和密钥写入本仓库 `.env`，再执行 `./bin/monitor service start`。

- 每 60 秒拉一页动态列表。摘要没变就不读详情。
- 最近 8 条每 3 分钟查一次置顶评论。置顶从无到有，或换成另一条，才发「新置顶评论」。首次看到的现有置顶只记下来，不补发。
- 最新 3 条即使摘要没变，也每 3 分钟回读一次详情，避免只改了后半段却漏掉。
- B 站拒绝请求时，间隔加倍，最长 15 分钟，成功后回到 60 秒。
- 发送失败会留在本地队列里，下次轮询继续发，不会把同一条记成已经通知。
- 凭证只在 `.env`。仓库里没有 Webhook。
