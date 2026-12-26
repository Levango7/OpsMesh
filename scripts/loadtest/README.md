# OpsMesh 负载基线（k6）

发布前的**手工门禁**，用于验证控制面在目标负载下满足 SLO。CI 不跑（需要真实栈 + 数据）。

## 判据

| 指标 | 阈值 | 依据 |
|---|---|---|
| `http_req_failed` | `rate < 0.001` | 与灰度预案 §3.2 「5xx ≤ 0.1%」一致 |
| `http_req_duration` | `p(99) < 300ms` | ADR-4 触发阈值（P99>300ms 才考虑只读副本/Redis Stream） |

> `auth_denied_rate` 是自定义指标：受保护端点返回 401/403 的比例。它**不计入**失败率（无 token 的压测会大量 401），但应接近 0——持续偏高说明 token/租户配置错了。

## 运行

```bash
# 冒烟（2 VU / 30s，验证脚本与鉴权可用）
k6 run scripts/loadtest/k6-baseline.js

# 负载基线（1→50 VU / 约 5.5min）
bash scripts/loadtest/run-baseline.sh
# 或 PowerShell
pwsh scripts/loadtest/run-baseline.ps1

# 指定目标与凭证
BASE_URL=https://opsmesh.example.com TOKEN='<jwt>' TENANT=t1 \
  k6 run -e SCENARIO=load scripts/loadtest/k6-baseline.js

# 压力上限探测
k6 run -e SCENARIO=stress -e TOKEN=... scripts/loadtest/k6-baseline.js

# soak（稳态 10 VU / 30min，找「随时间劣化」）
k6 run -e SCENARIO=soak -e TOKEN=... scripts/loadtest/k6-baseline.js
# 调时长 / 并发（默认 30min / 10VU）
SOAK_MINUTES=60 SOAK_VUS=20 k6 run -e SCENARIO=soak -e TOKEN=... scripts/loadtest/k6-baseline.js
```

环境变量：

| 变量 | 默认 | 说明 |
|---|---|---|
| `BASE_URL` | `http://127.0.0.1:8080` | 控制面地址（去掉尾斜杠） |
| `TOKEN` | 空 | Bearer JWT；为空时只压 `/healthz`、`/readyz` |
| `TENANT` | `default` | `X-Tenant-ID` |
| `SCENARIO` | `smoke` | `smoke` / `load` / `stress` / `soak` |
| `SOAK_MINUTES` | `30` | 仅 soak：稳态时长（分钟） |
| `SOAK_VUS` | `10` | 仅 soak：恒定并发（故意不制造峰值） |

## 基线记录模板

每次切版或改核心路径（分页/限流/SSE/联邦）后记录一行：

| 日期 | commit | 场景 | VU | RPS | P99 | 错误率 | 备注 |
|---|---|---|---|---|---|---|---|
| 2026-11-16 | `<sha>` | load | 50 | — | — | — | 首次基线待跑 |

**未跑基线不放行 L2 全量灰度**（见 `docs/canary-release-and-rollback-plan.md` §2.3）。

## 端点说明

- `/healthz`、`/readyz`：无鉴权探活，`readyz` 依赖选主/存储状态。
- `/api/v1/devices|tasks|tenants?page=1&pageSize=20`：ADR-3 服务端分页路径；压测同时覆盖分页解析与列表查询。
- 需要更高覆盖时，在 `k6-baseline.js` 的 `default` 里按同一 `get()` 模式追加，并保持 `tags.endpoint` 唯一。

## 结果解读

- `p(99)` 超标但错误率正常：看 `http_req_duration{endpoint:...}` 分组，通常是列表查询或 `readyz` 的选主检查慢。
- 错误率超标：先确认 `auth_denied_rate` 与 401/403 分布；真实 5xx 才按灰度预案回滚判据处理。
- 压测机与目标同机时，k6 自身 CPU 会成为瓶颈：RPS 饱和而延迟平稳时优先怀疑压测机。

### soak 看什么（与 load/stress 不同）

soak 不测峰值，测**趋势**。三条判据都要「前后不漂」：

1. **失败率漂移** —— 前 5 分钟绿、后面逐渐红，是资源泄漏/池耗尽的典型形态；
2. **`p(99)` 漂移** —— 随时间单调抬升，通常是缓存退化或连接未释放；
3. **吞吐塌陷** —— 看自定义指标 `iteration_count` 的 rate 趋势：稳定 VU 下它应当平稳，
   持续下滑说明单次迭代在变慢（而不是 VU 变了）。

> 注：k6 的 `thresholds` 是全窗口聚合，**测不出漂移**；soak 的结论要看 summary 的
> 分位趋势与 `iteration_count`，必要时把 `K6_OUT` 接到时序库按时间切片。

**soak 不进 CI 的理由与 load 相同**（需要真实栈 + 真实数据）；它是发布前手工门禁的一环。

---

## 规模档（devices / tasks）——`scripts/loadtest/scale/`

`loadgen.go`/`k6-baseline.js` 默认只压空库（demo 预置 2–3 台设备）。回答「**设备/任务存量到 1k–5k 时读面还行不行**」
用 `scripts/loadtest/scale`（Go，同模块内 `internal/agent` 的 gRPC 客户端直连注册通道）：

- 经真实 gRPC `Register` 注册 N 个模拟 agent（`store.Register` 落 `dev-<agentID>` 设备）；
- 经 HTTP `POST /api/v1/tasks` 建 M 个任务；
- 10 VU × 5 端点（healthz/readyz/devices/tasks/agents，各 `page=1&pageSize=20`）+ `-think 100ms`
  跑读面；输出 `p50/p95/p99`、RPS、错误率与（可选 `-pid`）控制面进程 CPU/RSS 采样。

```bash
go run ./scripts/loadtest/scale -base http://127.0.0.1:19880 -grpc-port 19881 \
  -devices 5000 -tasks 5000 -vus 10 -think 100ms -duration 30s -pid $CP_PID -out /tmp/scale-5000.json
```

注意：
- 控制面应以 `--demo=true --trust-gateway-headers` 起（身份由 `X-Tenant-ID`/`X-User-Id` 注入，同 smoke 脚本）；
- **默认 `--tenant-rate-limit=1000` 会在 seed/读面触发 429**（这是限流按设计生效）；测后端容量时显式加
  `--tenant-rate-limit=0 --cb-rate-limit-per-sec=0` 并在报告里注明；
- 每档之间请重启控制面（memory store 是内存态），不同档不共享 seed。
- 首次实测结果见 `docs/evaluation/scale-loadtest-2026-12-27.md`（1k/2k/5k 三档，memory/demo 单进程）。
