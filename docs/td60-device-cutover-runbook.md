# TD-60 device 域切流运维 Runbook（双轨前缀代理 + 停用列表开关 + federation 委派）

> **适用范围**：按 `docs/projects/TD-60-cutover-schedule.md` §3 P9 与 `docs/td60-cutover-decisions.md`
> 执行「controlplane 本地 device 实现 → device-svc」收敛。**device 域没有名册/搬号 job/增量开关**：
> 切流形态是「**双轨前缀代理**」——`/api/v1/device-svc/*` 经 svcproxy `DeviceExtras` 规则转发
> device-svc 的 `/api/v1/*`（与本地 `/api/v1/devices` 等旧路径并存）；由停用列表
> `OPSMESH_SERVICE_PROXY` 控制启用/停用。50% 批次（排期 12-29）由入口按 segment/租户分流到
> 新前缀，本 runbook 给出机制面、验收抽验与回退步骤。
> 权威依据：`internal/controlplane/svcproxy/proxy.go`（`DeviceExtras` / `ParseDisabledProxyDomains`）、
> `internal/controlplane/server_lifecycle.go`（DeviceExtras 路由注册：`disabled[Domain]` 则不注册）、
> `deploy/scripts/smoke-device-cutover.sh`（真进程冒烟 PASS=30）、`deploy/scripts/smoke-device-rollback.sh`（回退演练 PASS=6）。
> **任何一步异常先回退再排查**，不带着半切状态过夜。

---

## 0. 前置检查（每次执行前 5 分钟）

```bash
# ① 双轨代理面通（端点在；需要租户凭证/网关头，未带时 403/401 也算在）
curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' \
  http://<控制面>/api/v1/device-svc/devices          # 期望 200（或 401/403=端点在）

# ② device-svc 健康
curl -s -o /dev/null -w '%{http_code}' http://<device-svc>/health   # 期望 200

# ③ 转发拓扑可见性（区分停用/自环/不可达/ok）
curl -s -H 'Authorization: Bearer <admin>' http://<控制面>/api/v1/admin/service-routing

# ④ 一致性门禁 + device 契约/冒烟（本地可重跑，先于切流）
python scripts/td60-consistency.py --baseline scripts/td60-consistency-baseline.json --json  # p0==0
bash deploy/scripts/smoke-device-cutover.sh      # PASS=30 FAIL=0
bash deploy/scripts/smoke-device-rollback.sh     # PASS=6  FAIL=0（含回退计时）
```

**准入判据**：① 端点可达 ② device-svc 健康 ③ `service-routing` 中 device 域非 disabled/self-loop/unreachable
④ 门禁 p0=0、device 冒烟 30/30、回退演练通过。任何一条不符 → 停，先修再排期。

**前置功能项（S5 / P9，2026-12-23 已闭合）**：
- D-1/D-2/D-3 字段契约：`TestTD60D1_DeviceListFieldContract` / `TestTD60D2_DeviceDetailFieldContract` /
  `TestTD60D3_DeviceSystemEndpoint`（`services/device-svc/internal/http/gateway_td60_device_test.go`）+ smoke §4 断言绿。
- federation 下沉：device-svc 入站 `POST /api/v1/federation/forward/device-op`（`internal/http/federation.go`：
  `pkg/auth` HMAC 验签 / nonce 防重放 / per-peer ops；执行 retire/provision/metrics/system/netsec；
  `cmdb-discover` 显式 501）；controlplane 侧 `DEVICE_SVC_FEDERATION_DELEGATE=true` + `DEVICE_SVC_URL` 时把入站
  peer 设备操作委派 device-svc（默认本地，行为不变）。
- device 冒烟脚本入库：`deploy/scripts/smoke-device-cutover.sh`。

---

## 1. 开关与配置语义

| 项 | 环境变量 / Flag | 默认 | 含义 |
|---|---|---|---|
| **代理停用列表** | `OPSMESH_SERVICE_PROXY`（svcproxy.EnvKey） | 空（全启用） | `all`/空=全启用；`off`/`none`=全停用；或逗号分隔域清单（如 `device`、`auth,task`）。**含 `device` = 停用 device 域全部 DeviceExtras 代理**（`/api/v1/device-svc/*` 不再注册路由→404，请求回落本地 `controlplane` 实现） |
| **后端地址** | `DEVICE_SVC_URL` | `http://127.0.0.1:8081` | 代理目标的 device-svc 地址（`/api/v1/device-svc/devices` → `DEVICE_SVC_URL/api/v1/devices`） |
| **权限分级**（`DeviceExtras.PermRules`） | — | — | GET `device:read`；DELETE `device:delete`；POST …/provision `provision:execute`；cmdb GET `cmdb:read`/写 `cmdb:write`；discovery GET `network:read`/写 `network:write`；netsec `network:write`；provision/auto `provision:execute` |
| **代理身份注入** | — | — | 代理层先 `requireTenantContext` + `requireProd(perm)`；剥离客户端 `X-Tenant-ID/X-User-Id/X-User-Roles` 后以已校验身份重注入（下游 device-svc 网关按 `X-Tenant-ID`/JWT 过滤租户） |
| **联邦委派**（可选） | `DEVICE_SVC_FEDERATION_DELEGATE` | 未设（false） | `true` 且 `DEVICE_SVC_URL` 非空时，controlplane 的入站 peer 设备操作转交 device-svc（同全局联邦密钥签名）；不设则本地执行（切流前行为） |
| **device-svc 联邦入站配置** | `DEVICE_SVC_FEDERATION_SECRET` / `DEVICE_SVC_FEDERATION_PEER_SECRETS` / `_MAX_SKEW_SECONDS` / `_NONCE_TTL_SECONDS` | 空（fail-closed 403） | 与 controlplane `FederationSecret` 相同；peer 密钥格式同 `--federation-peer-secrets` |

**判别基准**：
- 判据读 env 在**启动期**（停用列表决定 DeviceExtras 是否注册路由、`DEVICE_SVC_FEDERATION_DELEGATE` 每请求读取但
  `DEVICE_SVC_URL` 是启动期配置）→ 切/回退都要**重启控制面**（实测 ≤25s，见 §3）。
- 停用域后 `/api/v1/device-svc/*` 不注册 → 落到 `/` handler → 非 `/` 路径 **404**（`handleDashboard` 行为）；
  本地 `/api/v1/devices` 等由 controlplane 既有实现继续服务。
- 本域**无名册、无搬号、无重登**（设备数据由两侧各自 store 承载；切流只切入口路径）。

---

## 2. 单次切流（双轨 → 50% → 100%，按排期执行）

### 2.0 50% 分流的 Istio 虚拟服务（2026-12-29 device 50/50 用）

排期 12-29 的 50% 切流由入口网关按权重分流（机制见 `docs/td60-cutover-plan.md:958`，device-svc 与
controlplane **共享同一 MySQL 库**，读写两侧数据一致，无需搬数据）：

> ⛔ **2027-01-02 实测复核：上面这句前提不成立，本节虚拟服务在 owner 拍板前不得下发**
> （证据与方案见 `docs/devices-schema-incompat-decision-2027-01-02.md`）：
> - **compose**：controlplane 是 `opsmesh` 库、device-svc 是独立库 `opsmesh_device`（`deploy/docker/docker-compose.prod.yml:437/668`）→ 两侧设备数据各存一份，权重分流会按落点返回不同清单（split brain）；
> - **Helm**：device-svc 复用控制面 Secret `mysql-dsn`（同库 `opsmesh`），但两侧 `devices`/`agents`/`ci_items` 表结构不兼容——实测 `CREATE TABLE IF NOT EXISTS` 对已有 controlplane 表静默 no-op，device-svc 查询/写入报 `ERROR 1054 Unknown column 'id'`（`ci_items` 为 `attributes`）；且 Helm 默认 `services.device_svc.storeType: "memory"`（不落库）；
> - 本文件 `:65`「设备数据由两侧各自 store 承载」与本段原「共享同一库」互斥，以 `:65` 与实测为准；
> - 待 owner 就数据面归属拍板（方案 A 同库 schema 适配 / B 独立库+一次性导入+按租户段切换 / C 重定义切流范围）后再改本节并重排窗口。
>
> 以下为原排期样例（保留作参考，不可直接下发）：

```yaml
# device 路径：50/50（docs/td60-cutover-plan.md §device 路径）
- match:
    - uri: { prefix: /api/v1/devices/ }
    - uri: { prefix: /api/v1/agents }
  route:
    - destination: { host: opsmesh-device-svc, port: { number: 8101 } }
      weight: 50
    - destination: { host: opsmesh-controlplane, port: { number: 8080 } }
      weight: 50
```

> 该虚拟服务由运维在 Istio 下发（非本仓文件）；runbook 只提供样例与验收步骤。
> 观察窗结束后按 `docs/td60-cutover-plan.md` 的 100% 版本把 weight 调整为 100/0。

### 2.1 预热（切换前 ≥3 个工作日）
确认新前缀全部可达（带合法凭证）：`/api/v1/device-svc/devices`、`/agents`、`/cmdb`、`/discovery`、
`/provision/auto`、`/netsec`；device-svc 直连网关同样可达（网关直连由 agent 自举使用，不经代理：
`/install.sh`、`/api/v1/provision/register`）。

### 2.2 切换（确认代理启用）
```bash
# 控制面 env：停用列表不含 device（空或其它域）；后端指向 device-svc
OPSMESH_JWT_SECRET=*** OPSMESH_HTTP_TLS=off \
DEVICE_SVC_URL=http://device-svc:8081 OPSMESH_SERVICE_PROXY="" \
DEVICE_SVC_FEDERATION_DELEGATE=true \   # 仅当 device-svc 已配 DEVICE_SVC_FEDERATION_SECRET 时开
  opsmesh --mode=controlplane --http-port 8080 --grpc-port 9090 --metrics-port 9091 \
    --store mysql --mysql-dsn ... --session-store redis://redis:6379
```
`DEVICE_SVC_FEDERATION_DELEGATE=true` 时 device-svc 需设置 `DEVICE_SVC_FEDERATION_SECRET=<controlplane federation secret>`
（同全局联邦密钥；不设则 device-svc 联邦入站 403，peer 设备操作会 502）。

### 2.3 生效与抽验（切换后 30s 内）

| 抽验 | 期望 |
|---|---|
| 控制面 GET `/api/v1/device-svc/devices`（带 JWT/租户头） | **200**（经代理落到 device-svc；列表项含 D-1 契约键 `deviceID/segment/state/managed/...`） |
| 控制面 GET `/api/v1/device-svc/devices/{id}` | **200**（`device.deviceID` 为身份键，D-2 契约） |
| 控制面 GET `/api/v1/device-svc/devices/{id}/system` | 200 或 404 `no system inventory yet`（D-3；与本地逐字一致） |
| 控制面 DELETE `/api/v1/device-svc/devices/{id}`（需 `device:delete`） | **200** `status=retired`（权限分级生效） |
| 控制面 POST `/api/v1/device-svc/devices/{id}/provision`（需 `provision:execute`） | 201/200（权限分级生效） |
| 控制面 GET `/api/v1/device-svc/netsec/ips/status` | 200 或 503（netsec 下沉；未注入 TaskDispatcher 时 503，与本地同哲学） |
| 控制面 GET `/api/v1/devices`（本地旧路径） | **200**（双轨并存期旧路径仍由本地服务） |
| `GET /api/v1/admin/service-routing` | device 域 `status=ok`、`forwarded=true` |
| 联邦 smoke（可选） | 若 `DEVICE_SVC_FEDERATION_DELEGATE=true`：peer 设备操作经 device-svc 执行（见 `services/device-svc/internal/http/federation_test.go` / `controlplane/federation_device_delegate_test.go`） |

### 2.4 50% / 100% 批次（排期 12-29 / 01-04）
- 按排期用 **segment/租户** 维度把入口流量逐步切到新前缀 `/api/v1/device-svc/*`；`OPSMESH_SERVICE_PROXY` 保持不含 `device`。
- 每批观察（每小时）：
  - `/api/v1/device-svc/*` 5xx 率、404/403 突增；
  - device-svc `/health`、`/metrics`；`service-routing` device 域 `status`；
  - 影子读对账：同一批 segment 下 旧/新 两侧列表与详情字段/条数一致性（D-1/D-2 字段契约、provision/metrics/系统页）。
- 触发任一回退判据（§4）立即回退。

---

## 3. 回退（P4 判据）

**操作（唯一动作：停用 device 域代理 + 重启控制面）**：

```bash
# 把 device 加入停用列表（多域时逗号分隔，如 auth,task,device）
OPSMESH_JWT_SECRET=*** OPSMESH_HTTP_TLS=off \
DEVICE_SVC_URL=http://device-svc:8081 OPSMESH_SERVICE_PROXY="device" \
  opsmesh --mode=controlplane ...
# 可选：同时关闭联邦委派 DEVICE_SVC_FEDERATION_DELEGATE=false（或删掉），让 peer 设备操作回本地执行
```

**判据（重启后立即执行）**：
- 控制面 GET `/api/v1/device-svc/devices` → **404**（DeviceExtras 不再注册，不再转发）；
- 控制面 GET `/api/v1/devices` → **200**（本地实现正常）；
- `GET /api/v1/admin/service-routing` device 域 `status=disabled`。

**实测记录（2026-12-23，`deploy/scripts/smoke-device-rollback.sh`，PASS=6 FAIL=0）**：
- 代理启用：`/api/v1/device-svc/devices` → 200（经 device-svc）
- 回退后：前缀 404、本地 `/api/v1/devices` 200、**回退耗时 22.4s（≤5min 门槛；含控制面重启+就绪+抽验）**。

**回退语义边界**：
- 回退只切回入口路径（停用代理），**不回滚 device-svc 中已写入的数据**；双轨期两侧数据以切流前对账/影子读为准。
- 停用列表只影响 `DeviceExtras` 代理前缀；agent 自举直连 device-svc（`/install.sh`、`/api/v1/provision/register`）不经代理，不受此开关影响。
- 恢复切流 = 从 `OPSMESH_SERVICE_PROXY` 移除 `device` 并重启（同一操作可逆）。

---

## 4. 回退判据（观察窗内任一命中即停批回退）

| 判据 | 阈值 |
|---|---|
| `/api/v1/device-svc/*` 5xx 率 | > 基线 **+0.5 个百分点** 或绝对值持续 >5 分钟 |
| device-svc 不可达 | 任意时长（代理层 503 `service unreachable`） |
| alias 4xx/403 突增（权限/租户语义错位） | 较切换前基线显著上升（≥ 每 5 分钟 10 次） |
| 影子读对账差异 | 出现任意一次 D-1/D-2 字段不一致或条数差 |
| 系统页 `/system` 404 文案/路径回归 | 出现即回退 |

---

## 5. 切换记录（每次必填）

```text
切换单 YYYY-MM-DD（阶段：50% / 100%）
  开关状态：OPSMESH_SERVICE_PROXY=()  DEVICE_SVC_URL=()  DEVICE_SVC_FEDERATION_DELEGATE=()
  device-svc 配置：store=()  JWT_SECRET 设置=()  FEDERATION_SECRET 设置=()
  前驱状态：预热完成日期 / 通知发送日期 / 一致性门禁 p0=() / 冒烟 PASS=() / 回退演练耗时=()
  执行：重启次数 / alias 抽验结果（§2.3 表逐条时间戳）
  观察窗：起止 / 每小时指标摘要 / 影子读对账
  结论：继续 / 回退（原因 + 回退耗时）
```

---

## 6. S5 device Go/No-Go 检查单（2026-12-28，本地材料 2026-12-23 已齐）

| 判据 | 本地证据（2026-12-23） | 状态 |
|---|---|---|
| P1 一致性门禁 | `td60-consistency.py --baseline` → `p0=0`（`known` 中 D-1/D-2 已标 fixed） | ✅ |
| P2 零新增 P0 + D-1/D-2/D-3 闭合 | `TestTD60D1/D2/D3`（`gateway_td60_device_test.go`）+ `smoke-device-cutover.sh` §4 断言 PASS | ✅（本地；待域 owner 签字） |
| P3 冒烟 | `smoke-device-cutover.sh` **PASS=30 FAIL=0**（含 JWT 租户闸门、401 裸头守卫、字段契约、退役 status=retired） | ✅（memory 形态；真栈口径由 staging 复核） |
| P4 回退演练 | `smoke-device-rollback.sh` **PASS=6 FAIL=0，22.4s**（≤5min） | ✅ |
| P9 federation 下沉 | device-svc 入站端点 + controlplane 委派开关 + 双端单测（`federation_test.go` / `federation_device_delegate_test.go`） | ✅（本地） |
| 待 staging/owner | S5 Go/No-Go 签字、12-29 50% 切流窗口、staging 观察窗与影子读对账 | ⏳ 外部 |

### 6.1 2026-12-25 本地预演复跑（签字前复核）

> 在 `main@e73220ee` 上按上表逐条重跑，确认本地证据可复现；不替代 12-28 owner/域 owner 签字与 staging 复核。

| 项 | 2026-12-25 实测结果 |
|---|---|
| TD-60 一致性门禁 | `td60-consistency.py --baseline scripts/td60-consistency-baseline.json` → `domains=3 surfaces=102 p0=0 p1=0 p2=0`（suppressed 20 known） |
| 设备契约测试 | `go test ./services/device-svc/... -run 'TestTD60D[123]' -count=1 -v` → 3/3 PASS（TestTD60D1_DeviceListFieldContract / TestTD60D2_DeviceDetailFieldContract / TestTD60D3_DeviceSystemEndpoint，4 子用例） |
| device 切流冒烟 | `smoke-device-cutover.sh` → **PASS=30 FAIL=0** |
| device 回退演练 | `smoke-device-rollback.sh` → **PASS=6 FAIL=0，ROLLBACK_MS=19668（19.668s ≤ 5min）** |
| 环境收尾 | 端口 19700/19701/19780/19781/19782 无残留监听；仓库无新增改动 |

- **2026-12-26 复跑（main@e0a5601e）**：`td60-consistency` p0=0；`TestTD60D1/D2/D3` 3/3 PASS；`smoke-device-cutover.sh` PASS=30 FAIL=0；`smoke-device-rollback.sh` PASS=6 FAIL=0，ROLLBACK_MS=20281（20.281s）；端口 19700/19701/19780/19781/19782 无残留监听，仓库无改动。
- **2026-12-27 复跑（main@6bbeeb29，12-28 签字前复核）**：`td60-consistency` → `domains=3 surfaces=102 p0=0 p1=0 p2=0`（RC=0，suppressed 19 known，1 stale baseline warning）；`TestTD60D1/D2/D3` 3/3 PASS（4 子用例）；`smoke-device-cutover.sh` PASS=30 FAIL=0；`smoke-device-rollback.sh` PASS=6 FAIL=0，ROLLBACK_MS=20340（20.340s）；端口 19700/19701/19780/19781/19782 无残留监听。
- **2026-12-28 复跑（main@34323de0，S5 当日复核）**：`td60-consistency` → `domains=3 surfaces=102 p0=0 p1=0 p2=0`（suppressed 19 known）；`TestTD60D1/D2/D3` 3/3 PASS（4 子用例）；`smoke-device-cutover.sh` PASS=30 FAIL=0；`smoke-device-rollback.sh` PASS=6 FAIL=0，ROLLBACK_MS=20299（20.299s）；端口 19700/19701/19780/19781/19782 无残留监听，仓库无改动。
- **2026-12-29 真栈复跑（main@90109b79，MySQL 8 + Redis 7）**：`smoke-device-realstack.sh` **PASS=39 FAIL=0，耗时 135s**（脚本入库 `deploy/scripts/smoke-device-realstack.sh`）：MySQL 8 容器（13307）+ Redis 7 容器（16380，占位）+ device-svc `DEVICE_SVC_STORE_TYPE=sql`（日志「MySQL store 已启用」）→ 机制面/租户闸门/D-1/D-2/D-3/退役全断言 + MySQL devices 表落地行 + **重启 device-svc 后列表/详情仍可读到 dev-smoke-persist**（真持久化）；端口 13307/16380/19720/19721 无残留监听，容器与进程已清理。

---

## 7. 已知边界（不在 S5 判据内，避免误读）

- device federation：“下沉”实现为 **device-svc 入站 peer 执行端点 + controlplane 委派开关**；`cmdb-discover` 在 device-svc
  显式 501（CMDB 采集器仍属 controlplane）；本地用户发起的联邦转发入口仍在 controlplane（无 `/api/v1/device-svc/federation`
  svcproxy 规则）。
- 双轨期内本地 `/api/v1/devices` 与代理前缀并存；`OPSMESH_SERVICE_PROXY` 停用只切前缀，不改变旧路径。
- D-7（DELETE 响应缺 deviceID）/D-8（metrics 无数据语义）等 field-level 差异登记在 baseline `documented_not_statically_compared`，
  不在 S5 判据；`smoke-device-cutover.sh` 已按 D-8 对齐 404 语义。

---

*本 runbook 2026-12-23 由 kilo 线编写（S5 device Go/No-Go 收口）；机制/开关/路由注册以 `svcproxy/proxy.go`、
`server_lifecycle.go` 与 `smoke-device-cutover.sh` / `smoke-device-rollback.sh` 实测为准。*
