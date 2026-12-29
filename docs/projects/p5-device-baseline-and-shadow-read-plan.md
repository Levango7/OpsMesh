# P5 device 七日基线与影子读对账 — 采集/演练方案

- **依据**：`docs/projects/TD-60-cutover-schedule.md` §3 P5（第 146 行）、§2 device 域 50/50 切换（第 239/266 行）、`docs/td60-device-cutover-runbook.md` §2.4/§4、`docs/projects/s5-device-go-no-go-record-2026-12-28.md` §二
- **责任**：P5 七日基线观察员 = qoder（TD-60 §3 P5 行）；device 域 owner = kilo
- **交付日期**：2026-12-28（UTC）
- **当前状态（必须如实引用）**：**P5 数据未归档，staging 复核环境未就绪**。本文件交付的是可执行采集工具与演练/归档模板，**不包含任何真实 staging 指标，也不宣称 P5 或影子读对账已闭合**。要关闭 P5，必须满足下列二者之一：
  1. 在可达 staging（或既有看板所在的真实环境）完成 7 个自然日基线采集并归档到 `docs/projects/evidence/p5-device-baseline-<日期>/`；或
  2. 项目 owner 在 `docs/projects/s5-device-go-no-go-record-2026-12-28.md` 中书面豁免并记明理由（豁免仍不改变本文件对「数据未归档」的陈述）。

## 1. P5 要求（原文口径）

| 项 | 要求 |
|---|---|
| 指标 | 切流前 **7 个自然日**同域基线：**5xx 率、p99、核心动作成功率、429、leader 数量、stale task、batch 计数** |
| 数据来源 | 用**既有看板回溯导出**（不是从切流当天才开始采集） |
| 证据形态 | **看板快照 + CSV** |
| 责任 | 观察员（qoder） |
| 归档位置 | `docs/projects/evidence/p5-device-baseline-<YYYYMMDD>/`（本方案约定） |

> 口径提醒：P5 是「切流前基线已冻结」。脚本只补充/固化采样证据；若既有看板有 7 日历史数据，应优先从看板回溯导出 7 日窗口，再用脚本持续采样留痕。

## 2. 当前状态与缺口

| 项 | 现状 | 是否闭合 |
|---|---|---|
| 7 日指标数据 | 仓库内无 device 域 7 日基线快照/CSV；staging 当前不可达，看板访问未提供 | ❌ 未归档 |
| 采集工具 | `deploy/scripts/p5-device-baseline-snapshot.sh`（本 PR 新增） | ✅ 工具已备 |
| 归档/演练模板 | 本文件（含 CSV 列定义、归档清单、影子读对账差异表模板） | ✅ 模板已备 |
| staging 影子读对账 | 无 staging 环境可执行；本地不能产生真实新旧两侧对账 | ❌ 未执行 |

**不要**用本地 memory 桩、合成数字或空表冒充 P5 归档或影子读结果。

## 3. 从 Grafana/既有看板回溯导出

若既有看板可访问，按以下步骤冻结 7 个自然日基线（窗口截止时点记为 `T0`，即切流窗口前一日 23:59:59）：

1. **确定窗口**：`T0-7d` ~ `T0`（7 个自然日，含完整业务高峰）。
2. **逐指标导出**：
   - 5xx 率：`sum(rate(opsmesh_http_requests_total{status=~"5.."}[5m])) / sum(rate(opsmesh_http_requests_total[5m]))`（按需按 path 限定核心动作）；记录快照与 CSV。
   - p99：`histogram_quantile(0.99, sum(by(le))(rate(opsmesh_http_request_duration_seconds_bucket[5m])))`。
   - 核心动作成功率：按核心路由（如 `GET /api/v1/devices`、详情、provision、metrics、system）分状态统计成功/总数；看板无现成面板时从 `opsmesh_http_requests_total` 按 path/status 导出。
   - 429：`sum(opsmesh_http_requests_total{status="429"})` 及其 rate。
   - leader 数量：`opsmesh_leader_status`（本实例角色；多副本按实例汇总 `== 1` 的数量）。
   - stale task：看板若无现成序列，从 task 侧看板/DB 导出；当前控制面 metrics **没有** stale task 专属序列（仅有 `opsmesh_task_reclaimed_total` 累计回收数、`opsmesh_task_deadletter_size` 死信数，语义不等价）。
   - batch 计数：从 task 侧看板或 `batches`/日志导出；当前控制面 metrics **没有** batch 计数序列。
3. **快照留档**：每个面板导出 PNG 或 JSON（如 Grafana `/api/dashboards/uid/<uid>` 导出 JSON、面板图片），命名含指标名与时间窗。
4. **CSV 留档**：按 `p5-baseline.csv` 同结构或按指标逐行（`metric,window_start,window_end,value,source_query`）导出。
5. **归档**：复制到 `docs/projects/evidence/p5-device-baseline-<YYYYMMDD>/`，目录内至少包含：
   - `p5-baseline.csv`（脚本采集的逐次汇总，若使用脚本）
   - `metrics/cp-*.prom`（或抽样节选，若体积过大需在 README 说明抽样规则）
   - `dashboard-*.png|json`（看板快照）
   - `README.md`（窗口起止、数据源、导出人、导出时间、指标缺口/代理、是否 owner 豁免）
   - `manifest.sha256`（可选，记录文件校验和）
6. 在 `docs/projects/s5-device-go-no-go-record-2026-12-28.md` 的 P5 行与「补充记录」填入归档路径后，才可把状态从 ❌ 改为 ✅。**本文件不代为勾选。**

## 4. 使用采集脚本 `deploy/scripts/p5-device-baseline-snapshot.sh`

脚本只依赖 `bash` / `curl` / `awk`（`python3` 或 `python` 可选：用于签 HS256 service JWT、统计 `/api/v1/devices` 条数）。每次采样：
- 抓 `CP_BASE/metrics` 原文存到 `OUT_DIR/metrics/cp-<utc>-<n>.prom`，记录 HTTP 状态；
- 配置 `DS_BASE` 时抓 `DS_BASE/metrics` 原文存到 `OUT_DIR/metrics/ds-<utc>-<n>.prom`（不可用记 `000`，不中断）；
- 请求 `GET $CP_BASE/api/v1/devices`（有 `TOKEN` 或 `JWT_SECRET` 时带 `Authorization: Bearer`），记录 HTTP 状态、耗时 ms、设备条数（JSON 解析失败或没有 python 时留空）；
- 追加一行到 `OUT_DIR/p5-baseline.csv`。

### 4.1 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `CP_BASE` | `http://127.0.0.1:8080` | controlplane 基址（不带尾斜杠） |
| `DS_BASE` | 空 | device-svc 基址；空 = 不抓 device-svc metrics |
| `JWT_SECRET` | 空 | 控制面 HS256 共享密钥；脚本用 python 现签 `tenant_id` JWT 作 Bearer |
| `TOKEN` | 空 | 直接指定 Bearer token（优先于 `JWT_SECRET`）；二者都空则匿名请求 |
| `TENANT_ID` | `default` | 签 JWT 时写入的 `tenant_id` |
| `OUT_DIR` | `./p5-baseline-out` | 输出目录 |
| `SAMPLES` | `1` | 采样次数 |
| `INTERVAL_SEC` | `3600` | 采样间隔秒（最后一次采样后不 sleep） |
| `CURL_TIMEOUT` | `10` | 单次 curl 超时秒 |

### 4.2 命令示例

先短跑验证（3 次、间隔 5 秒）：

```bash
CP_BASE=http://127.0.0.1:8080 \
DS_BASE=http://127.0.0.1:18082 \
SAMPLES=3 INTERVAL_SEC=5 \
OUT_DIR=/tmp/p5-baseline-out \
bash deploy/scripts/p5-device-baseline-snapshot.sh
```

7 天定时采样（每小时 1 次，共 168 次；可放 cron/systemd timer/CI 定时任务）：

```bash
CP_BASE=https://staging.example.internal \
DS_BASE=https://staging.example.internal:18082 \
JWT_SECRET="$OPSMESH_JWT_SECRET" TENANT_ID=default \
OUT_DIR=/var/lib/opsmesh/p5-baseline \
SAMPLES=168 INTERVAL_SEC=3600 \
bash deploy/scripts/p5-device-baseline-snapshot.sh
```

只抓一轮（由外部 cron 每小时调用）：

```bash
CP_BASE=... TOKEN=... SAMPLES=1 OUT_DIR=/var/lib/opsmesh/p5-baseline \
bash deploy/scripts/p5-device-baseline-snapshot.sh
```

### 4.3 输出

- `OUT_DIR/p5-baseline.csv`（首行表头，之后每次采样一行）：

```
timestamp_utc,cp_http_status,devices_count,devices_http_status,devices_latency_ms,ds_http_status,cp_5xx_count,cp_429_count,cp_leader,cp_stale_task,cp_batch_count
```

- `OUT_DIR/metrics/cp-<utc>-<n>.prom`：控制面 `/metrics` 原文。
- `OUT_DIR/metrics/ds-<utc>-<n>.prom`：device-svc `/metrics` 原文（仅 `DS_BASE` 非空且状态非 000/404）。
- `OUT_DIR/metrics/devices-<utc>-<n>.json`：`GET /api/v1/devices` 响应体。

### 4.4 列语义与指标名核对

指标名已按 `git grep -nE 'opsmesh_' internal/metrics` 核对（截至 `main@e14050f9`）：

| CSV 列 | 解析来源 | 说明 |
|---|---|---|
| `cp_http_status` | `CP_BASE/metrics` HTTP 状态 | 非 200 时右侧指标列留空 |
| `devices_http_status` | `GET /api/v1/devices` HTTP 状态 | 无 token 可能 401/403 |
| `devices_latency_ms` | curl `%{time_total}` × 1000 | 单次请求耗时 |
| `ds_http_status` | `DS_BASE/metrics` HTTP 状态 | 未配置 `DS_BASE` 时留空 |
| `cp_5xx_count` | `sum(opsmesh_http_requests_total{status=~"5xx"})` | 计数器累计值（跨采样看增量） |
| `cp_429_count` | `sum(opsmesh_http_requests_total{status="429"})` | 计数器累计值 |
| `cp_leader` | `opsmesh_leader_status` | -1 未知 / 0 follower / 1 leader |
| `cp_stale_task` | `opsmesh_tasks_total{status="stale"}`（若存在） | **当前注册表无该序列，留空**；`opsmesh_task_reclaimed_total` / `opsmesh_task_deadletter_size` 语义不等价，不代填 |
| `cp_batch_count` | `opsmesh_batch_total` / `opsmesh_batches_total` / `opsmesh_batches`（若存在） | **当前注册表无 batch 计数序列，留空**；需从 task 侧看板/DB 补 |

> 5xx 率与 p99 由 `.prom` 原文事后聚合（脚本不制造比率）；7 日归档时把 CSV 与 `.prom` 节选一并提交。
> 未解析到的值保持空字符串，**不写 0 伪造**。

### 4.5 本地桩验证（仅验证采集链路，不作为 P5 证据）

可在本地用极简 HTTP 桩验证脚本输出（桩只返回固定 metrics 文本和空设备列表，不代表任何真实环境数据）：

```bash
python3 - <<'PY'
import http.server
BODY = b'''# TYPE opsmesh_leader_status gauge
opsmesh_leader_status 1
opsmesh_http_requests_total{method="GET",path="/api/v1/devices",status="200"} 7
opsmesh_http_requests_total{method="GET",path="/api/v1/devices",status="503"} 2
opsmesh_http_requests_total{method="GET",path="/api/v1/devices",status="429"} 1
'''
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/metrics":
            self.send_response(200); self.send_header("Content-Type", "text/plain"); self.end_headers(); self.wfile.write(BODY)
        elif self.path.startswith("/api/v1/devices"):
            self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers(); self.wfile.write(b'{"devices":[]}')
        else:
            self.send_response(404); self.end_headers()
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 18099), H).serve_forever()
PY
# 另一个终端：
CP_BASE=http://127.0.0.1:18099 SAMPLES=2 INTERVAL_SEC=1 OUT_DIR=/tmp/p5-stub \
  bash deploy/scripts/p5-device-baseline-snapshot.sh
cat /tmp/p5-stub/p5-baseline.csv
```

## 5. 影子读对账

### 5.1 定义

在 device 域整域代理开启、按 **segment/租户** 选定约 **50%** 批次后，对**同一批 segment/租户**同时读取两侧：

- **旧侧**：controlplane 本地实现（`GET /api/v1/devices` 及本地详情/子资源）；
- **新侧**：device-svc 读面（经控制面代理前缀 `GET /api/v1/device-svc/devices` 等，或直连 device-svc 同路径并带相同租户身份）。

比较内容：
1. **列表**：条数、`deviceID` 集合、字段键集合（D-1 字段契约：`deviceID/segment/state/managed/...`）；
2. **详情**：`device.deviceID` 身份键与字段键集合（D-2 字段契约）；
3. **provision**：provision 结果/状态字段；
4. **metrics**：`GET .../{id}/metrics` 有无数据语义（无数据 404 文案一致，TD-60 D-8）；
5. **系统页 `/system`**：200 或 404 `no system inventory yet`（D-3 文案一致）。

判定：**同一批 segment/租户、同一时间窗内，列表/详情条数与字段键一致；出现任意 D-1/D-2 字段不一致或条数差，即命中回退判据（runbook §4）**。

### 5.2 操作步骤（需 staging 就绪后执行）

1. **前置确认**：staging 控制面 `OPSMESH_SERVICE_PROXY` 不含 `device`；`DEVICE_SVC_URL` 指向可达 device-svc；`GET /api/v1/admin/service-routing` 中 device 域 `status=ok`/`forwarded=true`；`TestTD60D1/D2/D3` 与 device 冒烟已绿。
2. **选批**：由 device owner 与观察员确定 50% segment/租户清单（`BATCH_SEGMENTS` / `BATCH_TENANTS`），记录在案。
3. **身份**：为同一租户准备相同权限的 JWT/会话（两侧必须同租户；注意旧路径与新前缀的鉴权头一致）。
4. **逐批采样**（建议每批至少 2 个时间点，覆盖业务高峰）：
   ```bash
   TOKEN=<tenant-token>
   # 旧侧
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/devices" -o old-list.json
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/devices/dev-1" -o old-detail.json
   # 新侧（经代理）
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/device-svc/devices" -o new-list.json
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/device-svc/devices/dev-1" -o new-detail.json
   # 子资源（provision/metrics/system）按同 id 对读
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/devices/dev-1/metrics" -o old-metrics.json
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/device-svc/devices/dev-1/metrics" -o new-metrics.json
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/devices/dev-1/system" -o old-system.json
   curl -sS -H "Authorization: Bearer $TOKEN" "$CP_BASE/api/v1/device-svc/devices/dev-1/system" -o new-system.json
   ```
5. **字段键比对**：对每份 JSON 取条数与键集合（脚本化建议用 jq/python；仓库暂不引入新依赖），按 5.3 表记录差异，不手工改写结果。
6. **结果归档**：与 P5 证据同放 `docs/projects/evidence/p5-shadow-read-<日期>/`（原始 JSON、比对输出、差异表、执行人/时间/租户清单）。
7. **结论**：差异 0 且覆盖选定 50% 批次 → 记录「影子读对账通过（附证据）」；任一字段/条数差 → 记录差异、暂停切流并按 runbook §4 回退判据处理。

### 5.3 差异表模板

| # | 批次/租户 | segment | 端点 | 旧侧条数/状态 | 新侧条数/状态 | 旧侧字段键 | 新侧字段键 | 缺失/多余键 | provision/metrics/system 差异 | 结论 | 证据文件 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 |  |  | `GET /api/v1/devices` |  |  |  |  |  |  |  |  |
| 2 |  |  | `GET /api/v1/devices/{id}` |  |  |  |  |  |  |  |  |
| 3 |  |  | `GET .../{id}/metrics` |  |  |  |  |  |  |  |  |
| 4 |  |  | `GET .../{id}/system` |  |  |  |  |  |  |  |  |

差异汇总（必填）：条数不一致数 = ____；字段键不一致数 = ____；处理结论 = ____；执行人/日期 = ____。

### 5.4 本地为何无法产真实对账

本地没有 staging 双轨数据与 50% segment/租户切流批次；memory/本地桩只能验证脚本链路（见 §4.5），无法替代真环境的旧/新两侧数据比对。**在 staging 就绪前，本对账保持「未执行」，不得填造差异表。**
