# Owner 拍板项决策文档（2026-12-17）

> **用途**：汇总当前所有待 owner 拍板/追认项，供逐行打勾。每项给出背景（出处 file:line）、
> 选项、lead 推荐、影响与截止。口头接受无效（delivery-schedule §5 B5 判据）；
> 签字后请在本表「owner 结论」列写结论与日期，或移入对应裁决文档。
> 上位文档：`docs/projects/TD-60-cutover-schedule.md`（§3 P6、§8、§11）、
> `docs/projects/delivery-schedule-2026-11-19.md`（§5 B5）、
> `docs/td60-consistency-2026-11-17.md`（§3/§6）。

---

## A. TD-60 切流执行类（§11 五项 + 角色表 + T-2 归属）

| # | 事项 | 背景（出处） | 选项 | lead 推荐 | 影响 | 截止 | owner 结论 |
|---|---|---|---|---|---|---|---|
| A-1 | auth 批次名单与顺序 | TD-60-cutover-schedule.md:227/:370（批次 A=1 个非 admin 用户，G9 判据 :157）；名册机制已就绪（`AUTH_CUTOVER_ROSTER_FILE`，2026-12-18 核实：auth_cutover.go:41、cutover/roster.go:42-46、cmd/opsmesh/main.go:335，批次 A=1 个非 admin 用户已入排期） | ① 按现排期（批次 A 1 人 → 逐批追加）；② 最大客户单独成批；③ 调整批次构成 | ①（与 11-24 门禁/11-25 条件切换排期一致） | 批次构成决定观察窗解释力与回退半径；`admin` 永不入册不变 | 2026-11-24 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：①按现排期 |
| A-2 | 观察窗长度 | TD-60-cutover-schedule.md:387、§6.2:288（2 个工作日或覆盖一次登录高峰，取长）（2026-12-18 核实属实） | ① 2 个工作日；② 覆盖一次登录高峰（取长） | ②（p99/429 高峰样本不足会误判绿） | 每域 ±1~3 天工期；闸门日连锁顺延 | 2026-11-24 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：②覆盖一次登录高峰（取长） |
| A-3 | 一次性口令（OTP）交付渠道 | TD-60-cutover-schedule.md:388、P7:132、G8:156（OTP 与「需重登一次」通知须同批送达并影子登录）；R3 风险核实属实（:343「OTP 未送达」为锁死触发之一） | ① 运维统一代发（credentials.txt + 通道自选）；② 管理员逐个当面交付；③ 邮件自动化 | ①（谁发/何时发写进 runbook §0，与重登通知同一批次） | 漏发=名册用户锁死（§9 R3），是回退主因 | 2026-11-24 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：①运维统一代发 |
| A-4 | 是否接受 batch 聚合计数差异 | TD-60-cutover-schedule.md:389；T-4 词表已统一（completed/partial/failed/running）。**2026-12-18 核实（更新原描述）**：controlplane 批次元数据已有 TaskRecord 写穿持久化（server_batch.go:101-118 `saveBatchToTaskRecord` + :144-161 `loadTaskRecord` 恢复），仅 task-svc 侧 batchIndex 为纯内存（gateway_batch.go:62-71 注释「重启后丢失」） | ① 接受差异并写进 runbook（对账以任务实例为准）；② 不接受，先统一批次元数据归属（依赖 T-2 拍板） | ①（T-4/T-5/T-8 已闭合后剩余差异仅 task-svc 索引存活期，两侧任务实例同库同语义） | 影响 12-11/12-18 观察判据「batch 计数与任务实际状态一致」的解释口径 | 2026-12-04 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：①接受差异并写进 runbook（对账以任务实例为准） |
| A-5 | task leader 生产部署形态 | TD-60-cutover-schedule.md:390（实现已完成：controlplane 经 gRPC `LeaderElectorService`/MySQL LeaseOps 取 leader；剩余是 env / K8s Lease 参数确认）。**2026-12-18 核实强化**：K8s Lease 仅有接口无真实实现（leader/leader.go:76-78 不 import client-go，main 仅 stub/mysql 两模式，task-svc-deployment.yaml:10 明示不访问 K8s API）——①是唯一已实现路径，非偏好 | ① MySQL LeaseOps + 现有 env；② K8s Lease 对象 | ①（gRPC 通道已落地并有租约续期回归；K8s Lease 引新运维面） | leader≠1 是 task 回退触发条件之一（§7） | 2026-12-07 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：①MySQL LeaseOps |
| A-6 | §8 角色表 7 个「待填」 | TD-60-cutover-schedule.md:322-330（项目 owner、域 owner×3、执行 owner、观察员、回退执行人、门禁 owner、变更记录员）；P6 门禁 :131 | 逐行填实（可兼任，但签收三方不得同一人） | 由 owner 直接填；P6 不过则 S1 Go/No-Go 无效 | 阻塞全部签字点（S1~S6 证据包要求角色无待填） | 2026-11-19（P5 第一周清单 :359） | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：已填实（见 TD-60-cutover-schedule.md §8 角色表，2026-12-18 lead 代填，用户为项目 owner） |
| A-7 | T-2 batch/canary 路由归属 | td60-consistency-2026-11-17.md §3.1 T-2、§6 P1#1；TD-60-cutover-schedule.md:239（删除范围按 T-2 归属定）、:366。现状：canary 路径族/DLQ/词表已在 task-svc 补齐（T-3/T-4/T-8 已修），但 `TASK_SVC_PROXY_ENABLED=true` 时 controlplane 仍无条件注册本地 batch/canary handler。**2026-12-18 核实风险披露**：代理模式下确实存在视图分裂——总闸开时单个建任务经 handleTaskProxy 走 task-svc（server_lifecycle.go:826-843），而 POST /tasks/batch 与 batch-exec/canary 族仍无条件落本地（:399 无判据、handleBatchExec 走 s.store.CreateTask :296）——本地批次引用的任务与 task-svc 队列分裂 | ① 代理模式下 batch/canary 改走 task-svc（`registerBatchCanaryRoutes` 纳入同一判据）；② 明确「batch/canary 保持本地」并把批次视图 owner 固定为 controlplane，写进 runbook 边界 | ②（batch 索引为内存态、两侧同库；②切流窗口内不加新路由代码——①需新增转发接线+测试，恰是切流期最不该引入的变更面；batch/canary 属低频管理操作，风险有界。**绑定收口点**：12-21 task 删除清单阶段必须按 ① 收口或随删除一并裁撤，已写进 TD-60-cutover-schedule.md §5 12-21 删除行与 §11 结论注记） | 决定 12-21 task 删除清单范围与双写/计数漂移风险；S3 证据要求「batch/canary 归属决策记录」 | 2026-12-07（S3） | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：②暂保持本地，绑定收口点 |

---

## B. 本轮实施产生的裁决变化（备案 / 追认）

| # | 事项 | 背景（出处） | 变更内容 | 变更理由 | 回滚方式 | owner 结论 |
|---|---|---|---|---|---|---|
| B-1 | A-1 auth 管理面：由「保持本地」改「转发」（已实施，待追认） | 原裁决：TD-60 预演 §1「管理面保持本地 + 404 management plane is local」；新裁决：td60-consistency-2026-11-17.md §3.3 A-1 行注、§6 P1#6 | `internal/controlplane/svcproxy/proxy.go` Rules 新增 3 条 auth 管理面规则（`/api/v1/auth-svc/users\|roles\|permissions` → auth-svc `/api/v1/users\|roles\|permissions`，权限逐条对齐本地 handler），`Lookup` 改最长前缀匹配 | v1 裁决下双轨前缀的管理端点 404，用户/角色管理页切流即断；转发使管理面随域切流无损，且双轨总开关 `AUTH_SVC_PROXY_ENABLED` 门控不变 | 运行时：`AUTH_SVC_PROXY_ENABLED=false` 重启即回本地（不动代码）；代码级：revert svcproxy Rules 三条规则 + `td60_auth_management_proxy_test.go`（Lookup 最长前缀可保留，兼容既有精确命中） | ✅ 追认（owner 委托 lead 代决 2026-12-18，证据核实：proxy.go users/roles/permissions 三规则 :241/:263/:279 + Lookup 最长前缀 :446-452 + 总闸 :91-96） |
| B-2 | internal/approval 审批流语义修复已同步（待追认定版）——**2026-12-18 重大修正**：原描述「两副本均实时流语义」不实 | workbuddy 裁决单 docs/INBOX-KILO.md:50-65；本轮「审批流 fail-closed / 控制面 approval 副本修复」两批已完成并含 6 组单测守护（863dd9e 系）。**核实（2026-12-18）**：controlplane 副本=实时流（applyDecision :329-335 实时查 flows、state_machine.go:137 用 flow.StepByOrder）；task-svc 副本=**快照语义**（applyDecision 传 flow=nil :324-326，state_machine.go:131-148 用 rs.SnapshotStep()）；controlplane engine.go:118 旧注释「不影响在途请求（快照）」与行为矛盾，已由 lead 另提交修正注释 | 两副本语义不同构已定版：**目标语义=快照（审批人于请求创建时定格，合规可预期）**。①立即生效——operations/一致性文档写明「两副本语义暂不同构，切流期以 task-svc（权威侧）快照语义为准，controlplane 侧存量在途请求按实时流收尾」；②快照统一改造（controlplane RequestStep 快照化 + 旧数据兼容）**已实施（本批次，2026-12-18）**：controlplane `internal/approval` 已镜像 task-svc 权威侧快照语义（RequestStep.Mode/Approvers/Timeout 快照字段 + SnapshotStep 还原；applyDecision 传 flow=nil；CheckTimeout/ListPendingApprovals 走快照），旧数据（无快照）兼容=包级 validateDecision 回退 live flow、引擎决策路径 fail-closed ErrStepNotActive，测试钉住（internal/approval/snapshot_test.go） | fail-closed 消除「删流后 pending 永久悬挂被当成已批准」的审计风险；快照语义合规可预期；快照统一改造另立批次避免切流期引入结构变更 | 快照统一改造（②）如需回退：revert 对应批次 commit 即可（结构改造+旧数据兼容，独立于切流开关）；①文档口径按 operations 文档同步更新 | ✅ 定版快照语义、分两步实施（owner 委托 lead 代决 2026-12-18，证据核实后）；step② 快照统一改造已实施（本批次，2026-12-18） |
| B-3 | P2 处置口径备案（已实施，无需拍板，供核验） | td60-consistency-2026-11-17.md §3/§6 各行「2026-12-17 已修」标注 | A-4（Cookie-only 定版 + API 文档标注）、A-5（响应体补齐）、A-7（controlplane 补 GET /roles/{id}）、T-6（词表补齐）、T-7（task-svc 补 POST /tasks/batch 而非删路由）、D-7（deviceID 补齐）、D-8（metrics 无数据定 404） | 见各行为注；T-7 未取「删路由」因该面仍被 api-reference/openapi/api_gen 与 smoke-task-cutover.sh 消费，删路由属 API 面收缩，若 owner 偏好删除可另裁 | 各项均为纯增量/语义对齐，revert 对应 commit 即可；D-8 如需恢复 200+空 降级需连同 smoke 脚本回滚 | ✅ 已核验（owner 委托 lead 代决 2026-12-18，证据核实后：各项均为纯增量/语义对齐，revert 路径齐备） |

---

## C. 标书准入工程归属（A1/A3/B1/D1/F1）

> 依据：`docs/market-gap-analysis-2026-11-09.md`（5+1 条准入阻断）、
> `docs/p0-bid-access-estimate-2026-11-10.md`（已裁：方案甲 + B1 插队触发器；工程归属待指派）、
> `docs/INBOX-QODER.md:29`（六条准入 P0 请 kilo 拍板优先级与归属）。

| # | 准入项 | 现状（2026-12-17 核实） | 归属建议 | 依据 / 影响 | owner 结论 |
|---|---|---|---|---|---|
| C-1 | A1 多架构（ARM64）构建与纳管 | **已落地（2026-12-18 核实）**：f489d6b3（Makefile 双架构 + Dockerfile TARGETARCH + verify-multiarch.sh + SOP 文档，全量测试绿） | kilo lead 线（维持） | 信创 ARM64 准入；主干敏感区（构建链） | ✅ 已定（owner 委托 lead 代决 2026-12-18）：归属 kilo 维持，已交付 |
| C-2 | A3 国产数据库（PG 协议方言） | 方案文档在途：docs/pg-dialect-a3-2-a3-3-plan-2026-11-23.md（A3-2/A3-3 分解）；全仓最重项（2-3 周） | kilo 主干敏感区，按 pg-dialect 计划排批次；机动线可承接纯测试面 | 信创数据库准入；与 MySQL 门控测试（B3）共用 DSN 通道 | ✅ 已定（owner 委托 lead 代决 2026-12-18）：kilo 主导按 pg-dialect 计划排批次；机动线可承接纯测试面 |
| C-3 | B1 2FA/MFA（TOTP） | **已落地（2026-12-18 核实）**：f489d6b3（pkg/totp RFC 6238 + auth-svc 四端点 + 挑战流 + controlplane 透传审计 + 前端登录面；全量测试绿） | kilo（维持）；插队触发器已裁（等保必测标书出现即提前，p0-bid-access-estimate:62-70） | 等保一票否决项；现状 `needMFA=true` 仍下发 token 是审计红点（architecture-audit:184） | ✅ 已定（owner 委托 lead 代决 2026-12-18）：归属 kilo，已交付 |
| C-4 | D1 离线安装包（airgap） | 既有能力：build-airgap-bundle.sh / install-airgap.sh 已在库；kilo 文档增强已随 f489d6b3 交付 | kilo（文档收口）+ 机动线可做离线环境实装演练（不进主干） | 交付面准入；成本低，建议最先落 | ✅ 已定（owner 委托 lead 代决 2026-12-18）：kilo 文档收口（已随 f489d6b3 增强）；离线实装演练归机动线（不进主干） |
| C-5 | F1 规模化压测证据 | 既有 loadgen 周检基线机制（delivery-schedule §3），无「可交付的压测报告」产物 | 机动线（ZCode/qoder）：复现脚本 + 报告模板 + 归档；不进主干敏感区 | 投标证据链；与 loadgen 基线共用脚本避免双口径 | ✅ 已定（owner 委托 lead 代决 2026-12-18）：归属机动线（ZCode/qoder）：复现脚本+报告模板+归档，不进主干 |

### C-6 口令策略（TD-60 P2 A-6，非标书项，随域切流处理）

| 项 | 内容 |
|---|---|
| 背景 | （2026-12-18 核实更新，原「controlplane 最小 8 位无特殊字符」描述过时）两侧均已 12+四类：controlplane（internal/controlplane/credentials/password.go:24-27 changePasswordMinLen=12、:211-245 ValidateStrongPassword 四类）与 auth-svc（services/auth-svc/internal/http/password.go:31-40 同严 + top-100 黑名单）一致；策略仅注册/改密/建用户时校验（controlplane auth_login.go:74/:532、auth_users.go:148；auth-svc gateway.go:421/:496/:774），登录不校验——无存量锁死风险。td60-consistency-2026-11-17.md §3.3 A-6 |
| 选项 | ① 双侧统一按更严（12+特殊），切流公告写明「改密/注册按更严一侧」；② 双侧统一按 8 位（放松，不建议）；③ 维持现状，runbook 写明差异 |
| lead 推荐 | ①（收紧方向与审计口径一致，公告成本一次性）——核实后 ①/③ 等价（两侧本已同严） |
| 影响 | 存量用户改密/注册体验；切流公告文案；口令校验两侧各一套测试需同步 |
| 截止 | 2026-12-29（device Go/No-Go 前随域公告） |
| owner 结论 | ✅ 已定（owner 委托 lead 代决 2026-12-18，证据核实后）：维持现策略（12+四类+auth-svc 黑名单），切流公告按此口径写明；无需代码改动 |

---

## 签字汇总

| 项 | 结论 | 日期 | 签字人 |
|---|---|---|---|
| A-1 批次名单 | ✅ 已定：①按现排期 | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-2 观察窗长度 | ✅ 已定：②覆盖一次登录高峰（取长） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-3 OTP 渠道 | ✅ 已定：①运维统一代发 | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-4 batch 计数差异 | ✅ 已定：①接受差异（对账以任务实例为准） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-5 leader 生产形态 | ✅ 已定：①MySQL LeaseOps | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-6 角色表填实 | ✅ 已定：已填实（TD-60 §8 角色表，2026-12-18 lead 代填） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-7 T-2 batch/canary 归属 | ✅ 已定：②暂保持本地，绑定收口点 | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| A-8 口令策略（C-6） | ✅ 已定：维持现策略（12+四类+auth-svc 黑名单） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| B-1 A-1 管理面转发追认 | ✅ 追认（证据核实） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| B-2 approval 语义追认 | ✅ 定版快照语义、分两步实施；step② 快照统一改造已实施（2026-12-18） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| B-3 P2 处置核验 | ✅ 已核验 | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| C-1~C-5 准入归属 | ✅ 归属维持（C-1/C-3/C-4 已交付；C-2 kilo 主导；C-5 机动线） | 2026-12-18 | owner（书面委托 lead 代签，本会话记录） |
| D-1 T-2 收口点（承接 A-7） | ✅ 已定：①代理模式 batch/canary 改走 task-svc（删除阶段执行，不随删除裁撤） | 2026-12-25 | owner（本会话拍板） |
| D-2 切流窗口时机 | ✅ 已定：A——按排期推进，staging 就绪 + 三方签字硬前置，未就绪即顺延 | 2026-12-25 | owner（本会话拍板） |
| D-3 device D-1/D-2/D-3 | ✅ 已闭合（S5 2026-12-24/25），关闭决策项 | 2026-12-25 | owner（本会话确认） |

---

## 结案确认（2026-12-22）

上表 A/B/C 共 12 项已于 2026-12-18 按 owner 委托 lead 代决定版并落地（见各行「owner 结论」及代码/文档落点）。2026-12-22 复核：无推翻项，全部维持，本文件结案。

以下 5 项为本次一并拍板的「决策类」事项（owner 委托 lead 代决），全部**维持现状、无需代码改动**：

| # | 事项 | 最终方案 | 理由 |
|---|---|---|---|
| 1 | 上列 12 项代决定版追认 | ✅ 追认（全部维持） | 12 项均经代码级核实后定版并已落地/记录（A-1~A-7、B-1~B-3、C-1~C-6）；无反证 |
| 2 | A-6 角色表（TD-60 §8） | ✅ 维持已填表：项目 owner=用户；域 owner / 执行 owner=kilo；观察员 SRE=qoder；回退执行人 / 一致性门禁 owner=ZCode；变更记录员=qoder | 签收三方分离（kilo ≠ qoder ≠ ZCode）；用户为最终批准；可随时改派 |
| 3 | TD-66 T2（多后端 / 重试 / 灰度 / 多后端模型） | ✅ 维持「默认不启动」并关闭；需新需求证据另立项 | /gw/ 定位为内部轻量路由编排预览，生产对外流量走 APISIX/Envoy（2026-09-05 决策 + 多轮确认）；T2 含破坏性模型变更，无当前需求证据 |
| 4 | discovery 的 etcd/Consul 是否升为生产默认 | ✅ 维持默认 memory（ADR-4 不变）；etcd/Consul 保持 opt-in（`--discovery-backend` 取 etcd 或 consul + compose profile） | 默认零依赖是部署门面；实验性后端不设默认；需动态发现时显式开启，已有真实 etcd/Consul conformance 与回退开关 |
| 5 | 生产对外流量网关定位 | ✅ 维持：`/gw/` 为预览 / 内部轻量路由编排；对外生产流量走 APISIX/Envoy | 维持 2026-09-05 决策与 TD-66 G1「定位不漂移」；README / 部署文档口径一致 |

---

## 2026-12-25 owner 追加决策（TD-60 收尾两项 + device 确认）

> 2026-12-25 用户（项目 owner）就 TD-60 剩余待拍项直接拍板（本会话记录）。承接 A-7 的「绑定收口点」。

| # | 事项 | 结论 | 依据 |
|---|---|---|---|
| D-1 | T-2 batch/canary 路由归属 — 收口点（承接 A-7 的绑定收口点） | ✅ **① 代理模式下 batch/canary 改走 task-svc**：`registerBatchCanaryRoutes` 纳入 `TASK_SVC_PROXY_ENABLED` 同一判据；在 task 旧实现删除阶段（100% 切流 + 5 天观察窗 + 三方签收之后）执行；**不随删除裁撤**。前置：task-svc HTTP 网关 batch 路径的包级内存索引 `batchIdx`（`services/task-svc/internal/http/gateway_batch.go:62-71`）需改走 `batchStore`（SQL 持久化，gRPC `BatchService` 已如此）或控制面代理改走 gRPC `BatchService`；canary 的 `canaryStore` 已落 `canary_releases`。 **执行注记（2026-12-26）**：前置 `batchIdx→batchStore` 已完成（f6e51583）；D-1 本体另需 device→agent 解析/翻译——task-svc HTTP batch/canary 网关直接把 deviceID 当 AgentId（真栈 deviceID=`dev-<agentID>`，agent claim 用 agentID → 永远领不到），且 `TASK_SVC_URL` 原先 root compose/Helm 未配（已接线）；最小闭环见 `docs/b2-playwright-realstack-2026-12-25.md` 补记，仍按决策在 task 删除阶段执行。 **2026-12-26 已实现（PR #353，分支 `feat/d1-batch-canary-proxy`，commit `4aeacf3d`）**：代理模式 batch/canary + `/api/v1/tasks/batch` 改走 task-svc；控制面代理层 device→agent 解析/回映、无效设备处理、权限/租户一致；仅 `TASK_SVC_PROXY_ENABLED=true` 且外部 task-svc 时生效（默认 Helm 未启用 task-svc → 生产零变化）；staging/生产启用仍按 D-2 窗口由开关控制。 | task-svc 侧 batch/canary 实现/表/词表已齐（T-3/T-4/T-8 闭合、A-4 已接受聚合计数差异）；只有 ① 能落地「删除 controlplane 本地 task 实现」并达成单一 owner。 |
| D-2 | 生产 / staging 切流窗口时机 | ✅ **A：按排期推进，staging 环境就绪 + 三方签字为硬前置**（12-28 device Go/No-Go 签字 → 12-29 50% → 01-04~01-08 观察 → 01-11 删 device 旧实现；task 的 100% + 5 天观察窗 + 签收在 staging 窗口内补走，之后的 task 旧实现删除按 D-1 的 ① 执行）。前置未满足（staging 切流复核环境未就绪 / 三方签字未完成 / 未完成 100%+5 天观察窗+签收）→ **顺延，不硬切、不跳步、不先删**。注：此处**不是** ABAC M4 soak 的「staging 12 台池」——那是独立计划（`docs/projects/abac-m4-soak-plan.md` §1.1，`segment=staging` 12 台真设备，用于 M4 灰度 soak / D7 kill-switch 演练），不属 TD-60 前置；TD-60 的 staging 指切流复核/观察窗/影子读对账的预发部署。 | 机制与本地证据已齐（task P1 PASS=14 / P8 PASS=20 / 热切 851ms；device S5 smoke 30/0 / 回退 22.4s）；缺的是环境 + 签字；删除旧实现后无回退路径，必须后置。 |
| D-3 | device 域 P0 字段契约 D-1/D-2/D-3 | ✅ **已闭合，关闭决策项**（S5，2026-12-24/25：`TestTD60D1/D2/D3` + smoke PASS=30 + 回退演练 22.4s + federation 下沉）。device 剩余动作随 D-2 的 A 走（12-28 签字 / 12-29 50% 窗口）。 | `docs/projects/TD-60-cutover-schedule.md:495-513` |

---

## 2026-12-29 owner 追加决策（12-29 device 50% 切流窗口顺延）

> 2026-12-29 用户（项目 owner）就 12-29 device 50% 切流窗口拍板（本会话记录）：P5 必须是真实基线，不接受用合成数据/空表替代。

| # | 事项 | 结论 | 依据 |
|---|---|---|---|
| D-4 | 12-29 device 50% 切流窗口 | ⏸ **顺延**（不硬切、不跳步）：硬前置未闭合——P5 七日基线无真实归档、staging 复核环境未就绪（Issue #153 OPEN）、三方签收未完成；owner 明确「P5 肯定要真的，不具备条件只能顺延」。待 staging 环境 + 真实 P5 七日基线（采集脚本/归档方案见 `docs/projects/p5-device-baseline-and-shadow-read-plan.md`）+ 三方签字就绪后重排窗口。 | D-2（A）「未就绪即顺延」；`docs/projects/s5-device-go-no-go-record-2026-12-28.md` §二 |
