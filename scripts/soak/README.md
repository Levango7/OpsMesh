# scripts/soak — 长跑存活复现与取证

`real-stack-repro.sh` 是 issue #97（controlplane 真栈跑约 20min 后 `/healthz` 10s 超时、整站失联）
的**真栈复现 + 停摆取证**脚本。它与 `.github/workflows/soak.yml` 里的单测级 soak 互补：

- `soak.yml` 的单测跑在内存 store 上，验证「进程/HTTP 路径」20min 不 stall、SSE 不泄漏；
- 本脚本跑在**真 controlplane + 真 MySQL** 上，并额外采集 #97 定性所需的**停摆瞬间取证**。

## 取证口径（对齐 #97）

| 证据 | 机制 | 说明 |
|---|---|---|
| 停摆判据 | 单次探测「拿不到任何响应」或耗时 ≥ `STALL` | 整进程停摆时无论卡在鉴权中间件 / handler / DB ping 都会超时；按延迟判，**不依赖状态码**（快 401 也证明 HTTP 层存活） |
| GC 成因 | `GODEBUG=gctrace=1` | 停摆期间若 GC 频率飙升 + pause 变长 → 坐实 GC thrash/OOM |
| goroutine 全量栈 | `SIGQUIT`（Go runtime 打到 stderr） | **Linux 专属**：可看到卡在 `gcBgMarkWorker` / `netpoll` / `readPacket` / 锁 / DB 哪一层 |
| pprof | `/debug/pprof/{goroutine,heap,allocs}` | 需 `--require-auth` 下的 Bearer token（`AUTH_TOKEN`），可选 |
| 资源 | `docker stats --no-stream` | 停摆瞬间的内存/CPU |

## 运行前提

1. 一台**独占机**（Linux；`SIGQUIT` 仅在 Linux 触发 goroutine dump，Windows 不行）。
2. 一个干净的 MySQL：库 `opsmesh`，用户 `opsmesh/repropass`（或设 `MYSQL_DSN`）。
   例如 `docker run -d --name omrepro-mysql -e MYSQL_ROOT_PASSWORD=repropass -e MYSQL_DATABASE=opsmesh -e MYSQL_USER=opsmesh -e MYSQL_PASSWORD=repropass -p 3307:3306 mysql:8.0`。
3. `go build -o /tmp/omrepro/opsmesh ./cmd/opsmesh`（脚本用 `BIN` 指定）。

## 用法

```bash
# 1) 只验证「起服务 → SIGQUIT dump → gctrace」取证机制（数秒）
bash scripts/soak/real-stack-repro.sh selftest

# 2) 正常复现（默认 1200s = 20min；可传秒数）
bash scripts/soak/real-stack-repro.sh 1200
```

证据落在 `$TEMP/omrepro-evidence/<时间戳>/`：`driver.log`、`cp.log`（含 gctrace + SIGQUIT 栈）、
`goroutine-*.txt` / `heap-*.txt` / `allocs-*.txt`（有 token 时）、`dockerstats-*.txt`、`STALL-REASON-*.txt`。

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `BIN` | `/tmp/omrepro/opsmesh` | controlplane 可执行文件 |
| `MYSQL_DSN` | `opsmesh:repropass@tcp(127.0.0.1:3307)/opsmesh?parseTime=true` | 真 MySQL |
| `AUTH_TOKEN` | 空 | 有则停摆时一并抓 pprof |
| `STALL` | `2.0` | 单次探测判停摆的秒数（#97 真症状是 10s） |
| `EVID` | `$TEMP/omrepro-evidence/<时间戳>` | 证据目录 |
| `HTTP_PORT` / `GRPC_PORT` | `18080` / `19090` | 控制面端口 |

## 已在本仓验证

- controlplane 连真 MySQL、应用全部 44 个迁移、正常监听；`gctrace` 输出正常。
- Linux 容器内 `SIGQUIT` 产出完整 goroutine dump（`runtime.futex` / `stopm` / `findRunnable` 等），
  证明停摆取证机制在 Linux 上有效。
- 本机（Windows）`kill -QUIT` 不触发 dump —— 故真机复现必须在 Linux 独占机 / 自托管 runner 上跑。
