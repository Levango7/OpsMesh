# MySQL 双进程 outbox HA 实验室（GitHub-hosted，免 AWS）

## 目的与边界

在不接触生产环境、不使用 AWS 的前提下，用**两个真实 opsmesh 控制面进程**共享同一个 MySQL
数据库，验证高危 AI 提案 outbox 的投递租约与 fencing 行为：

```text
POST /api/v1/aiops/propose → ai_change_outbox (MySQL) → outbox worker (每个 opsmesh 进程各一份)
→ 租约 ClaimNextAIChange → LEVEE 提案接收端点（lab stub）→ CompleteAIChangeAttempt
```

本切片只验证**投递**（opsmesh → LEVEE 提案接收）：不创建审批、不执行变更、不宣称
JOINT-P1 端到端。stub 只扮演 LEVEE 的验收端点（返回合法的 ProposalAcceptance），
不支持 mTLS/鉴权失败等其它分支（那些由 failure-matrix 测试覆盖）。

## 运行方式

GitHub Actions 中手动运行 **outbox-mysql-ha-lab**，或在 WSL / Linux + Docker 本机执行：

```bash
gh workflow run outbox-mysql-ha-lab.yml

# 本机（Linux 或 WSL，需 docker 与 go）
go build -o /tmp/opsmesh ./cmd/opsmesh
python3 scripts/drill/outbox_mysql_ha_lab.py \
  --work-dir /tmp/outbox-ha-lab --image mysql:8.4 --opsmesh-bin /tmp/opsmesh
```

可选 `--mysql-dsn` 指向现成 MySQL（需已存在 `opsmesh` 库；建议空库，避免其它租户的可领取
outbox 行被 worker 领走）。

## 场景与判据

两个真实 opsmesh 进程使用同一 MySQL DSN、同一 JWT secret（所以 token 跨进程有效）与同一个
LEVEE stub URL；outbox 轮询间隔 1s；仅 demo 隔离环境（`--store=mysql --allow-insecure-store
--demo`，随机 admin 口令与随机 `--jwt-secret`）。

| 场景 | 步骤 | 判据（全部通过才算 PASS） |
|---|---|---|
| `live_lease_exactly_once` | 两进程存活；`/propose` 入队；stub 按住第一次投递请求 2.5 个轮询周期后放行；再等 2.5 个周期 | 租约 epoch=1；被按住期间第二次进程不提交（hits=1）；状态 `sending`；放行后 delivered 且 `attempt_count=1`；终态行两进程都不重放（hits 仍为 1） |
| `crash_lease_takeover` | 再入队一条；stub 按住第一次投递后对两个进程 `SIGKILL`；等真实 2 分钟租约过期 + 3s；stub 改为立即接受；启动一个新的 opsmesh 进程 | 被杀时行保持 `sending`/epoch=1；租约先过期；新进程领取并完成 delivery：最终 `delivered`、`lease_epoch=2`、`attempt_count=1`（死掉的尝试没有完成）；hits 恰好 +1；终态行不重放 |

`lease_epoch` 从 1 到 2 是 MySQL 条件 UPDATE 的 fenced 领取结果。**旧 owner+epoch 的完成写入
被 MySQL 拒绝**（`ErrAIChangeLeaseConflict`）由 `TestSQLAIChangeOutboxMySQL` /
`TestSQLAIChangeOutboxPostgres` 的 store 级并发用例覆盖（CI integration job 运行）。

## 隔离与清理

- 每次运行启动独立 `mysql:8.4` 容器（随机容器名与随机端口，`MYSQL_DATABASE=opsmesh`）；
- root 密码由 `secrets.token_hex(16)` 随机生成，只写入 0600 的临时 env 文件并交给
  Docker `--env-file`，不进命令行；
- opsmesh 的 DSN 走 `OPSMESH_MYSQL_DSN` 环境变量，admin 口令/JWT secret 走环境变量并随机生成；
- 成功或失败都会终止全部 opsmesh 进程、关闭 stub、删除容器与 env 文件；
- evidence 只保留 `tenant_id`/`kind`/`idempotency_key`/状态/epoch/attempt 计数/时间戳，
  不含密码、DSN、token 或原始 payload。

## 证据 artifact

运行后 `<work-dir>/outbox-ha-evidence.json`（schema `opsmesh-outbox-mysql-ha-evidence/v1`）：

- `environment`：MySQL 镜像/来源（隔离容器或外部 DSN）、opsmesh 进程数；
- `scenarios.live_lease_exactly_once` / `scenarios.crash_lease_takeover`：各自 `checks`、
  观测值（`status`/`attempt_count`/`lease_epoch`/`lease_expires_at`）与 `passed`；
- 顶层 `passed` 只有在全部 check 为 true 时才为 true。

本地实跑快照：[`runs/2026-12-20/outbox-ha-evidence.json`](runs/2026-12-20/outbox-ha-evidence.json)。

## 首次实跑结果（2026-12-20 UTC）

环境：WSL2 Ubuntu 24.04 + Docker + `mysql:8.4` 隔离容器 + 两个真实 opsmesh 进程 +
Python stub LEVEE；窗口 19:20:44Z–19:24:53Z。

- `live_lease_exactly_once`：**PASS**（6/6 checks）：租约 epoch=1；被按住期间 hits=1；
  放行后 `delivered`、`attempt_count=1`；终态不重放。
- `crash_lease_takeover`：**PASS**（6/6 checks）：SIGKILL 后行保持 `sending`/epoch=1；
  租约过期后等待 122.9s 启动新进程；最终 `delivered`、`lease_epoch=2`、`attempt_count=1`、
  hits 恰好 3（场景 1 的 1 次 + 被杀尝试的 1 次 + 接管成功的 1 次）；终态不重放。
- 总结果：`passed=true`。

## 诚实边界

- 两个进程在同一主机上，`haInstanceID()` 取 hostname，所以两者的 `lease_owner` 字符串相同；
  租约互斥由 `lease_expires_at` 与 `lease_epoch` 保证，epoch 1→2 的接管与 fencing 判据不受影响；
- 本实验没有让 LEVEE 侧做失联重试（`resolution-outage` 场景由 P1 评估 lab 覆盖）；
- 这是隔离 lab 结果，不是生产 HA 验收；不涉及客户数据或生产库。
