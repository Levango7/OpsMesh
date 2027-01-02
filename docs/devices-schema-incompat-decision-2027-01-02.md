# device 域切流数据面决策材料：两侧 `devices` 表 schema 不兼容（2027-01-02）

- 性质：**只读分析 + 决策材料**，不改任何代码、部署模板、runbook 或排期（owner 拍板后再施工）。
- 基线：`main = 46d815f4`（#398 已合）。
- 来源：`docs/projects/s5-device-go-no-go-record-2026-12-28.md` §五（2026-12-29 影子读演练发现「两侧 `devices` 表 schema 不兼容（需 schema 适配或确认独立库方案）」）；`docs/td60-device-cutover-runbook.md` §1/§2.0；`docs/td60-cutover-plan.md` §2/§4。
- 认领线：opencode（owner 2027-01-02 同意做本材料）。

## 一、结论先行

1. **controlplane 与 device-svc 的 `devices` 表结构不兼容**（主键、名称、状态、时间等列名与语义全不同），**不能在同一 MySQL 库内共存**；同名的 `agents`、`ci_items` 表同样不兼容（见 §二）。
2. 仓库里「device-svc 与 controlplane 共享同一 MySQL 库、读写数据一致、可 50/50 权重分流」的表述**与两种部署形态的实际配置都对不上**：
   - **compose 生产形态**（`deploy/docker/docker-compose.prod.yml:437` / `:668`）：controlplane → `opsmesh`，device-svc → `opsmesh_device`（独立库）。→ 两侧设备数据**各存一份**，不是同一份。
   - **Helm 形态**（`deploy/helm/opsmesh/templates/microservices.yaml:88-93` + `templates/secret.yaml:84` + `values.yaml:246`）：device-svc 复用控制面 Secret `mysql-dsn`，库名 `opsmesh`（**同库同凭据**）→ device-svc 启动 `CREATE TABLE IF NOT EXISTS devices (...)`（`services/device-svc/internal/store/migration.go:20-31`）对已存在的 controlplane `devices` 表**静默 no-op**，随后 `SELECT id, tenant_id, name, ... FROM devices`（`services/device-svc/internal/store/mysql.go:153` / `:180`）因列不存在直接报错。
   - **Helm 默认** `services.device_svc.storeType: "memory"`（`deploy/helm/opsmesh/values.yaml:374`）：不落库，重启即丢。
3. **12-29 影子读演练（kind）能跑通，恰恰是因为两侧用了独立库、各写一份种子数据**（演练 README 原文：「两侧**未共用同一个库**，因为两张 `devices` 表结构不兼容……种子数据（同源语义、两侧各写一份）」）。演练 PASS 证明的是 D-1/D-2/D-3 **字段键契约一致**，**不证明数据一致**；演练本身也声明「不是 50% 批次正式影子读」。
4. 因此在现行实现下，`runbook §2.0` 的 **50/50 权重分流（Istio 虚拟服务）不可用**：
   - 独立库形态：同一设备在两侧各存一份 → 50% 分流下同一租户的列表/详情按请求落点返回不同数据（split brain）；device-svc 侧新建/退役的设备 controlplane 侧看不到，反之亦然。
   - 同库形态（Helm）：device-svc 直接读写 controlplane 的 `devices` 表 → 列不匹配，查询/写入即失败。
   → **必须先拍「数据面归属」，再谈切流窗口与 50% 分流。**

## 二、现状证据（main=46d815f4）

### 2.1 两张 `devices` 表逐列对比

| 语义 | controlplane `opsmesh.devices` | device-svc `opsmesh_device.devices` |
|---|---|---|
| 主键 | `device_id` VARCHAR(64) PK（`internal/store/sqlstore/migrations/001_initial.sql:30`） | `id` VARCHAR(64) PK（`services/device-svc/internal/store/schema.sql:4`） |
| 租户 | `tenant_id` VARCHAR(64)（`:32`） | `tenant_id` VARCHAR(64) NOT NULL（`schema.sql:5`） |
| 名称 | `hostname` VARCHAR(255)（`017_g3_devices_hostname_os_arch.sql:16`） | `name` VARCHAR(256) NOT NULL（`schema.sql:6`） |
| 状态 | `state` VARCHAR(16)（`001_initial.sql:35`） | `status` VARCHAR(32) DEFAULT 'online'（`schema.sql:11`） |
| 任务态 | `task_state` VARCHAR(16)（`:36`） | — |
| 执行结果 | `last_result` VARCHAR(16) / `last_result_at` DATETIME（`:38-39`） | — |
| 心跳 | （无；离线判定靠 `agents.last_seen`） | `lastHeartbeat` TIMESTAMP NULL（`schema.sql:17`） |
| 标签/分组 | — | `tags` JSON / `labels` JSON / `group` VARCHAR(128)（`schema.sql:13-15`） |
| MAC | — | `mac` VARCHAR(64) DEFAULT ''（`schema.sql:8`） |
| 环境 | `environment` VARCHAR(64) DEFAULT ''（`041_devices_environment.sql:20`） | — |
| 段 | `segment` VARCHAR(64)（`001_initial.sql:31`） | — |
| 托管 | `managed` BOOLEAN DEFAULT 0（`:37`） | — |
| 退役 | `retired` BOOLEAN DEFAULT 0（`:40`） | `retired` TINYINT(1) NOT NULL DEFAULT 0（`schema.sql:16`） |
| 创建/更新时间 | — | `created_at` / `updated_at` TIMESTAMP（`schema.sql:18-19`） |
| 索引 | `idx_devices_tenant_retired_segment`（`033_hot_path_indexes.sql:16`） | `idx_devices_tenant/status/agent/group`（`schema.sql:20-23`） |

两边真正同名同义的列只有 6 个：`tenant_id`、`ip`、`os`、`arch`、`agent_id`、`retired`。

### 2.2 同名表 `agents` / `ci_items` 同样不兼容

- `agents`：controlplane 为 `agent_id/hostname/segment/tenant_id/addr/grpc_port/metrics_port/status/load/last_seen`（`001_initial.sql:15-26`）；device-svc 为 `id/tenant_id/device_id/hostname/version/status/load_count/os/arch/addr/grpc_port/metrics_port/lastHeartbeat/created_at/updated_at`（`schema.sql:26-44`）。
- `ci_items`：controlplane 有 `attrs` / `approval_status`（`001_initial.sql:160-174`）；device-svc 为 `attributes` / `source VARCHAR(128)`（`schema.sql:46-62`）。

### 2.3 两种部署形态的 DSN 拓扑

| 形态 | controlplane | device-svc | 结果 |
|---|---|---|---|
| compose（`docker-compose.prod.yml`） | `.../opsmesh`（`:437`） | `.../opsmesh_device`（`:668`） | 独立库 → 设备数据各存一份 |
| Helm（`microservices.yaml:84-93`） | Secret `mysql-dsn`（库=`mysql.database`=`opsmesh`，`values.yaml:246`） | 同一 `mysql-dsn`（同库同凭据） | 同库但 schema 冲突：`migrate()` 的 `CREATE TABLE IF NOT EXISTS` 对已有 controlplane `devices` 表 no-op（`migration.go:20-31`），随后 `SELECT id, tenant_id, name, ...`（`mysql.go:153/180`）Unknown column |
| Helm 默认 | 同上 | `storeType: "memory"`（`values.yaml:374`） | 不落库，重启即丢；数据面分裂 |

### 2.4 影子读演练事实（12-29 kind）

- 演练 README（kilo 工作区 `docs/projects/evidence/device-shadow-read-2026-12-29/README.md`，**未提交到 main**）：「存储：controlplane 使用库 `opsmesh`；device-svc 使用库 `opsmesh_device`。两侧**未共用同一个库**，因为两张 `devices` 表结构不兼容……」「种子数据（同源语义、两侧各写一份）」。
- 结果：列表/详情/404 文案/provision 键集合一致（`shadow-read-diff.csv` 5 行 PASS）；值差异（agentID/taskState/managed/lastResultAt）来自「两侧各写一份」的数据来源差异。
- 该演练**只证明字段键契约一致**，结论自述「不是 50% 批次正式影子读」。

### 2.5 与文档表述的冲突

| 文档 | 原表述 | 与事实 |
|---|---|---|
| `docs/td60-device-cutover-runbook.md:73-74` | 「device-svc 与 controlplane **共享同一 MySQL 库**，读写两侧数据一致，无需搬数据」 | compose 是独立库；Helm 同库但 schema 冲突 |
| `docs/td60-cutover-plan.md:178` / `:206` / `:1419` / `:1564` | 「device-svc 和 controlplane 共享同一 MySQL opsmesh 库，数据一致」「R2 数据不一致……已实现」 | 同上；「已实现」不成立 |
| `docs/td60-device-cutover-runbook.md:65` | 「本域无名册、无搬号、无重登（设备数据由两侧各自 store 承载；切流只切入口路径）」 | 与同文件 `:73-74`「共享同一库、数据一致」**自相矛盾**（两处口径互斥） |

## 三、方案对比

### 方案 A｜同库 + schema 适配（device-svc 读写 controlplane 的 `devices` 表）

- 让 device-svc 的 sql store 以控制面 `devices` 表为准：列名映射层（`id↔device_id`、`name↔hostname`、`status↔state`、心跳/结果列等）或统一表结构（加列/改列的一次迁移）。
- 需要处理语义缺口：device-svc 独有（`tags`/`labels`/`group`/`mac`/心跳/`created_at`/`updated_at`）与 controlplane 独有（`segment`/`task_state`/`last_result`/`managed`/`environment`）。
- 破坏面：device-svc store 改动 + 迁移脚本；controlplane 本地 device 实现与 device-svc 同时读写同一张表。
- 优点：与现有 runbook/计划口径一致；50/50 权重分流可用（同库事务内一致）。
- 缺点：工作量最大；两边模型不同，需要定「以谁为准」。

### 方案 B｜独立库 + 一次性导入/对账 + 按租户/段整体切换（放弃权重分流）

- device-svc 独立库为权威库；切流前把 controlplane `devices`/`agents`/`ci_items` 一次性导入 device-svc 表（脚本 + 条数/字段对账），窗口内旧侧冻结写（或双写，代价高）。
- 50% 窗口改为按租户/segment **整体**切换（同租户不会同时落到两库），不再用 Istio 权重分流。
- 优点：不动 schema；贴合 compose 现网形态（独立库已是事实）。
- 缺点：要改 runbook/计划里「共享同库/权重分流」的表述；窗口期存在双库一致性管理（冻结写或双写）。

### 方案 C｜重新定义 device 域切流范围（不迁移设备数据）

- 承认两侧是两套库存：只把 device-svc 的新能力（CMDB/discovery/provision/federation）走 `/api/v1/device-svc/*` 前缀；`/api/v1/devices` 与 `/api/v1/agents` 留在 controlplane，不做 50/50 权重切换。
- 或反向：`/api/v1/devices` 整体切 device-svc 并废弃 controlplane 本地 device 实现（与排期 01-11「删旧实现」方向一致），但需先解决数据导入（即回到方案 B）。
- 优点：改动最小、无 split brain；缺点：与 TD-60「收敛到微服务」的目标边界需 owner 重新确认。

## 四、给 owner 的问题

1. **数据面权威归谁**：controlplane `opsmesh.devices` 还是 device-svc 独立库 `opsmesh_device.devices`？（决定 A 还是 B/C）
2. 是否接受 **统一表结构的一次迁移**（方案 A）？还是保持两套 schema、做导入（方案 B）？
3. 若选 B：**50/50 权重分流窗口是否放弃**，改为按租户/segment 整体切换？窗口内旧侧是冻结写还是双写？
4. Helm 与 compose 的 DSN 拓扑要不要统一（Helm 同库 vs compose 独立库）？Helm 下 `device_svc.storeType` 是否应升为 `sql`（目前默认 memory）？

## 五、建议

- 未拍板前**不动任何代码/模板/排期**（本 PR 仅文档）。
- 倾向：**方案 B**（独立库 + 一次性导入 + 按租户/段整体切换）——与 compose 现网形态一致、无需改 schema、与「device 域无名册、两侧各自 store」的既有口径一致；代价是要把 runbook/plan 里「共享同库 / 50-50 权重」的表述改掉，并把 50% 窗口改成租户/段粒度。
- 若 owner 更看重「50/50 权重分流」这个已排期的窗口形态，则选 **方案 A**，但需接受统一表结构的迁移工作量与两边模型对齐。
- 无论选哪个，切流前都需补：
  - 证据目录入库——目前 `docs/projects/evidence/device-shadow-read-2026-12-29/` 只在 kilo 工作区，main 上**无此路径**（S5 记录 `:58` 的引用在 main 上是悬空路径）；
  - `deploy/scripts/smoke-device-realstack.sh:38/106` 用 `opsmesh` 库跑 device-svc 单侧真栈（该库只有 device-svc 自己的表），**不能**作为「同库两侧共存」的证据。

## 六、边界与未核

- ~~未起 MySQL/kind 实测~~ → **已于 2027-01-02 实测确认，见 §七**（MySQL 8 一次性容器 + `helm template`）；原静态推得（由 `migrate()` 的 `CREATE TABLE IF NOT EXISTS` 语义 + `mysql.go` 查询列）与实测一致。
- 未审计其它服务在 Helm 同库形态下是否也有同类 schema 冲突（task-svc/alert-svc 等）——超出本材料范围。
- 未核对 `docs/projects/evidence/device-shadow-read-2026-12-29/` 为何未入 main（kilo 工作区有、main 无）。

## 七、实测复核（2027-01-02，基线 main=3a0ead59；本机一次性 `mysql:8` 容器 + `helm template`，验完已删）

**1. 同库形态（MySQL 8）**

1. 起 `mysql:8` 容器建库 `opsmesh`；依次灌入 controlplane 迁移 `internal/store/sqlstore/migrations/001_initial.sql` → `017_g3_devices_hostname_os_arch.sql` → `041_devices_environment.sql`。`SHOW COLUMNS FROM devices` 得到 15 列：`device_id, segment, tenant_id, ip, agent_id, state, task_state, managed, last_result, last_result_at, retired, hostname, os, arch, environment`。
2. 把 `services/device-svc/internal/store/schema.sql` 原样灌进同一库（等价于 `migrate()` 的 `CREATE TABLE IF NOT EXISTS ...`）：**零报错、静默 no-op**；再查 `devices` 列仍是上面 15 列（device-svc 的 `id/name/status/tags/labels/group/lastHeartbeat/...` 一个都没建出来）。
3. 按 `services/device-svc/internal/store/mysql.go` 的 SQL 形状执行：
   - `SELECT id, tenant_id, name, ... FROM devices WHERE id='dev-x'` → **`ERROR 1054 (42S22): Unknown column 'id' in 'field list'`**
   - `INSERT INTO devices (id, tenant_id, name, ...) VALUES (...)` → 同上 `ERROR 1054`
   - `SELECT id, tenant_id, device_id, ... FROM agents WHERE id='a'` → `ERROR 1054 (42S22): Unknown column 'id' in 'field list'`
   - `SELECT id, tenant_id, ci_type, name, status, attributes, ... FROM ci_items` → `ERROR 1054 (42S22): Unknown column 'attributes' in 'field list'`

**2. Helm 渲染（`helm template -f values-production.yaml`）**

- `--set services.device_svc.enabled=true --set services.device_svc.storeType=sql --set mysql.enabled=true --set controlplane.store=mysql`：渲染出 `DEVICE_SVC_STORE_TYPE="sql"` + `DEVICE_SVC_DSN` 引用 Secret 键 `mysql-dsn`（同一次渲染里该键的值形如 `...@tcp(opsmesh-mysql:3306)/opsmesh?parseTime=true&multiStatements=true`）——与控制面 `OPSMESH_MYSQL_DSN` 同库同凭据，**与 §二.3 表一致**。
- 不带 `storeType` 覆写时渲染为 `DEVICE_SVC_STORE_TYPE: "memory"`（`values.yaml:374` 默认）。

**3. 结论**：§一/§二 的静态结论（同库跑 device-svc → Unknown column；Helm 同库同凭据；默认 memory）**实测成立**。

