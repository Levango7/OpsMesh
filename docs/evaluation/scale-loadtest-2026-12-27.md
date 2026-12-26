# OpsMesh 规模压测报告 — 1k / 2k / 5k 设备与任务（C-5 / F1）

> **口径**：2026-12-27 本机（Windows amd64，AMD Ryzen 9 7945HX 16C/32T，31.2 GB）单进程
> `controlplane --store=memory --demo=true --trust-gateway-headers` 的**本地规模压测**。
> 它回答「memory/demo 单进程在 1k/2k/5k 设备与任务存量下，读面延迟/吞吐/CPU/内存是多少」，
> **不构成** SQL/MySQL、多副本 HA、Redis/Kafka、CNI、跨网段场景的容量承诺。
> 文档中 ≥50000 台的容量数字仍为「设计目标（无压测证据）」——见 `docs/architecture.md` 第 8 章。

## 1. 结论（先看）

- **三档（1k/2k/5k 设备 + 同量任务）全部通过读面 SLO**（overall `p99 < 300ms`、错误率 `0%`）：
  | 档 | overall p50 / p95 / p99 | RPS | 错误率 | 控制面 CPU(avg/max) | 控制面 RSS(avg/max) |
  |---|---|---|---|---|---|
  | 1k | 1.16 / 9.28 / **20.14 ms** | 438.3 | 0.00% | 49% / 67% | 79.4 / 95.6 MB |
  | 2k | 1.59 / 15.07 / **22.91 ms** | 413.2 | 0.00% | 85% / 122% | 108.9 / 153.6 MB |
  | 5k | 3.65 / 27.60 / **44.65 ms** | 362.0 | 0.00% | 177% / 244% | 154.5 / 240.4 MB |
- **规模带来的代价随 N 线性抬升**：`/api/v1/tasks` 列表 p99 32.7→30.6→54.1 ms、`/api/v1/devices` p99 15.2→12.8→19.9 ms；
  控制面 CPU 从 0.5 核升到 ~1.8 核（5k 档，~362 rps 读负载下）。这与「列表端点在请求内对全量快照排序」的 O(N log N) 形态一致
  （`internal/controlplane/server_devices.go:48-55` 的 `sort.SliceStable(allDevs)`），是后续上到 5k 以上时首先要改的点。
- **seed 吞吐（一次性写入，不是稳态）**：16 并发 gRPC `Register` 注册 1k/2k/5k 分别 **0.21s / 0.93s / 4.61s**；
  16 并发 HTTP `POST /api/v1/tasks` 建 1k/2k/5k 任务分别 **0.19s / 0.44s / 1.00s**（本轮关闭了限流，见 §4）。
- **默认租户限流按设计生效**：不关限流时，无限速 seed 2000 任务有 598/2000 失败、5000 任务有 2794/5000 失败
  （均为 429；默认 `--tenant-rate-limit=1000` req/s）。测后端容量时用 `--tenant-rate-limit=0 --cb-rate-limit-per-sec=0` 显式关闭。

## 2. 环境与版本

| 项 | 值 |
|---|---|
| 被测二进制 | `opsmesh`，`main @ c6afd446`（`git rev-parse --short HEAD`），`go version -m` → **go1.26.12** |
| 启动参数 | `--mode=controlplane --store=memory --demo=true --trust-gateway-headers --tenant-rate-limit=0 --cb-rate-limit-per-sec=0 --http-port=19880 --grpc-port=19881 --metrics-port=19882` |
| 客户端 | `scripts/loadtest/scale`（同机）；`-vus 10 -think 100ms -duration 30s` |
| 主机 | Windows amd64，AMD Ryzen 9 7945HX（16C/32T），31.2 GB RAM |
| 安全上下文 | demo + trust-gateway-headers（本地回环、无 TLS）；**非生产** |

## 3. 方法

1. **seed 设备**：`scripts/loadtest/scale` 经真实 gRPC 通道（`agent.GRPCClient`，JSON codec）对
   `opsmesh.v1.Registration/Register` 注册 N 个模拟 agent（`scale-agent-00000..`，segment=`seg-scale`）。
   `store.Register` 为每个 agent 自动落一条 managed 设备（`dev-<agentID>`）——与真 agent 注册同路径。
2. **seed 任务**：HTTP `POST /api/v1/tasks`（`X-Tenant-ID: default`、`X-User-Id: u-admin` 头，`--trust-gateway-headers` 注入身份），
   挂到已注册的 scale agent 上，`echo scale-load` 模板。
3. **读面负载**：10 个 VU，每轮顺序打 5 个端点（`/healthz`、`/readyz`、`/api/v1/devices?page=1&pageSize=20`、
   `/api/v1/tasks?page=1&pageSize=20`、`/api/v1/agents?page=1&pageSize=20`），`think=100ms`（≈440 rps 上限），持续 30s。
4. **进程采样**：按 controlplane PID 用 `gopsutil/process` 每 1s 采 CPU%（进程视角，100%=1 核）与 RSS。
5. 原始 JSON：`docs/evaluation/runs/2026-12-27/scale-{1000,2000,5000}.json`。

## 4. 结果明细（每档）

各档端点 p50/p99（ms）：

| 端点 | 1k p50/p99 | 2k p50/p99 | 5k p50/p99 |
|---|---|---|---|
| healthz | 0.52 / 9.07 | 0.51 / 3.03 | 0.00 / 3.73 |
| readyz | 0.52 / 4.94 | 0.52 / 2.26 | 0.52 / 2.93 |
| devices | 1.08 / 15.16 | 1.52 / 12.83 | 4.05 / 19.88 |
| tasks | 4.79 / 32.74 | 10.48 / 30.58 | 19.48 / 54.07 |
| agents | 2.73 / 24.21 | 4.96 / 16.54 | 8.24 / 25.89 |

seed 耗时：`Register` 1k 0.21s / 2k 0.93s / 5k 4.61s；`POST /tasks` 1k 0.19s / 2k 0.44s / 5k 1.00s；
三个档位的计数与错误数：1k 13150 req/0 err，2k 12395/0，5k 10860/0（每端点各 ~2100–2787 次）。

**默认限流观测（未关限流时的首轮）**：seed 2000 任务 → ok=1402 / failed=598；seed 5000 → ok=2206 / failed=2794；
读面未节流时 devices/tasks/agents 三端点 429 占 ~89–91%（healthz/readyz 不受限流影响）。
这是 `--tenant-rate-limit=1000` 的预期行为；做容量测量时显式置 0（并如实记录）。

## 5. 边界与未覆盖（如实）

- **仅 memory store 单进程**：未覆盖 MySQL/SQLStore、多副本 HA/leader、Redis 会话/SSE、Kafka 事件总线、CNI/跨网段/联邦。
- **同机压测**：客户端与被测同机（共享 16C32T）；没有跨机网络、没有独立负载机。
- **读面为主**：写路径只做了 seed 阶段（一次性）；未测并发写、任务状态机变更、SSE 推送扇出、多租户并行。
- **无长时 soak**：单档 30s；不做 24h/7d 稳定性结论（`scripts/loadtest/` 的 k6 soak 场景另用）。
- **不代表 ≥50000 台**（`docs/architecture.md` 第 8 章仍标「设计目标，未实测」）。

## 6. 复现

```bash
# 1) 构建 + 起控制面（先取一个空闲 HTTP/gRPC/metrics 端口对）
go build -o /tmp/opsmesh ./cmd/opsmesh
/tmp/opsmesh --mode=controlplane --store=memory --demo=true --trust-gateway-headers \
  --tenant-rate-limit=0 --cb-rate-limit-per-sec=0 \
  --http-port=19880 --grpc-port=19881 --metrics-port=19882 > /tmp/cp.log 2>&1 &
CP_PID=$!

# 2) 跑一档（示例 5000 设备 + 5000 任务）
go run ./scripts/loadtest/scale -base http://127.0.0.1:19880 -grpc-port 19881 \
  -devices 5000 -tasks 5000 -vus 10 -think 100ms -duration 30s \
  -pid "$CP_PID" -out /tmp/scale-5000.json
```

> 说明：`scripts/loadtest/scale` 的 `-devices/-tasks` 每档建议**重启全新 controlplane**（内存态）后再测，
> 不同档之间不共享 seed 数据；`-pid` 可选（不给则跳过 CPU/RSS 采样）。

## 7. 关联

- 清单：`docs/projects/owner-decisions-2026-12-17.md` C-5 / `docs/p0-bid-access-estimate-2026-11-10.md` §2.5 F1
- 既有基线与工具：`scripts/loadtest/README.md`（k6 / loadgen）、`scripts/loadtest/BASELINE.md`（历史 50VU 基线）
- 容量口径：`docs/architecture.md` 第 8 章（设计目标，未实测）
