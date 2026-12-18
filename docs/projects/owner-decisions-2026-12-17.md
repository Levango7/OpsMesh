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
| A-1 | auth 批次名单与顺序 | TD-60-cutover-schedule.md:386；名册机制已就绪（`AUTH_CUTOVER_ROSTER_FILE`，批次 A=1 个非 admin 用户已入排期） | ① 按现排期（批次 A 1 人 → 逐批追加）；② 最大客户单独成批；③ 调整批次构成 | ①（与 11-24 门禁/11-25 条件切换排期一致） | 批次构成决定观察窗解释力与回退半径；`admin` 永不入册不变 | 2026-11-24 | ☐ |
| A-2 | 观察窗长度 | TD-60-cutover-schedule.md:387、§6.2:288（2 个工作日或覆盖一次登录高峰，取长） | ① 2 个工作日；② 覆盖一次登录高峰（取长） | ②（p99/429 高峰样本不足会误判绿） | 每域 ±1~3 天工期；闸门日连锁顺延 | 2026-11-24 | ☐ |
| A-3 | 一次性口令（OTP）交付渠道 | TD-60-cutover-schedule.md:388、P7:132、G8:156（OTP 与「需重登一次」通知须同批送达并影子登录） | ① 运维统一代发（credentials.txt + 通道自选）；② 管理员逐个当面交付；③ 邮件自动化 | ①（谁发/何时发写进 runbook §0，与重登通知同一批次） | 漏发=名册用户锁死（§9 R3），是回退主因 | 2026-11-24 | ☐ |
| A-4 | 是否接受 batch 聚合计数差异 | TD-60-cutover-schedule.md:389；T-4 词表已统一（completed/partial/failed/running），但 task-svc 批次索引为内存态（重启丢失）与本地批次元数据不共享 | ① 接受差异并写进 runbook（对账以任务实例为准）；② 不接受，先统一批次元数据归属（依赖 T-2 拍板） | ①（T-4/T-5/T-8 已闭合后剩余差异仅内存索引存活期，任务实例两侧同库同语义） | 影响 12-11/12-18 观察判据「batch 计数与任务实际状态一致」的解释口径 | 2026-12-04 | ☐ |
| A-5 | task leader 生产部署形态 | TD-60-cutover-schedule.md:390（实现已完成：controlplane 经 gRPC `LeaderElectorService`/MySQL LeaseOps 取 leader；剩余是 env / K8s Lease 参数确认） | ① MySQL LeaseOps + 现有 env；② K8s Lease 对象 | ①（gRPC 通道已落地并有租约续期回归；K8s Lease 引新运维面） | leader≠1 是 task 回退触发条件之一（§7） | 2026-12-07 | ☐ |
| A-6 | §8 角色表 7 个「待填」 | TD-60-cutover-schedule.md:322-330（项目 owner、域 owner×3、执行 owner、观察员、回退执行人、门禁 owner、变更记录员）；P6 门禁 :131 | 逐行填实（可兼任，但签收三方不得同一人） | 由 owner 直接填；P6 不过则 S1 Go/No-Go 无效 | 阻塞全部签字点（S1~S6 证据包要求角色无待填） | 2026-11-19（P5 第一周清单 :359） | ☐ |
| A-7 | T-2 batch/canary 路由归属 | td60-consistency-2026-11-17.md §3.1 T-2、§6 P1#1；TD-60-cutover-schedule.md:239（删除范围按 T-2 归属定）、:366。现状：canary 路径族/DLQ/词表已在 task-svc 补齐（T-3/T-4/T-8 已修），但 `TASK_SVC_PROXY_ENABLED=true` 时 controlplane 仍无条件注册本地 batch/canary handler | ① 代理模式下 batch/canary 改走 task-svc（`registerBatchCanaryRoutes` 纳入同一判据）；② 明确「batch/canary 保持本地」并把批次视图 owner 固定为 controlplane，写进 runbook 边界 | ②（batch 索引为内存态、两侧同库；保持本地可避免切流期批次视图分裂，删除阶段（12-21）再按 ① 收口） | 决定 12-21 task 删除清单范围与双写/计数漂移风险；S3 证据要求「batch/canary 归属决策记录」 | 2026-12-07（S3） | ☐ |

---

## B. 本轮实施产生的裁决变化（备案 / 追认）

| # | 事项 | 背景（出处） | 变更内容 | 变更理由 | 回滚方式 | owner 结论 |
|---|---|---|---|---|---|---|
| B-1 | A-1 auth 管理面：由「保持本地」改「转发」（已实施，待追认） | 原裁决：TD-60 预演 §1「管理面保持本地 + 404 management plane is local」；新裁决：td60-consistency-2026-11-17.md §3.3 A-1 行注、§6 P1#6 | `internal/controlplane/svcproxy/proxy.go` Rules 新增 3 条 auth 管理面规则（`/api/v1/auth-svc/users\|roles\|permissions` → auth-svc `/api/v1/users\|roles\|permissions`，权限逐条对齐本地 handler），`Lookup` 改最长前缀匹配 | v1 裁决下双轨前缀的管理端点 404，用户/角色管理页切流即断；转发使管理面随域切流无损，且双轨总开关 `AUTH_SVC_PROXY_ENABLED` 门控不变 | 运行时：`AUTH_SVC_PROXY_ENABLED=false` 重启即回本地（不动代码）；代码级：revert svcproxy Rules 三条规则 + `td60_auth_management_proxy_test.go`（Lookup 最长前缀可保留，兼容既有精确命中） | ☐ 追认 / ☐ 改回 |
| B-2 | internal/approval 审批流语义修复已同步（待追认定版） | workbuddy 裁决单 docs/INBOX-KILO.md:50-65（改法 A=实时流语义改注释 / B=快照语义改结构，当时未书面裁决）；本轮「审批流 fail-closed / 控制面 approval 副本修复」两批已完成并含 6 组单测守护（863dd9e 系） | 现行为=实时流语义 + fail-closed：UpdateFlow 即影响在途请求的审批人校验；DeleteFlow 后在途请求除 Cancel 外无法收尾（approve/timeout 均显式拒绝，不再静默） | fail-closed 消除「删流后 pending 永久悬挂被当成已批准」的审计风险；A 改法零数据迁移 | 若 owner 选 B（快照语义）：RequestStep 结构变更 + 旧数据兼容，另立批次实施；期间维持现状并写进 operations 文档 | ☐ 追认 A / ☐ 改 B |
| B-3 | P2 处置口径备案（已实施，无需拍板，供核验） | td60-consistency-2026-11-17.md §3/§6 各行「2026-12-17 已修」标注 | A-4（Cookie-only 定版 + API 文档标注）、A-5（响应体补齐）、A-7（controlplane 补 GET /roles/{id}）、T-6（词表补齐）、T-7（task-svc 补 POST /tasks/batch 而非删路由）、D-7（deviceID 补齐）、D-8（metrics 无数据定 404） | 见各行为注；T-7 未取「删路由」因该面仍被 api-reference/openapi/api_gen 与 smoke-task-cutover.sh 消费，删路由属 API 面收缩，若 owner 偏好删除可另裁 | 各项均为纯增量/语义对齐，revert 对应 commit 即可；D-8 如需恢复 200+空 降级需连同 smoke 脚本回滚 | ☐ 已核验 |

---

## C. 标书准入工程归属（A1/A3/B1/D1/F1）

> 依据：`docs/market-gap-analysis-2026-11-09.md`（5+1 条准入阻断）、
> `docs/p0-bid-access-estimate-2026-11-10.md`（已裁：方案甲 + B1 插队触发器；工程归属待指派）、
> `docs/INBOX-QODER.md:29`（六条准入 P0 请 kilo 拍板优先级与归属）。

| # | 准入项 | 现状（2026-12-17 核实） | 归属建议 | 依据 / 影响 |
|---|---|---|---|---|
| C-1 | A1 多架构（ARM64）构建与纳管 | **在途**：kilo CLAIM 2026-12-17T23:40（Makefile 交叉编译 + Dockerfile TARGETARCH + verify-multiarch.sh + SOP 文档） | kilo lead 线（维持） | 信创 ARM64 准入；主干敏感区（构建链） |
| C-2 | A3 国产数据库（PG 协议方言） | 方案文档在途：docs/pg-dialect-a3-2-a3-3-plan-2026-11-23.md（A3-2/A3-3 分解）；全仓最重项（2-3 周） | kilo 主干敏感区，按 pg-dialect 计划排批次；机动线可承接纯测试面 | 信创数据库准入；与 MySQL 门控测试（B3）共用 DSN 通道 |
| C-3 | B1 2FA/MFA（TOTP） | **在途**：kilo CLAIM 2026-12-18T23:30（pkg/totp 标准库 RFC 6238 + auth-svc enroll/activate/disable/verify 四端点 + 登录二因子挑战流 + controlplane 透传/审计；opt-in，不动 needMFA 设备指纹语义） | kilo（维持）；插队触发器已裁（等保必测标书出现即提前，p0-bid-access-estimate:62-70） | 等保一票否决项；现状 `needMFA=true` 仍下发 token 是审计红点（architecture-audit:184） |
| C-4 | D1 离线安装包（airgap） | 既有能力：build-airgap-bundle.sh / install-airgap.sh 已在库；kilo 在途 CLAIM 仅做文档增强，不重建 | kilo（文档收口）+ 机动线可做离线环境实装演练（不进主干） | 交付面准入；成本低，建议最先落 |
| C-5 | F1 规模化压测证据 | 既有 loadgen 周检基线机制（delivery-schedule §3），无「可交付的压测报告」产物 | 机动线（ZCode/qoder）：复现脚本 + 报告模板 + 归档；不进主干敏感区 | 投标证据链；与 loadgen 基线共用脚本避免双口径 |

### C-6 口令策略（TD-60 P2 A-6，非标书项，随域切流处理）

| 项 | 内容 |
|---|---|
| 背景 | controlplane 最小 8 位无特殊字符要求（internal/controlplane/credentials/password.go）vs auth-svc 12 位 + 特殊字符（services/auth-svc/internal/http/password.go）；td60-consistency-2026-11-17.md §3.3 A-6 |
| 选项 | ① 双侧统一按更严（12+特殊），切流公告写明「改密/注册按更严一侧」；② 双侧统一按 8 位（放松，不建议）；③ 维持现状，runbook 写明差异 |
| lead 推荐 | ①（收紧方向与审计口径一致，公告成本一次性） |
| 影响 | 存量用户改密/注册体验；切流公告文案；口令校验两侧各一套测试需同步 |
| 截止 | 2026-12-29（device Go/No-Go 前随域公告） |
| owner 结论 | ☐ |

---

## 签字汇总

| 项 | 结论 | 日期 | 签字人 |
|---|---|---|---|
| A-1 批次名单 | | | |
| A-2 观察窗长度 | | | |
| A-3 OTP 渠道 | | | |
| A-4 batch 计数差异 | | | |
| A-5 leader 生产形态 | | | |
| A-6 角色表填实 | | | |
| A-7 T-2 batch/canary 归属 | | | |
| A-8 口令策略（C-6） | | | |
| B-1 A-1 管理面转发追认 | | | |
| B-2 approval 语义追认 | | | |
| B-3 P2 处置核验 | | | |
| C-1~C-5 准入归属 | | | |
