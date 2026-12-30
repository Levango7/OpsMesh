# OpsMesh 发布说明

本文件记录 OpsMesh 各版本的发布说明，按版本号倒序排列。版本号遵循 [Semantic Versioning](https://semver.org/)，格式参考 [Keep a Changelog](https://keepachangelog.com/)。

---

## v0.18.2 — 2026-12-30 发布链修复补丁（应用代码同 v0.18.1，完整绿链重发）

> **版本号说明**：本版是 **patch 补丁版**。`v0.18.2` 相对 `v0.18.1`（tag `v0.18.1` → `1731171a`）的应用代码/镜像内容完全相同；
> 唯一差异是合入 PR #382（`68aebb7a`）修复 v0.18.1 首发暴露的 4 处发布链 CI 脚本缺陷，使发布链（ci tag run 的 14 项测试 +
> release.yml 全链 + 发布物回核）完整走绿。

### 为什么有 v0.18.2（v0.18.1 首发 incident，如实记录）

- v0.18.1 已于 2026-12-29 09:06:13Z 发布：14 个镜像 `:0.18.1` 与 `:1731171a` 同 digest、`.sig`/`.att` 齐全、Release assets=5；
  本机独立回核 `deploy/scripts/verify-release-artifacts.sh 0.18.1` → `PASS=8 FAIL=0`。**产物本身完整可用**。
- 但 tag 时暴露 4 处发布链脚本缺陷：
  1. `release.yml` 的 `ci_green` 按提交 SHA 取最新 check-run：同 SHA 先合 main 触发的 ci run 被 tag run 并发取消，留下
     `cancelled` check-run，在 tag run 下游 job 创建前被误选 ⇒ 立即判红（fail-closed，无镜像/Release 产出）。
  2. `wait-tag-ci.sh --pre-release` 在整条 run `completed/failure` 时先判红（即使失败项只有 `release` job）。
  3. `release_notes_check` 的 job output `body` 被 actions/runner 以 `Skip output 'body' since it may contain secret.` 丢弃
     （本仓 0 个 repo secret 仍触发）⇒ `github-release` 收到的正文为空，Release 只剩自动生成 What's Changed（缺「能力降级清单」）。
  4. ci.yml tag `release` job 的 smoke 断言写死 `${GITHUB_SHA::7}` + 空格，而 goreleaser `ShortCommit` 实测 8 位 ⇒ goreleaser
     成功、assets 已上传后 smoke 误判红。
- 后果：v0.18.1 的 tag ci `release` job 与 release.yml 的 `verify-artifacts` job 判红；tag 受 ruleset 保护不可变，无法回溯修绿。
  Release 正文已用 `gh release edit` 修复为含「能力降级清单」（修复后本地回核 `PASS=8 FAIL=0`）。本版 v0.18.2 用修复后的 main 重发，取得完整绿链。

### 发布过程记录（2026-12-30，attempt 2 全绿）

- **attempt 1**：tag `v0.18.2`（`5b5ff2c9`）20:17Z 触发 ci/release 两 run。tag ci 的 `build-test` 20:24–20:55Z（30m）、
  `Race detector` `-count=3` 20:55–21:44Z（49m）；release.yml 的 `ci_green` 75 分钟 deadline 于 21:40Z 到点判红
  （**差 3 分钟**）→ `build-and-push`/`promote`/`github-release` 未启动 → tag ci 的 `release` job 等 Release 25 分钟
  （21:44–22:12Z）超时失败。**无产物缺失、无半发布**（未推版本化新镜像、未建 Release）。
- **attempt 2（全绿）**：22:16Z 重跑 release.yml（attempt 2）与 tag ci 的失败 `release` job（attempt 2）：`ci_green` 立即通过
  （14 项测试 job 已全绿）→ `build-and-push` 12/12 → `promote` → `verify-preflight` → `github-release` 22:41:19Z 创建 Release
  （正文由 `body_path` 自动写入本小节）→ tag `release` job 看到 Release 后 goreleaser + 修复后的 smoke 绿
  （tag ci attempt 2 completed/success）→ `verify-artifacts` PASS（release attempt 2 completed/success，22:46Z）。
- **根因修复（#385，main）**：`ci_green` deadline 75→120 分钟、job timeout 90→150 分钟（按 tag ci 最长路径 build-test 30m +
  Race 49m 留足）；ci.yml tag `release` job 等 Release 上限 25→35 分钟（`WAIT_SECS` 1500→2100，timeout 60→75 分钟）。

### 本版修复（PR #382，`68aebb7a`）

- `ci_green` 改为定位「本 tag 的 ci.yml run」（`actions/runs?head_sha=…&event=push`，`name=="ci"` 且 `head_branch==GITHUB_REF_NAME`）后
  检查其 jobs，不再按 SHA 取最新 check-run。
- `wait-tag-ci.sh --pre-release`：pre-release 判据移到终态判之前（仅 release job 失败/未完成时，非 release job 全绿即按已收敛处理）；
  selftest 新增 H/I 两例（9/9 通过）+ 变异反证。
- 新增 `deploy/scripts/release-notes-section.sh`（单一提取实现）；`github-release` 以 `body_path` 文件传正文，绕开 job output 的 secret 过滤。
- ci.yml tag `release` smoke：commit 断言改为「≥7 位且为 `GITHUB_SHA` 前缀」。
- `validate-deploy-assets.sh` §17 断言接受两种 `ci_green` 实现；版本源 `0.18.1` → `0.18.2`。

### 验证

- tag `v0.18.2`（attempt 2 rerun；attempt 1 见上方「发布过程记录」）触发 ci.yml tag run：14 项测试 job + tag `release` job（goreleaser/二进制 smoke/签名）全绿；release.yml：
  `ci_green` → `build-and-push`（12 服务）→ `promote` → `verify-preflight` → `github-release` → `verify-artifacts` 全绿；
  Release 正文含本小节与「能力降级清单」。
- 本机：`wait-tag-ci.selftest.sh` 9/9；`release-notes-section.sh v0.18.2` 提取非空且含两必需小节；
  `validate-deploy-assets.sh` §17 无 errs；`changelog-fold-gate` offenders=0 stale=0。

### 破坏性 / 行为变更（升级前必读）

- **无新增破坏性变更**（相对 v0.18.1）：应用代码、HTTP 契约、部署清单结构逐字相同，仅版本字面量 `0.18.1` → `0.18.2`。
- v0.18.1 的《破坏性 / 行为变更》全部继续适用（空 `X-Tenant-ID` 归一 default、空 scope API key 拒绝、审批收紧、生产模式强制
  ApprovalRequired、`UNVERIFIED > 0` 发布回核判红、compose 默认 sql+MySQL 选主、`<pre>` 原型页退出导航、`displayDeviceIDs` 可选字段等），
  详见 `docs/release-notes.md` 的 v0.18.1 小节。

### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- **与 v0.18.1 相同**：8 个新接入服务的租户校验强度取决于 `<SVC>_JWT_SECRET` 是否注入；ABAC 全站强制默认未启用
  （`--abac-enforce` 空）；设备侧脚本路径 `evaluate` 仍显式 501；网关 RS256 凭证不授予用户身份（只作租户凭证）；设备数上限可降级为
  只观测（`--license-enforce-devices=false`）。
- **TD-60 未完全收敛（2026-12-29 口径）**：task 域 100% + 5 天窗未收口（legacy task 实现未删）；device 50% 切流窗口按 owner 12-29
  裁定顺延（P5 真实 7 日基线未归档 / staging 复核环境未就绪 / 三方签字未完成，D-4）；S5 device Go/No-Go 签字未完成（Issue #153 仍 OPEN）；
  ABAC M4 收尾归档（默认 off，S7 D0/D7 未启动）。
- **OpenAPI 496 条自动生成路径只保证「路由注册存在 + 方法/摘要」**：请求/响应 schema 未逐条补齐（旧 178 条为手写）；覆盖率 100% ≠ 契约完整。
- **canary/batch 状态回映对旧记录仍走设备反查**：12-29 之前的存量记录无 `displayDeviceIDs` 持久化；新建记录已修复（L2）。

## v0.18.1 — 2026-12-29 租户身份可验证性 + device/task 严格模式 + 网关 RS256 租户凭证 + AI 告警能力补齐 + 安全加固（D1–D8 / 空租户 fail-closed）+ 发布链门禁 + OpenAPI 全量覆盖

> **版本号说明**：本版按**补丁线**发布（owner 决定）。但需如实指出：`v0.18.0..main` 含
> **366 个提交**（2026-12-10 原冻结点 `0cf5f1fb` 前 160 个 + 2026-12-11~12-29 追加 206 个，含大量 `feat`），
> 按 SemVer 严格口径应为 **minor（v0.19.0）**。此处记 v0.18.1 是发布策略选择，不代表变更规模是补丁级。

本版是 v0.18.0（tag `v0.18.0`→`f4e08f2`，2026-11-07）之后 main 上的 **366 个提交**归版
（口径：`git rev-list --count v0.18.0..856f0688`，本版冻结点 `856f0688`；2026-12-10 原冻结点 `0cf5f1fb` 前 160 个 + 2026-12-11~12-29 追加 206 个）。
前四条主线是 2026-12-10 原冻结点前的归版内容，**2026-12-11~12-29 追加归版**见下节：

1. **租户身份可验证性（PR #226，`2fe0a811`）**——`pkg/tenant` 此前「`X-Tenant-ID` 有值就返回」，
   不验任何凭证；本版改为：头与 JWT `tenant_id` **同时存在且不一致时一律 403**，冲突不降级
   `default` 桶。device-svc / task-svc 由宽松 `Middleware` 改 `RequireTenant`，并拆 infra/api 分层
   （探针、`/metrics`、agent 自举路由留在校验之外，否则 Pod 永远 NotReady）；catalog 面不再
   接受 `?tenantID=` 自报租户。
2. **11 个服务 JWT 接线（PR #226）**——Helm `jwtEnvName` 从 3 个服务扩到 11 个。此前 8 个服务
   读 `os.Getenv("<SVC>_JWT_SECRET")` 但 chart 从不注入 ⇒ `authSecret` 恒空 ⇒ `RequireTenant` 的
   JWT 分支在生产中**永不可达**，只剩头信任。
3. **网关 RS256 租户凭证（PR #226）**——配置 `--jwt-public-key` 时，网关签发的 RS256 token
   可作为租户凭证参与交叉校验；**只取 `tenant_id`，`sub`/`roles` 丢弃**，不授予用户身份
   （产品决策 §1/§4.4：权限不得外移到网关）。
4. **AI / 告警能力补齐（本版 35 个 feat 的主要部分）**——LEVEE 投递支持 mTLS 客户端证书（#224）、
   相似告警去重（#233）、LOF 异常检测（#230）、PagerDuty 通道（#229）、容量预测（#228）、
   每租户 outbox 配额（#225）、副本切换 Proposal（#219）、告警处理结果展示（#223/#227）。

### 2026-12-11 ~ 12-29 追加归版（原冻结点 `0cf5f1fb` 之后合入）

- **空租户 fail-closed 归一（#369）**：`pkg/tenant.SameTenant` / `tenantguard.TenantSame` 把空
  `X-Tenant-ID` 归一为 `default`，收口控制面 + task-svc / device-svc / log-svc 共 132 处
  `TenantID != "" && ...` 的 bypass 写法；新增 `internal/gates` 防回流门禁（扫
  `internal/controlplane/**` 与 `services/**`，出现旧形态即红）。task-svc canary service 的
  三处租户校验同步改 `SameTenant`（#380）。
- **安全加固 D1–D8（#343 #359 #361 #362 #363 #364 #369）**：
  - 审批租户隔离统一（flow PUT/DELETE、request submit、approve/reject/cancel 全部走同一校验）；
  - 空 scope API key 创建拒绝（`platform.HasScope` 空 scopes 改 fail-closed，显式 `"*"` = 全权；
    迁移 048 / pg 009 把存量空 scope key 改写为 `["*"]`）；API key scope 必须来自权限目录；
  - human-only 审批（API key / 联邦入站 / 空 userID 均 403）与自审批拒绝（four-eyes）；
  - 生产模式任务创建全路径（single / batch / batch-exec / canary，本地 + task-svc 代理）强制
    `ApprovalRequired=true`，客户端只能升不能降；
  - compose 默认 task-svc 改 `sql` + MySQL 选主（D5 出厂配置分裂修复）；
  - coord-gate 严格校验 + selftest 接入 CI（D7）；tag 的 CI 全绿才发版 / `:latest`；
  - 死工件收口（D8）：删 `AcquireAIChangeLease`、`principal_type` 凭据推导、`<pre>` 原型页退出导航；
  - 控制面 5xx 不再泄漏原始 setenv 错误（#343）；`event-bus=kafka` 构造失败启动期 fail-fast（#339）。
- **发布链门禁（#371 #372）**：`wait-tag-ci.sh --pre-release` 消除 `verify-preflight` 与 `ci.yml`
  release job 的循环等待（标签 run 未完成时按已收敛 job 判定并提前暴露失败 job 名）；
  `verify-artifacts-ci.sh` 的 `UNVERIFIED > 0` 不再 warning 放行——一律判红并要求重跑；
  `rc != 0` 但 FAIL=0/UNVERIFIED=0 的异常汇总同样判红。
- **OpenAPI 全量覆盖（#370）**：新增 `scripts/openapi-sync.py`（纯 stdlib 扫描
  `internal/controlplane` 路由注册，支持 `HandleFunc`/`Handle` 与 `for _, t := range []string{...}`
  动态路由、方法推断与 doc 注释回退）；补全 496 条缺失路由（`docs/api/openapi.yaml` 674 paths /
  753 ops，653 注册全覆盖，旧 178 条逐字未动）；CI `build-test` 增加 `--check` 覆盖门禁。
- **TD-60 / D-1 代理收口（#347–#358 #366 #368 #373 #375 #378 #380）**：
  - 控制面 batch/canary 代理改走 task-svc（device→agent 翻译、batchStore 持久化、CanaryStore 接线）；
  - D-1 独立审计与修复：M1 `X-User-Id` 透传落到 `createdBy`/canary 审计 userID（仅无 token 身份时
    采信，token 身份优先）；L1 `maxRetries` 三入口透传；L2 `displayDeviceIDs` 透传 + 状态回映优先
    原始 deviceID（同 agent 多设备不再显示错设备）；L3 全失败批次本地回落记录在 task-svc 不可达时
    仍可查；Nit batch-exec 代理成功路径刷新队列深度指标；
  - device 真栈冒烟（MySQL 8 + Redis 7，#375）、task 真栈 Go/No-Go 冒烟 PASS=14、B1–B5 收口
    （B2 真栈 Playwright、B3 MySQL 门控 1244 pass/0 fail/18 skip、B4 文档漂移、B5 台账）；
  - 12-25 / 12-28 / 12-29 owner 决策落盘：T-2 收口点 ① + 切流窗口 A + device 关单；D-1 后软回退
    语义；**12-29 device 50% 切流窗口顺延**（P5 真实 7 日基线未归档 / staging 复核环境未就绪 /
    三方签字未完成，按 D-2(A) 不硬切，D-4）；
  - ABAC M4 收尾归档（默认 off、kill switch 保留）；S7 kill-switch 本地缩比预演；60min real-stack
    soak lab；规模化压测 1k/2k/5k（#355）；人工建议评估入口（#346）。
- **依赖与 CI**：#345 axios 1.21.0（CVE-2026-139876 HIGH）；brotli 1.2.8（GO-2026-6888）；
  #347 Race detector 超时预算上调；e2e-real Playwright 改用完整 Chromium 新 headless。

### 安全修复

- `pkg/tenant` 租户身份冲突拒绝（P1，PR #226）。
- 运行镜像包升级清除 HIGH CVE（#232）。
- 控制面租户鉴权 fail-open 收口（`39d85711`）。
- `secretcrypto` base64 改 `StdEncoding.Strict()`；`pkg/provision/install.go` 的 `advertise`
  参数加白名单（#205）。

### 破坏性 / 行为变更（升级前必读）

- **device-svc / task-svc 现在要求可验证的租户身份**（覆盖面最大的一条）：只发 `X-Tenant-ID`
  不带 Bearer 的调用方会收到 **403**。若走网关路径，需确保网关注入头的同时**携带凭证**，
  否则会被判冲突或缺失。
- **`X-Tenant-ID` 与 JWT `tenant_id` 同时存在且不一致时一律 403**：此前是头覆盖 JWT 或降级
  `default` 桶（静默放行）；现不再降级。依赖旧行为的调用方会开始收到 403。
- **catalog 面不再接受 `?tenantID=` 自报租户**：租户一律从已认证上下文取，查询参数不参与。
  直接拼 `?tenantID=` 调 catalog 接口的脚本会看到租户归属变化或 403。
- **`POST /api/v1/aiops/execute` 带 `autoExecute=true` 返回 400**：错误码 `auto_execute_removed`，
  替代路径 `POST /api/v1/aiops/propose`。该端点保留为**预检**（只裁决、不落任务），
  旧调用方得到明确失败而非静默降级。
- **模型给出的 `Safety.RiskLevel` / `RequiresConfirm` 只升不降**：模型把 high 写成 low 不得降级；
  模型说 low 也不能把确定性判定的高危降下来。命中禁止执行清单的命令**直接剔除**而非"标高危照发"。
- **必须同时下发 JWT Secret 到 8 个新接入的服务**（alert/config/log/portal/aio/gpu/runbook/incident），
  否则这些服务的租户校验只有头信任，等同未加固。
- 部署清单版本字面量已全部 = `0.18.1`（Chart.yaml / values-production 14 处 tag /
  gitops segment / 5 份 K8s deployment / compose / deploy 脚本），由
  `deploy/scripts/validate-deploy-assets.sh` 对账。

2026-12-11~12-29 追加的破坏性 / 行为变更：

- **空 `X-Tenant-ID` 不再等价于「跨租户 / 跳过过滤」**：控制面与 task-svc / device-svc / log-svc
  的租户比较统一走 `SameTenant`（空租户归一为 `default`）。省略租户头的请求被当作 `default`
  租户，不再能读到任意租户数据。
- **空 scope 的 API key 创建被拒绝**：`platform.HasScope` 对空 scopes 改 fail-closed（此前视为
  全权限）；存量空 scope key 由迁移 048 / pg 009 改写为显式 `["*"]`；新建 / 更新 key 的 scopes
  必须来自权限目录或 `"*"` / `group:*`。
- **审批决策收紧**：API key、联邦入站、空 userID 不得 approve/reject（仅人类身份）；自审批被拒
  （four-eyes）；审批 flow / request / history 全部走统一租户隔离。
- **生产模式任务创建全路径强制 `ApprovalRequired=true`**：single / batch / batch-exec / canary
  （本地 + task-svc 代理）客户端只能升不能降。
- **`UNVERIFIED > 0` 的发布回核不再放行**：`verify-artifacts-ci.sh` 有任一项核不上即判红并要求
  重跑（此前仅 warning）。
- **compose 默认 task-svc 存储改 `sql` + MySQL 选主（D5）**：默认出厂配置不再走内存 / 单机分裂。
- **`AcquireAIChangeLease` 已删除**；`<pre>` 原型页不再出现在导航。
- **task-svc batch-exec / canary 响应新增可选字段**：代理透传 `displayDeviceIDs` 时，响应项可带
  `displayDeviceID` / `displayDeviceIDs`（控制面代理会剥离后再对外返回）；直接调用 task-svc 未传
  该字段时行为不变。

### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- **8 个新接入服务的租户校验强度取决于 Secret 是否下发**：`jwtEnvName` 已在 chart 中配好，
  但若部署时未注入对应 `<SVC>_JWT_SECRET`，`authSecret` 为空 ⇒ 只剩头信任，**等同未加固**。
  验收时应确认这些服务的 Secret 实际存在，不能只看 chart 字段。
- **ABAC 全站强制未启用**：`--abac-enforce` 默认空（kill switch，不强制），只有显式配置
  `--abac-enforce-preset high-risk` 时才对仓库真实高风险路由定向强制。策略持久化、离线引擎、
  全站强制闸门仍未落地。
- **设备侧脚本路径的 `evaluate` 仍显式 501**：`buildABACScript` 对 `evaluate` 一律返回 501
  （防假 ALLOWED），由 `TestBuildABACScript_EvaluateIsExplicit501` 钉住。控制面 HTTP 路径
  （`POST /api/v1/abac action=evaluate`）已改为本地确定性评估（deny-overrides + 默认拒绝），
  但**设备脚本路径不可用**。
- **网关 RS256 凭证不授予用户身份**：`--jwt-public-key` 配置后网关 token 只作**租户凭证**
  参与交叉校验，`sub` / `roles` 一律丢弃（产品决策 §1/§4.4：权限不得外移到网关）。
  依赖网关 token 携带用户角色的调用方需改用其他鉴权路径。
- **设备数上限可降级为只观测**：`--license-enforce-devices=false`（默认 `true`）时超限不拦截，
  `/api/v1/license` 仍回显已用/剩余。这是给存量客户平滑切换用的应急开关，降级期间**配额不被强制**。
- **TD-60 尚未完全收敛（状态如实标注，2026-12-29）**：task 域 100% + 5 天窗未收口（legacy task
  实现未删）；device 50% 切流窗口按 owner 12-29 裁定顺延（P5 真实 7 日基线未归档 / staging 复核
  环境未就绪 / 三方签字未完成，D-4）；S5 device Go/No-Go 签字未完成（Issue #153 仍 OPEN）；
  ABAC M4 收尾归档（默认 off，S7 D0/D7 未启动）。
- **OpenAPI 496 条自动生成路径只保证「路由注册存在 + 方法 / 摘要」**：`scripts/openapi-sync.py`
  从路由注册推导，请求 / 响应 schema 未逐条补齐（旧 178 条为手写）；「覆盖率 100%」不等于
  「契约完整」。
- **canary / batch 状态回映对旧记录仍走设备反查**：12-29 之前的存量批次 / 灰度记录没有
  `displayDeviceIDs` 持久化，同 agent 多设备时仍按字典序最小设备回显（新建记录已修复，L2）。

## v0.18.0 — 2026-11-07 派发口鉴权收口（408 条写路由全绿）+ 注入面清扫（616→576）+ AI 预算真执法与租户隔离 + CI 镜像源换源（TD-89）+ CVE-2026-78661

本版是 v0.17.1（tag `v0.17.1`→`7315622`，2026-11-03）之后 main 上的 **110 个提交**归版（口径：`git rev-list --count v0.17.1..06b78c9`，含各 PR 的合并提交与分支提交，不含本切版提交自身；冻结点 `06b78c9`）。五条主线：

1. **派发路径的鉴权空洞收口**——`dispatchKafkaTask` / `dispatchFastDFSTask` 此前**只校验登录与租户、从不校验权限**，实测 viewer 能拿到 `202 + taskID` 且脚本确实下发；本版把这条面补成 `task:write`，并把棘轮门禁的统计口径跟到派发口（台账 284 → 0，已鉴权写路由 408/408）。按去注释后的调用点计，冻结点口径为 **599 个调用点 / 68 个文件**（各 CHANGELOG 块记的是该批时点口径，数字随其他线后续合入而变）。
2. **命令注入面清扫**——`shellQuote` 此前**只转义 `"`**，`$(id)` 会被 shell 真实执行；本版修掉这个静默失效（17 文件 / 269 调用点是该批时点口径，冻结点去注释后为 **374 处出现 / 20 个文件**），并把 cmd 语境、PowerShell 语境、Unix 语境分别落到可证的语义上（拒绝式校验 `ValidateCmdQuoted` 18 处 / `-EncodedCommand` + `QuotePowerShellSingle` / `QuoteDouble`），另配可复算的注入面盘点器。
3. **TD-97 AI 域**——预算从「只读展示」变成**真执法**；RAG / 提示词 / 知识库三处共享存储**租户化**；`/api/v1/ai/usage` 口径分租户 + 平台全量双门。
4. **交付链**——CI service containers 换公共镜像源（TD-89 B-min，runner 侧 digest 逐字对照相等）、`golang.org/x/net` 升到 CVE-2026-78661 的修复版本（10 个模块，许可证清单同步重生成）、kind 真集群冒烟与微服务探针回归门禁落地。
5. **SSE 首连丢事件修复**——`handleEventsStream` 此前**先写 hello 握手帧、后注册订阅**，客户端连上后立刻发布的事件会落在「尚未入册」的窗口里被 `publishEvent` 静默丢弃（客户可见：首连丢第一条事件）；本版把订阅注册提前到握手帧之前，并补一条**确定性**回归测试（修复前 2/2 必红、修复后通过）。

> **发布物由本提交切 `v0.18.0` 生成**：`internal/version.Version`、`Chart.yaml version/appVersion`、
> `values-production.yaml` 全部镜像 tag、`production-segment.yaml`、5 份 K8s 样例、
> `deploy-opsmesh.sh`、compose/`deploy.sh` 示例值、compose 渲染夹具、部署资产门禁夹具
> 已全部 = `0.18.0`（共 41 处字面量、14 个文件），由 `deploy/scripts/validate-deploy-assets.sh`
> 第 1 节与第 20 节对账；`release.yml` 的「标签 == appVersion」硬门禁保证 `v0.18.0`
> 只能压在与 `appVersion` 一致的提交上。
> **切 tag 顺序**：沿用 v0.17.1 的铁律——**等 main 推送 CI 全绿后才切 tag**，让 tag 构建成为
> `:<sha>` 的最后写者，避免「同一提交被 main 与 tag 各构建一次、后完成者覆盖」造成的假红。

### 破坏性 / 行为变更（升级前必读）

- **派发路径现在要求 `task:write` 权限**（覆盖面最大的一条）：`dispatchKafkaTask`
  （该批时点口径 465 调用点 / 50 文件）与 `dispatchFastDFSTask`（50 调用点 / 3 文件）此前只调
  `requireTenantContext`——校验登录与租户、**从不校验权限**；冻结点去注释后两族合计
  599 个调用点 / 68 个文件。实测（生产模式 + 真 JWT）：
  viewer `POST /api/v1/cache/deploy` 得 **202 + taskID**，响应体里的 taskID 对应的脚本确实下发。
  现改为 `requireProd(w, r, "task:write")` ⇒ **只登录、不持该权限的账号一律 403**。
  owner 裁决（2026-11-06）：**operator 保留运维执行面，viewer 不放开**。
- **17 条运维扩展路由的权限点统一为 `task:write`**（云托管 DB 6 / NoSQL·半结构化 5 /
  Apache 3 / Elasticsearch 3）：此前是任意已登录用户可调，现按上一条口径收口；
  这 17 条**无前端调用方**，属后端 API 面。
- **AI 预算从「展示」变成「执法」**：`internal/ai/gateway/gateway.go` 的 `Complete` 入口
  （路由后、限流前）按 ctx 租户判定越限即拒，错误文案
  `budget exceeded for tenant <id> (daily/monthly token limit reached)`；**provider 不会被调用、
  钱不花**。此前预算只是前端卡片上的数字。
- **`GET /api/v1/ai/usage` 默认口径改为本租户**：`?scope=all` 需同时满足①平台租户
  ②持 `platform:readall` 权限点，否则**静默降回本租户口径**（不报错，避免向非平台调用方
  确认「存在全量口径」这一事实本身）。依赖旧行为（任何持 `ai:read` 的人都能看到平台总量）
  的调用方会看到数据变少。
- **RAG / 提示词 / 知识库三处共享存储租户化**：键由裸 ID 改为 `tenant + \x1f + id`，
  增删改查与出口全部按租户收窄 ⇒ **跨租户可见的数据不再可见**。三处均为**进程内内存存储**
  （无持久化），旧的无租户前缀键数据不再可见，**升级或重启即清空**（不是数据迁移问题）。
- **命令注入面收口带来的输入收紧**（对调用方可见的行为变化）：
  - `windows-package` 的 `manager` 只允许 `auto/winget/choco/scoop`，其余一律 **400**；
  - `kill -SIGNAL` 的信号名只允许字母数字（≤16 字符），其余 **400**；
  - Windows 事件日志的 `level` 只允许字母与逗号；
  - `shellQuote` 现在真正转义 `$` / 反引号 / `\` ⇒ 此前含引号或元字符的过滤类参数
    （如 `ps` 的 grep filter）会被 shell 真实执行，**现在按字面量匹配**；
  - Windows 语境改为**拒绝式校验**（cmd 没有引号内转义语法），命中 `"` `%` `!` CR/LF NUL
    即拒，不再尝试拼转义。
- **CI service containers 换镜像源**：`mysql:8` / `redis:7` → `mirror.gcr.io/library/*`
  （两个 tag 的 manifest digest 已在 runner 侧与 Docker Hub **逐字对照相等**）。
  只影响本仓 CI 流水线，**不改客户镜像引用**，交付物的镜像名与 tag 口径不变。

### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- **AI 预算按部署形态区分**：dev/memory 部署仍是进程内口径（重启归零、多副本各自计数）；
  **SQL 部署在达到额度后跨副本阻断后续付费调用**：预检每次读取 SQL 最新预算，
  真实用量与告警去重经 `AddUsage` 事务行锁入账，越限响应也不会丢账；存储故障 fail-closed。
  真实 token 只能在 Provider 返回后得知，本方案不做估算预留，故不承诺并发在途请求绝不超额；
  保证的是越限用量如实记录、后续请求不再产生新消费。
- **RAG / 提示词 / 知识库按部署形态区分**：dev/memory 部署仍是进程内内存存储（重启即丢）；
  **SQL 部署已提供持久化、跨副本一致**（MySQL 迁移 038–040、PG 迁移 002）。RAG 按租户候选集精确余弦；
  知识库在完整受限候选集上做向量+BM25 混合排序；候选集超过 2000 显式报错。
  批量写入使用事务并校验 embedding 维度；提示词 SQL 故障返回 500，不伪装成 404/空列表。
- **TD-89 的 A 项（Docker Hub 只读 token）仍未配置**：匿名拉取配额的**根因未消除**；
  本版只把 CI 的 service containers 换到 `mirror.gcr.io`，Dockerfile 基镜像预热仍走
  TD-94 的有界重试。owner 配 `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN` 即可进一步收窄
  （代码接线早已在 main 上，零改动）。
- **digest 对照只能在 runner 上做**：开发机对 `docker.io` / `mirror.gcr.io` 均不可达，
  **本机无法复核 digest**；可复现入口是新增的 `mirror-digest-check` 工作流
  （`workflow_dispatch` 随时可跑，`ci.yml` 变更时自动复跑）。
- **kind 真集群冒烟需要 kind 环境**：无 kind 时只跑静态门禁；12 条断言覆盖 helm 渲染 /
  rollout / 探针 / 安装面，**未覆盖生产 CNI、HA 多控制面与非 443 端点依赖**。
- **微服务探针门禁查的是「注册面」**：12 个服务必须注册 `/health` 与 `/ready`
  （main.go 或 handler 层任一），**不等于运行期探针行为已验证**。
- **注入面盘点器是正则静态清单**：它给的是「候选面 + 语境分类（sh / cmd / powershell）」，
  **不构成「无注入」的证明**；本版复算残余 576 条候选中，绝大多数是已归编的正常
  `fmt.Sprintf` 拼接位，另有 2 条已备注的假阳性（Go 侧路径拼装行、调用侧白名单行）。
- **v0.17.0 的两批代拟账**（`a6c587c` / `632d29b` 的 41 条运维域路由）仍只有脚本下发证据，
  **没有真机 smoke**——本版未改变该状态。
- **K8s 生命周期三条动作仍是 501**（沿用 v0.17.0 / v0.17.1，真实现见立项书 M1–M3），
  本版无变化。

### 本版归版明细

- 归版块：25 个 `[Unreleased…]` 块（`[Unreleased-主题]` 变体一并折入），
  日期原地保留，标题统一标注 `[0.18.0]`。
- 归版时点补账：3 笔产品面 + 55 笔板面记账类「已进 main 但此前无 CHANGELOG 条目」的提交，按提交与代码事实
  代拟补记（块首明写是代拟；要更正请新开块）。
- 归版门禁（`deploy/scripts/changelog-fold-gate.py`）：`offenders=0 stale=0`。

## v0.17.1 — 2026-11-03 生产 NetworkPolicy 翻 true（外部出向显式 opt-in）+ 前端能力缺口第三批 + 发布链门禁两处修复

本版是 v0.17.0（tag `v0.17.0`→`ddec516`，2026-11-02）之后 main 上的 **22 个提交**归版。三件事：
把生产 NetworkPolicy 的默认由「关」翻成「开」，并把控制面外部出向做成安装方**显式声明**；
补齐前端「后端有 API / 页面无入口」的第三批缺口（AI 提示词管理、云资源列表与删除、RAG 检索/入库、
AI 网关健康状态条）；修掉两条发布物门禁自身的缺陷（v0.17.0 发布链红的根因）。

> **发布物由本提交切 `v0.17.1` 生成**：`internal/version.Version`、`Chart.yaml version/appVersion`、
> `values-production.yaml` 全部镜像 tag（14 处）、`production-segment.yaml`、5 份 K8s 样例、
> `deploy-opsmesh.sh`、compose/`deploy.sh` 示例值、compose 渲染夹具已全部 = `0.17.1`
> （共 41 处字面量、14 个文件），由 `deploy/scripts/validate-deploy-assets.sh` 第 1 节与第 20 节对账；
> `release.yml` 的「标签 == appVersion」硬门禁保证 `v0.17.1` 只能压在与 `appVersion` 一致的提交上。
> **切 tag 顺序**：本版严格等 main 推送 CI（含 `image`/`image-agent`）全绿后才切 tag——让 tag 构建
> 成为 `:<sha>` 的最后写者，避免第⑤项假红（v0.17.0 的成因，见文末更正）。

### 破坏性 / 行为变更（升级前必读）

- **生产 values 默认开启 NetworkPolicy**（`a8ab2a7`）：`values-production.yaml` 的
  `observability.networkPolicy.enabled` 翻成 `true`，并把外部出向改成「不声明就不放行」。
  - 控制面到外部 HTTPS（LLM 网关、告警 webhook、federation）默认**不放行**；安装方需在
    `observability.networkPolicy.controlplaneEgressExtra` 写整条 egress rule（默认值空，模板
    不含任何 `0.0.0.0/0` 字面量）。生产默认只开 443/TCP 且 `except` 三个私网段。
  - 微服务 `/metrics` 抓取来源需显式配 `observability.networkPolicy.metricsFrom`（默认空 = 不放行）。
  - 未按上述声明的安装，升级后相关外呼/抓取会被拦截——这是**行为变化**，不是缺陷。
  - kind(kindnet) 实测 14 条：cp→api.kilo.ai:443 由 BLOCKED 变 OPEN；cp→私网 443 仍 BLOCKED；
    内部矩阵（cp↔device/task、agent→device、cp/device→mysql 等）不变。
- **K8s 生命周期三条动作仍是 501**（沿用 v0.17.0，本版无变化；真实现见立项书 M1–M3）。
- **前端新增页面无破坏性 API 变更**：AI 提示词与云资源删除走既有后端路由（权限 `ai:write`/`cloud:write`）。

### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- **NetworkPolicy 的外部前提未在真实环境验完**：本版验证在 kind/kindnet 上；生产 CNI
  （Calico/Cilium 等）、HA 多控制面、非 443 端点的外部依赖（需安装方自补规则）均未覆盖。
- **TD-97 四件未接完的事**（AI/成本域收口后剩余）仍按 `docs/tech-debt.md` 标注，本版未改变。
- **v0.17.0 的两批代拟账**（`a6c587c`/`632d29b` 的 41 条运维域路由）仍只有脚本下发证据，
  **没有真机 smoke**——本版未改变该状态。
- **v0.17.0 的 Release 正文不是发布说明**（见下），本版不改写它；按 v0.17.1 升级即可绕开。

### 关于 v0.17.0 的发布链（更正）

v0.17.0 的 tag、14 个镜像（含 `.sig`/`.att`）与 5 个 Release 资产均真实存在、可拉取；但
`release.yml` 的 `github-release` 与「发布物回核」两个 job 因前置 job 红被跳过，Release 正文
停留在 goreleaser 的自动 changelog。红因是门禁自身两处缺陷（`--pre-release` 参数解析、
GHCR `tags/list` 1000 条截断），已在 `6a5364a` / `064fc00` 修复并带回归用例。**v0.17.0 的 tag
不改写**；正文是否更正另行裁决。

## v0.17.0 — 2026-11-02 K8s 生命周期假成功收口（对外改口 501）+ 云厂商真实调用 + 运维域广度扩展 + 前端覆盖/布局收官 + 迁移锁上限 + 鉴权接线收口

本版是 v0.16.0（tag `267a104`，2026-10-26）之后 main 上的 **250 个提交**（截至冻结点 `31b8394`）归版。主线三件事：
把「对外宣称成功而实际零动作」的面向用户改口（K8s 生命周期升级/回滚/证书轮换 → 显式 501、
前端入口置灰）；把运维面从「只有查询」推进到「云厂商资源有真实写操作、21 域有执行模板」；
把前端「后端有 API / 页面无入口」的覆盖缺口闭合，并收编跨页重复样式。

> **发布物由本提交切 `v0.17.0` 生成**：`internal/version.Version`、`Chart.yaml version/appVersion`、
> `values-production.yaml` 全部镜像 tag（14 处）、`production-segment.yaml`、5 份 K8s 样例、
> `deploy-opsmesh.sh`、`compose`/`deploy.sh` 示例值、compose 渲染夹具已全部 = `0.17.0`，由
> `deploy/scripts/validate-deploy-assets.sh` 第 1 节与第 20 节（版本字面量全等 + 下限计数）对账；
> `release.yml` 的「标签 == appVersion」硬门禁保证 `v0.17.0` 只能压在与 `appVersion` 一致的提交上。

### 破坏性 / 行为变更（升级前必读）

- **K8s 生命周期三条动作从「假 202」改为显式 501**（`a554697`，裁决单 ①A 项）：
  `POST /api/v1/k8s/lifecycle/upgrade|rollback|cert-rotate` 此前先回 202，再由纯内存状态机把
  `phase` 一路推进到 `Completed 100%`，集群侧什么都没发生（企业前端 `K8sLifecycleView` 真的在调它）。
  现在统一返回 `501 {"error":…, "code":"ERR_NOT_IMPLEMENTED"}`，响应体不再有 `phase`/`progress`，
  **也不再登记任何作业记录**。依赖 202 + 轮询 `/upgrade/status` 的自建集成必须改判。
  同包内 `upgrade/plan`（真跑 `kubeadm upgrade plan`）、etcd 备份/恢复、节点扩缩容三条真执行不变。
  真实现另立项目：`docs/design/k8s-lifecycle-execution-charter.md`（M1 升级 / M2 回滚 / M3 轮换 +
  `lifecycle_jobs` 持久化，8–12 人日）。
- **成本配额的返回契约与拦截语义变了**（`0d290fd`/`7f9ab3e`）：`RecordUsage` 由 `*BudgetAlert` 改为
  `[]BudgetAlert`；日/月告警各自独立成条且同窗口同档只发一次；`ok=false` 改绑**硬上限**
  （越过告警阈值只通知，打满额度才拦）。`TokenBudget` 新增 `Timezone`（IANA 名，默认 UTC，
  非法时区名 400 且不落库），窗口按租户时区的**自然日/自然月**切（此前「日」是滚动 24h）。
  全仓除测试外无生产调用方，故对外无静默破坏。
- **前端有 15 个文件的元素首次获得样式**（CSS 收编第 7/8/9 批，`24a56a5`/`370e214`/`0a216d7`）：
  `.status-pill` 基类、`.entity-form`、`.tag` 胶囊、`.metric-value` 等此前在部分页面渲染成
  「无形状的文字」，收编后按范式获得胶囊/纵排/字号。这是范式收敛的预期效果，逐项清单见
  `docs/ui-design.md`「剩余族范式定稿」节。两处刻意保留的设计改了类名以显式化：
  SystemOpsView 的无底 token 式标签 → `.tag--plain`、TraceView 的描边式 → `.tag--outline`。

### 能力增量

- **云厂商资源写操作落地为真实 HTTP 调用**（`ce1e8ee` aws SigV4 / `ab0c6f5` azure OAuth2+ARM /
  `c10c360` huawei SDK-HMAC-SHA256 / `3588925` tencent TC3-HMAC-SHA256 / `0f0cf67` volcengine /
  `92ebf14`+`9c17a33` aliyun 补齐）：`CreateResource` / `DeleteResource` / `SyncTags` 六家实现，
  取代此前只有查询的 stub。
- **运维域广度扩展**（`5c6f3af`/`c0234bc`/`3a5cc4c`/`828ce92`）：K8s 扩展资源 15 类
  （NetworkPolicy / IngressClass / StorageClass / PDB / ServiceAccount 等）、`os_ext_ops.go`
  OS 运维（用户/磁盘/挂载/网络/SSH 互信/定时任务/日志轮转/开机项）、Docker compose/网络/卷/
  调试/私有registry、Oracle 全生命周期（含 RAC 脚本）、网络厂商交换机、Apache httpd / Tomcat /
  Jetty / OpenResty / Nginx、硬件 BMC 与机柜、国产信创与向量/图/OLAP/时序/MQ/缓存/ELK 目录。
- **前端覆盖与布局**（`3562ec4`/`3381af2`/`f229ccb`/`5a6e157`）：181 条「后端有 API / 前端无入口」
  缺口闭合；38 条「有页面无入口」的路由全部进侧栏（侧栏改由路由表单一定义）；PageShell 骨架
  迁移 78 页（豁免 82 → 3）；全站裸 `<button>` 收编为 `Button` 组件；i18n 键差 45 → 0 并新增
  双语键覆盖守卫 `src/i18n/naked-keys.test.js`（98 视图/组件 × zh/en 全量核验）。

### 缺陷修复（客户可感知的部分）

- **已退役设备可被复活**（`625efd7`）：`UpdateDevice` 的 UPDATE 追加 `AND retired = false`，
  并修掉「同值更新被误判 NotFound」；真库 2/2 复现。
- **K8s 生命周期 9 条路由此前匿名可达**（`a3e5f87`+`f88477d`）：接入 `k8s:read` / `k8s:write` 鉴权，
  匿名请求现返回 401（回归用例 `internal/controlplane/k8s_lifecycle_auth_wiring_test.go`）。
- **升级状态接口的 data race**（`d698004`）：`GetStatus` 返回快照副本，消除响应序列化与后台推进
  并发读写同一结构体。
- **portal-svc 配额响应的 JSON 键笔误**（`820598b`）：`GET /quotas/{id}/usage` 的
  `storage_gd`/`used_storage_gd` → `*_gb`，并按对外契约钉住（反向断言旧键不再出现）。
- **迁移 DDL 不再无限期挂住目标表写入**（`9bc25aaf`，升级演练建议二）：`runMigrations` 设 MDL
  等待上限 15s，漏网长事务会给出明确报错而不是静默挂一小时；接线由变异用例守（`6a9f9be`）。
- **升级库与新装库结构不等价**（`199fc11`）：迁移 030 收敛 `approval_required` 列定义。
- **AI 网关三处真缺陷**（`5b829a7`/`9a4d833`）：未配置限流被按「零令牌」处理 ⇒ 该提供商每次请求
  都被拒；语义缓存键把 `["a","bc"]` 与 `["ab","c"]` 撞成同一键 ⇒ 会把**另一个请求的答案**当命中返回；
  提供商选择在无匹配路由时按 map 随机顺序挑厂商。另：多字节 UTF-8 截断改按字符边界回退。
- **月度额度用满后永久超预算**（`86ae276`）：`RecordUsage` 只重置每日计数，`UsedMonth` 只增不减 ⇒
  补自然月重置；改额度不再顺带抹掉已发生用量。
- 其余：Ascend GPU 指标解析「成功才赋值」并修掉小数截断（`0814a60`）、log-svc 生产入口接上
  tenant_id 校验（`4aa067c`）、operator `reconcileDelete` 摘序缺陷 + HelmRelease.Values 深拷贝
  （`dc6a481`/`09cd856`）、device-svc 回出 store 分配的关系自增 ID（`bc7f20e2`）、CMDB 进程探测
  超时兜底（`a644647`）。

### 供应链与门禁

- **go-jose/v4 4.1.4 → 4.1.6**（`410b8b2`）解掉发布链 Trivy 阻断；依赖许可证清单重生成
  （`105a57c`），并补上交付物缺的两条供应链证据：npm 义务清单 + 镜像 OS 包清单（`edee8bb`）。
- **零测试包批量补齐**（约 20 笔 `test(...)` 提交）：7 服务 `pkg/config`、五服务领域模型与
  gRPC 适配层、`platform/ssh`（进程内 SSH 服务端覆盖连接池）、`approval` 状态机 6 组、
  `knowledge`、`internal/version`、`controlplane/enterpriseui`、`gpu-svc/cache`、`config-svc/models`、
  `log-svc/internal/store`、`cloudprovider/types` 与工厂 stub。多处用例以**变异反证**钉住契约，
  并如实登记「删掉显式校验也不会转红」的那类（embed.FS 自身拒绝穿越路径，属纵深防御）。
- **CHANGELOG 归版判据（门禁 §16 / `changelog-fold-gate.py`）**：本版把 4 个 `[Unreleased]` 块
  （2026-10-25 / 10-27×2 / 10-30）归入 `[0.17.0]`，并按「块一旦归版必须删行」的纪律删除
  `deploy/scripts/changelog-fold-exempt.tsv` 里那条 2026-10-25 的豁免登记 ⇒ 现网复算
  `released_max=2026-10-30 unreleased=0 exempt=0 offenders=0 stale=0`。

### 归版时点补入（2026-11-02 冻结点；版本号定齐之后才落 main 的那批）

- **微服务 NetworkPolicy 落地 + 「加固开关必须显式表态」门禁**（`63d5619`/`37bcb9f`/`fd06ab7`，
  随后 `ea3a529`/`2b3524d`/`7adfd86` 补齐 svcproxy 与自举出向、metrics 改为显式 `metricsFrom`，
  并补真实 CNI 回归矩阵）：按 `.Values.services` 逐服务渲染 Ingress/Egress，**默认全关 ⇒ 存量安装零变化**；
  生产 values 必须先对 `networkPolicy.enabled` 显式表态并写理由才放行门禁（沉默继承不再算通过）。
- **鉴权能力「写了必须有人接」门禁**（`797a5e5`/`76002bb`）：扫导出的鉴权 API 调用点，**零调用点直接判红**
  并进豁免台账（首跑揪出 5 个；其中 `pkg/auth` 备好的整套服务间鉴权中间件实际只被一个符号用到）。
- **G1 匿名路由收口第二/三批**（`8c3e449`/`8e9626c`/`029ce20`/`bb4a0fa`/`50d1bfe`）：AI 网关 11 条、
  知识库 8 条、成本 8 条、AIOps 6 条接上鉴权（33 条，连同上一批 22 条）；权限目录补
  `aiops/knowledge/cost/flux` 四族 8 点——`flux` 此前缺失使 `/flux` 对**含 admin 在内**的全部角色恒 403；
  cost 族的 `tenantId` 改以**已验签上下文**为准（只改 `?tenantId=` 不再能读/改别家预算）；
  另加「从源码扫权限点」的第二层守护与前端 `router-perms` 一致性守卫。
- **运维域再扩 41 条路由**（`a6c587c`/`632d29b`）：Apache 七件套、数据库扩展 10、硬件 6、netsec 6、
  网络厂商 5、缓存/搜索/向量/MQ 7，形态为**生成脚本 → `dispatchKafkaTask` 下发**（返回 `202 + taskID`）。
- **前端端点契约守卫**（`60ddb74`）：修 6 处 method/path 错配，并把「前端声明的 method+path 必须能在后端
  路由表解析」做成 `endpoint-contract` 用例。
- **存量库升级演练复跑到迁移 030**（`9a73dc3`）：水位 **23 → 30**、`PASS=9 FAIL=0`，明细见
  `docs/upgrade-rehearsal-2026-10-27.md` §9。
### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- **K8s 升级 / 回滚 / 证书轮换 = 501 未实现**（本版刻意改口，不是回归）。真要执行集群改动，
  目前可用的是 `upgrade/plan`（只读计划）与 etcd 备份/恢复、节点扩缩容三条。
- **上述三条真执行仍有三项已知风险未消**（立项书 §风险）：节点扩容的 `joinCmd` 由请求体直传
  SSH 执行、etcd 恢复无二次确认与快照校验、生命周期作业只存内存（重启即丢，不可审计）。
- **成本配额仍是只读展示**：`RecordUsage` / `IsOverBudget` 在生产代码里零调用方（grep 只命中
  `internal/cost` 与其测试），计数器仍在内存、重启归零。计量挂点在 `internal/ai/gateway.Complete`
  出口、执法挂点在请求入口，属 P1。前端与 `docs/api-reference.md` 不得把它描述成已生效的额度控制。
- **21 运维域是广度覆盖，深度不齐**：「一键部署」「安全加固」类端点多为 shell 模板下发，
  各域判据以 handler 注释与 `ops_validation_test.go` 为准；上生产前在演练环境按域过一遍 smoke。
- **auth 域切流机制就绪但未执行**；gpu/portal 双轨未下线；device 域 netsec/federation 未下沉
  为新服务（TD-60 阶段 2 遗留面）。
- **前端部分页面的元素本版首次获得样式**（见上「破坏性」第 3 条）：观感会变，属预期；
  刻意排除的 54 个选择器（`.card h4`、`.field input` 等）仍未收编，待逐域迁移到 `ui/Input`、
  `ui/Tabs` 组件。


- **本版新增的 41 条运维域路由只有「脚本下发」证据**：Apache 七件套 / 数据库扩展 / 硬件 / netsec / 网络厂商 /
  缓存搜索这些域**没有真机 smoke**，`202 + taskID` 只代表任务已下发，不代表动作成功；上生产前按域在演练环境过一遍。
- **NetworkPolicy 的三项外部前提未在本版验证完**：独立命名空间的 kube-prometheus-stack 抓取、服务间互调矩阵、
  备份 CronJob 路径；因此生产默认仍是 `networkPolicy.enabled: false`（显式表态 + 翻 true 的前置条件已写进
  `values-production.yaml` 注释，翻默属现网变更）。
- **TD-97 登记的四件「没接完」**（详见 `docs/tech-debt.md`）：预算仍只读展示（`RecordUsage`/`IsOverBudget`
  生产零调用方、计数器在内存）；AI/知识域共享存储**无租户维度**（RAG 文档与提示词模板是全局单份）；
  `GET /api/v1/ai/usage` 是网关级累计、不分租户；管理员跨租户视图缺一条平台级权限。
- **`a6c587c` / `632d29b` 的条目由 qoder 代拟**（归属方 kilo 未在板上补账）：深度口径以
  `internal/controlplane/*_ext_ops.go` 的 handler 注释与测试为准；如有更正请新开块，已发布块不回改。
---

## v0.16.0 — 2026-10-26 运维能力扩展 P0-P7 + AIOps/监控/GitOps/联邦/链路上线 + 发布链复用件（TD-95）+ 协作板 v2

本版把 v0.15.0 之后已在 main 上积累八天的**两批大变更为一版**：一批是客户可见的能力增量
（21 运维域 / AIOps / 链路查询 / GitOps / 多集群联邦 / 基础设施监控），一批是发布链与协作面
的工程收口（TD-95 复用件、演练缺陷修复、协作板 v2）。**本版没有破坏性 API 变更**；
可直接按同一部署形态滚动升级。

> **发布本身（2026-10-26 回填，客户会直接撞到）**：tag `v0.16.0` 压在发布提交
> **`267a104`** 上并已上线：GitHub Release `2026-10-26T00:00:44Z` 发布、**assets=5**
> （`opsmesh-0.16.0-linux-amd64.tar.gz` 20.2MB / `-arm64.tar.gz` 17.9MB / 两份 SBOM json /
> `checksums.txt`）。发布链 run `40246622967` 全绿——12 服务镜像 build→promote、
> `github-release`、**「发布物回核」等 tag 的 ci run 收敛后自验通过**（TD-95 机制第二次实战）。
> 产物自查仍是一条命令：`deploy/scripts/verify-release-artifacts.sh 0.16.0`。

### 客户可见的能力增量（按能力表验收时逐条对照）

- **运维能力扩展 P0-P7（21 域，约 105 个新 REST 端点）**：K8s 一键部署 / 包管理 /
  中间件 / 数据库 / OLAP / 时序 / 向量 / 图 / 负载均衡 / 对象存储 / Harbor / 监控兼容 /
  Kernel / 安全（14 条 CIS 基线修复映射）/ 虚拟化 / Ansible / SSH 互信 / NTP / DNS /
  文件共享 / 环境。架构统一为「查询走结构化 API、执行走 shell 模板下发」，参数白名单 +
  5xx 不回吐内部错误；企业前端新增 `/infra-console` 运维台。**注意**：这是广度覆盖——
  各域深度以 handler 注释与 `ops_validation_test.go` 的判据为准，未宣称的功能不要按已交付用。
- **AIOps 上线**：告警规则触发自动根因分析、修复生成下发 agent 执行、SSE 推送前端展示；
  `--aiops-*` / `OPSMESH_AIOPS_*` 配置旗帜；模拟数据源在 `/ready` 与响应体如实标注。
- **可观测与 GitOps**：Jaeger/Tempo 链路前端查询 + 告警 trace 关联；Flux GitOps 仪表盘；
  多集群联邦设备分页/检索；基础设施监控 GPU + 环境依赖采集与阈值预警。
- **TD-60 task 域收口**：灰度/批次记录落库（此前 SQL 模式重启即丢）；同库部署下
  `task_results` 异形表的补列收敛；切流 runbook 与冒烟脚本就位（auth 域切流执行仍未开始，
  属遗留待办、非本版新增债务）。

### 发布链与协作面（工程侧）

- **TD-95 收口**：镜像发布 job 抽成 reusable workflow（`_publish-image.yml`）并在 main
  真 runner 验绿；「发布物回核」的等待改判可判定收敛后首跑即绿（v0.15.0 实证）。
- **演练缺陷修复两批**：切流后业务面全挂（令牌按用户名回落）与主动改密 502（body 还原）；
  §3.6–§3.8、可见性三件、§3.12（operator 补三个作业动词——RBAC 矩阵细化）。
- **协作板 v2**：多线名册（kilo=lead）+ `docs/CLAIMS.md` 单一日志 +
  DISPATCH/BLOCKED 层级语义 + 门禁脚本时序重放；原硬编码本机路径已删。

### 供应链与门禁

- 归版判据（门禁 §16）本版复算通过；豁免账本版无新增豁免需求（全部块随本版发货）。
- CI 门禁三红（lint 429 处 / 包数同步 / smoke 反模式）10-18 修复后 13 腿全绿；
  前端防火墙规则删除功能落地（`705994d`）。

### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）

- 21 运维域的深度按域不齐，「一键部署」「安全加固」馒头类端点是**模板下发**而非全自动验证；
  生产用前在演练环境按域过一遍 smoke。
- auth 域切流（名册/搬号）机制就绪但未执行；gpu/portal 双轨未下线。
- device 域 netsec/federation 未下沉为新服务（TD-60 阶段 2 的遗留面）。

---


## v0.15.0 — 2026-10-13 发布链"回核"改判收敛 + 404/权限/审计面收口 + auth-svc 契约字段名对齐

本版做的是**把已经声称成立的东西补上最后一段证据**：发布链的「发布物回核」从"固定秒数猜产物该到了"
改成"按 tag 的 `ci` run 终态判收敛"；模拟用户演练抓出的 404 / 权限 / 审计三处裂缝全部收口；
auth-svc 与单体的契约字段名对账到同一份规范。**无破坏性变更**，但发布链自身的行为变化与三处
行为变更值得读下面两节——**本版自己的发布链就是新回核逻辑的第一次真实受检**。

> **先说发布本身（2026-10-13/14 回填，客户会直接撞到）**：tag `v0.15.0` 压在发布提交
> **`5eba13f`** 上并已上线：GitHub Release `2026-10-13T17:22:00Z` 发布、**assets=5**
> （`opsmesh-0.15.0-linux-amd64.tar.gz` 19.6MB / `-arm64.tar.gz` 17.5MB / 两份 SBOM json /
> `checksums.txt`）。**发布链的「发布物回核」job 首跑即绿（29m14s）、无任何人工重跑**——
> 这 29 分钟里它正按新逻辑等 tag 触发的 `ci` run（当时排队 30+ 分钟）收敛到终态再验产物，
> 即 **TD-95 的交付判据就在本版自己的发布上实证成立**。产物自查仍是一条命令：
> `deploy/scripts/verify-release-artifacts.sh 0.15.0`。

### 破坏性 / 行为变更（升级前必读）

- **无破坏性变更**：API 无删除、无 schema 变化、无配置键重命名。
- **行为变更｜404 响应统一为 JSON 信封**（含 catch-all 缺页；此前是纯文本 `404 page not found`）。
  ⇒ 若有脚本按纯文本解析缺页响应，升级后需改读 JSON（`{"error":"not found","path":…}`）。
- **行为变更｜登录/注册/刷新响应新增 `permissions` 字段**（此前恒 null；前端侧栏/操作门控的
  唯一数据源，缺它侧栏全线隐藏）⇒ 纯新增，老客户端不受影响。
- **行为变更｜"已认证但被拒"的 403 开始写审计**（动作 `authz_denied`，含权限点与目标路径；
  401 刻意不记以避开扫描器噪音，query 串永不入账）⇒ 消费审计流的报表/告警会多出这一类事件。
- auth-svc（双轨对侧）用户字段名以单体契约为规范名（`roleIDs` / 请求侧 `role_ids`），
  旧拼写保留为**过渡别名**（只增不减）⇒ 直接对着 auth-svc 编程的调用方不会断；这就是"切换即裂"
  的裂缝（含"改角色被静默忽略"那条）被提前收口的意义。

### 缺陷修复（本版内已闭，逐条证据在 `CHANGELOG.md` 的 `[0.15.0]` 明细块）

- 模拟用户演练 **A3/B1/B3/B4**：授权拒绝入审计链 / `device-sim` 不再假成功 / 404 统一 JSON /
  登录响应补有效权限。
- 模拟用户演练 **F6**：auth-svc 契约字段名收口——修复前改号 `PUT` 只认旧拼写，前端发 `role_ids`
  会被**整段静默忽略**（200、字段没动），切流后会变成"改角色不生效"的幽灵问题；已修 + 5 条守卫。
- **发布链「发布物回核」三处收口**：③ 的凭证缺陷（step 未注入 `GH_TOKEN`，把"门禁没凭证"说成
  "Release 不存在"）/ 等待改可判定收敛（`wait-tag-ci.sh`：0 成功、1 终态失败即判红并给 run 链接、
  2 未知不判红）/ 两套判据自测（7 例 + 4 例）与门禁 §17 接线断言。
- **TD-96**：归版判据抽成可执行脚本 + 归版豁免账（§16"日期代理"的假阳性收口，本版归版即其首用）。
- **TD-94**：Docker Hub 限流的有界重试 + 五处预热接线（构建期 429/5xx 假红不再牵连"与提交无关"的判红）。

### 供应链与门禁

- 门禁第 17 节新增：回核与 `wait-tag-ci` 两条判据的**自测必须接线且真跑一次**（"判据存在但没人跑"
  是 TD-62 的老病）。
- `internal/gates` 加固两条判据：`||` 后接 `grep -q` 也按管道判红（探测器不为写法开后门，实测抓
  过一次）；夹具类自测要 `unset -f` 掉继承进来的同名函数（CI 的 helm 函数遮蔽实测抓过一次）。
- 归版判据自测 10 例（含两处变异）与两套发布链判据自测悉数进 CI `build-test`。

### 能力降级清单（本版如实标注；按能力表验收时请跳过这些或先确认前置）

- **auth 域切流未执行**：机制面（名册 / 分端点裁决 / 搬号 job / 回退链）早已就绪并经真进程验证，
  但**按批次切换尚未开始**；运行材料（runbook + 批次 0 演练台 + 模拟用户环境台）本次补齐并
  实机试跑通过。真实用户名单不可得的现实下，本仓改以**模拟用户团队**承担批前演练
  （见 `docs/sim-user-drill-findings-2026-10-12.md`）。
- **发布链的跨 workflow 竞态仍在**：`opsmesh-binary` / `opsmesh-agent` 镜像与 Release assets 由
  `ci.yml` 的 tag 腿产出；`wait-tag-ci.sh` 已把等待改成"判收敛"，但若该 `ci` run 长于等待上限，
  回核仍会走"等满"硬红（方向①＝把两条腿并入同一 needs 图，未做，见 TD-95 行）。
- 插件宿主默认不启用 / `alert-svc` gRPC 面默认无鉴权（opt-in）/ 三域双轨开关默认全关 /
  `--multi-schema` 每租户首访承担整段 DDL / 存量升级迁移预算（以上同 v0.14.0，未变）。
- 告警外发的渠道仍只有已接的两类来源，跨副本一致性未验（同 v0.14.0）。

### 本版可复核的验证证据（都带观测量，不是静态结论）

- tip `7b7d0ab` 的 CI run `38401987879` = `completed/success`，**12/12 全绿**（含 `security` 2m15s
  与 `image` / `image-agent` 两条；`Race detector` 28m9s 无竞态）。
- 部署资产门禁整跑 `PASS=79 FAIL=0 SKIP=1`；归版账目 `released_blocks=157 unreleased=0
  offenders=0 stale=0`（8 块随本版归版；豁免账三行按"过期即删"纪律删除）。
- 版本源点位随本版整体前移：**14 个文件 41 处**（逐处「预期命中数」断言脚本完成；历史叙述里的旧版本号
  与 `internal/helm/catalog.go` 里 MetalLB 的 chart 版本 0.14.0 **刻意没动**）。
- 两套判据自测实测：`wait-tag-ci` 4/4、`verify-release-artifacts` 7/7（含 CI 形态 helm 函数遮蔽的
  复现用例）；**实弹**：`wait-tag-ci` 对真实 v0.14.0 的 tag run 收敛 `rc=0`、对无对应 run 的 sha
  如实 `rc=2`。
- 模拟用户环境台实机：`sim-users.sh start --agents 1` → `status`（健康 200、**设备数 1**——
  agent 经 gRPC 注册的设备在默认租户视图可见）→ `stop` rc=0。

## v0.14.0 — 2026-10-13 三域双轨走到"能按批切、能回退" + 两个巨型父包下沉 + 凭据面收成一条口径

三件事：把 TD-60 的三域双轨从「能接通」推进到「能按批切、能回退、出事能定位」；把 `internal/store` 与
`internal/controlplane` 两个巨型父包按域下沉；把凭据与告警外发收成一条口径（引用格式优先、渠道单一来源、
形状判断只剩一份）。本版**有两处客户会直接感觉到的行为变化**，都在下面的「破坏性 / 行为变更」里，读它再升级。

### 先说发布本身（客户会直接撞到）

- **tag `v0.14.0` 已于 2026-10-13 生成并落地**：annotated tag 对象 `111be72` → 发布提交
  **`f4968bb01f8793df4b2ca550dde6e2a7b1e104ad`**；GitHub Release 发布于 `2026-10-13T02:40:04Z`、
  **assets=5**（本版正文由发布链从本小节自动抽取，含「破坏性 / 行为变更」与「能力降级清单」，6208 字符）。
- **产物已独立回核**（本机跑 `deploy/scripts/verify-release-artifacts.sh 0.14.0`）：
  **`PASS=8 FAIL=0`、退出码 0**，其中第 ⑤ 项 **14/14** 个镜像的 `:0.14.0` 与发布提交 tag
  指向**同一个 manifest digest** ⇒ "提权是 registry 侧改标，不是重新构建了一份没被扫描过的东西"
  这条主张第二次拿到外部事实旁证；另有 14/14 配齐 cosign `.sig` 与 `.att` 证据链，
  chart 渲染出的 14 个镜像引用全部真实存在（不再有 §32.9 那类"钉了 chart 却没有镜像"）。
- **发布链「发布物回核」job 红过一次——红因是门禁自身的缺陷，不是产物缺失**（2026-10-13 晚更正初判）：
  run `38335486330` step 4 当时报 `PASS=2 FAIL=6 UNVERIFIED=2`，初判写成"等待值不够（CORE_WAIT 定小了）"，
  当晚复查**推翻**——真实红因两条：① 回核 step **从未注入 `GH_TOKEN`**（Actions 不会自动把
  `GITHUB_TOKEN` 放进环境），`gh` 无凭证 `exit=4`；② 脚本第 ③ 项把**任何**非零退出都写成
  「Release 不存在」，而这句不在等待循环的竞态集合里 ⇒ **45 分钟等待预算第一轮就被自己掐掉**。
  两条都是门禁缺陷，与产物无关：等 tag 触发的 `ci` run（`38335486341`，13 条 job 全绿）收敛后，
  本机重跑同一脚本即得上面的 `PASS=8 FAIL=0`——修复当天再次实弹复验，仍为 `PASS=8 FAIL=0`。
  修复已落地（注入 token + ③ 三态分诊 + 等待改按"tag 的 ci run 到终态"**可判定收敛**）；
  本版 tag 那次的红报保持历史原样（tag 的 workflow 取自 tag 提交，修复对下一次 tag 生效）。
  ⇒ **客户侧动作**：拉镜像前若在 Releases 页看到那条历史红 job，判断依据是 `:0.14.0` 是否真在
  GHCR（`PASS=8` 说明在），而不是那个 job 的色块。（该页正文是发布时快照，本段更正落在仓库文档内。）
- **本版发布提交之后落地的改动不属于 v0.14.0**：`087a9bd`（A3 授权拒绝入审计链）在 tag 之后进 main，
  归下一版。它的 CI 在打 tag 那一刻还没跑完 ⇒ tag 落在此前唯一被 12 条 job 验绿的提交上是**结果正确**，
  但**过程不合规**——这件事记在 `docs/COORDINATION.md` 第七十则，不事后抹平。

### 破坏性 / 行为变更（升级前必读）

- **破坏性｜`secrets` 表不再接受明文值**：写入路径经 `model.RequireSecretReference`
  （`internal/store/model/secretref.go:26`）校验，非 `${provider:key}` 形态一律拒绝并返回错误；
  memory 与 sqlstore 两个后端各调一行（`internal/store/memory/memory_secret.go:72`、
  `internal/store/sqlstore/sql_secret.go:68`）。错误信息**只报收到多少字节，不回显值本身**。
  存量明文**不阻断启动**——只在启动时告警点名 key（`internal/controlplane/server_secrets.go:345` 的
  `warnPlaintextSecrets`），把"该迁移"变成可观测事件。
  ⇒ 如果你有用明文往 `secrets` 写入的自动化/脚本，升级后那一步会开始失败；改法是凭据进
  `--secret-provider`（env/file/vault，见 `docs/security-mechanism.md` §6.2）后写引用。
- **行为变更｜告警自动外发第一次真正生效**：此前 M2 告警规则的聚合通知走 `notify.Notifier`，而两处生产构造
  都没有注入渠道 ⇒ `sendToAll` 在 `len(channels)==0` 时直接返回 nil，**一条都不会发出，也不报错**。
  本版接上单一口径（`internal/controlplane/alert_channels.go` 的 `buildNotifierChannels` / `newAlertNotifier`），
  `deliverAlert`（`:124`）还会按规则遍历 UI 里配的渠道（`:141`）。
  ⇒ "配置文件与前端通知页里配好、但一直没动静"的渠道，**升级后会开始真实外发**；构造期仍过 SSRF 校验（`:52`），
  但这是"以前不会发生的事现在会发生"，请先把渠道目标确认成你自己要的。
- **行为变更｜预置账号的公开弱口令被随机替换**：内置 `admin` 首登必须改密，预置 `operator`/`viewer`
  的出厂弱口令被替换为随机口令并**直接不可登录**（要用就以 admin 重建）。老环境里靠默认口令登进去的习惯，
  升级后不再成立。
- **行为变更｜CMDB 检索的召回口径回到 `LIKE`**：实测证明任何形态的 `MATCH` 都不等价于 `LIKE`
  （两字符查空、子串丢行），所以召回改回不漏的一侧（`docs/tech-debt.md` TD-91 行）。
  ⇒ 升级后"搜两个字符什么都搜不到"这类现象消失；全文索引与迁移 020/021 原样保留，**没有改迁移文件**
  （校验和按内容算，改文件会让存量库校验失败）。
- **行为变更（修复带来的）**：MySQL 后端下 `GetK8sCluster` 恒返 nil（SELECT 7 列 / Scan 8 目标）、
  `GetTasks` 恒返空列表（8 列 / 9 目标）⇒ 「按 ID 查/改/删单个集群」「租户归属校验」「任务列表」此前是
  **恒失败但内存后端正常**，所以长期没被发现。本版修好并补了真库往返用例（TD-90 的列数↔扫描数对账守卫
  机制下沉 `pkg/sqlguard`，10 个包接入、201 处站点参与比对）。
- **行为变更｜`GET /api/v1/me` 带 `X-Tenant-ID` 时不再丢身份**：按文档带租户头反而返回空壳
  （`{mode:gateway-injected, roles:null, userID:""}`）的那条路径已修；不带该头的行为不变。

### 新增能力

- **切流可操作**（TD-60 A-2）：归属闸门 `TASK_SVC_OWNS_NEW_TASKS` 与域路由开关联锁（判据是
  `os.Getenv(...) == "true"`，**不设即不接管**，所以默认零行为变化）、决策式搬号 job `opsmesh cutover-migrate`、
  回退面 `opsmesh cutover-unroute`（含按用户吊销会话，消除"半死会话"）、批次 0 的模拟用户演练台。
- **task 域 R6**：批量/灰度记录持久化（此前是进程内内存，**重启即丢批次视图**），`CreateTask` 契约补 `error`
  通道 ⇒ 17 处调用点不再"假成功"。
- **auth 域契约对齐**：`/auth/me` 补有效权限集合、注册审批与改密后会话保持、自注册用户绑定只读默认角色。
- **12 个微服务 `GET /version`**（TD-76）：`service/version/commit/date/goVersion/goarch`，与控制面同口径，
  `Dockerfile.service` 的 `-X` 注入从死注入变生效。（模块清单现查：aio/alert/auth/autoscaler/config/device/
  gpu/incident/log/portal/runbook/task 共 12 个。）
- **链路可查**（TD-75）：otel-config 的 traces pipeline 挂 Jaeger exporter + compose 起 jaeger all-in-one
  （UI 只绑 `127.0.0.1:16686`）；采样口径以 `docs/operations.md` §4.7 为准（本文件不复述倍数，
  我未能在部署配置里独立验到「10% → 100%」那个数，那是并行线的记账）。
- **包结构**（TD-61/TD-87）：`internal/store` 顶层 113 → 20 个 .go；`internal/controlplane` 拆出 20 个子包，
  父包剩 199 个顶层 .go（88 个非测试 / 25,339 行，现查于本版发布提交）；两份逐行等价的手抄 SSRF 私网判定
  合一为 `egress.IsPrivateIP`。

- **通知的去重/重试旋钮真正生效**：`--notify-dedup-ttl-min` 与 `--notify-retry-*` 此前被硬编码值
  （5 分钟 / 默认策略）架空，本版接线（`internal/controlplane/alert_channels.go` 的 `notifyDedupRetryOptions`）。
  关键语义是**关闭时不挂对应选项**而不是传 0——`WithDedup(<=0)` 与 `WithRetry(nil)` 都表示"用默认"，
  且 `RetryPolicy.normalize` 会把 `attempts<=0` 归一成 3，直接传 0 会让"0=关闭"变成"0=默认"。
  默认值与接线前逐字一致；守卫在 `internal/controlplane/notify_knobs_test.go`（4 条）并做过变异检验。

### 缺陷修复（本版内已闭，逐条证据在 `CHANGELOG.md` 的 `[0.14.0]` 明细块）

- `task-svc` 的 `depends_on` 空值写成空串 ⇒ MySQL `Error 3140 Invalid JSON text` 让整条 UPDATE 失败，
  并连带使 10-08 那次 `last_fired_at` 修复**从未真正生效**（同分钟去重失效、失败计数指标虚高）；
  改用与 `CreateTask` 同源的 `jsonStringSlice`。
- `auth` 代理规则引用了权限目录里不存在的权限组 ⇒ 任何身份含 admin 一律 403（切流面上是阻断级）；
  以规则权限哨兵 + 把规则数据纳入目录守护收口。同批把一处 `gosec G706`（日志落外部可控 id）
  按本仓先例改成不落原值。
- `Create*` 一族"返回填充对象却不报错"的假成功：`CreateTask` 契约补 `error` 通道（17 处调用点不再假成功），
  另 31 处调用面审计闭合两个 nil-panic 洞。
- 代理响应头重复（安全头/CORS 各两份）收敛为外层单一来源；改密后丢会话（首登改密签发 at+rt、
  常规改密保留现有会话）；`GET /api/v1/me` 带 `X-Tenant-ID` 时身份被丢。


### 供应链与门禁

- `services` 腿的 golangci-lint 从「runner 现编译」改成**钉版 tarball + 钉 sha256 + 留痕实测值**（TD-85），
  CI 两次独立复算出同一摘要；门禁新增**第 23 节**「两条腿版本对账」与**第 24 节**「台账计数可复算」。
- `web/enterprise` 锁文件的 `resolved` 全部指回官方源（TD-81）：现查 `registry.npmmirror.com` **残留 0 条**、
  `registry.npmjs.org` 357 条，tarball/integrity 不变（`npm ci` 照常校验）。
- 机密静态加密原语下沉 `pkg/secretcrypto`（`enc:v1:` + base64(nonce||GCM)），config-svc 与 controlplane
  的 kubeconfig 两个存量消费方均迁移，并由 `no_dup_impl_test.go` 全仓扫描守住「不得再写第四份实现」。
- CI 的镜像构建接上 Docker Hub 登录以躲匿名限流（TD-89）。**需要你在仓库 secrets 里建
  `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN`** 才生效；不建也照常跑（该步骤自动跳过），但 429/5xx
  仍会把无关提交判红——判红时先看失败步骤名与错误码，别先怀疑代码。

### 能力降级清单（本版如实标注；按能力表验收时请跳过这些或先确认前置）

- **插件宿主默认不启用**：`--plugin-manifest` 未配置时 `initPluginHost` 返回 nil，`opsmesh_plugin_hook_calls_total` 恒 0
  ⇒ 对外只承诺"可接线的功能，默认零行为变化"。
- **alert-svc 的 gRPC 面默认仍无鉴权**（TD-86 是 opt-in）：`ALERT_SVC_GRPC_TOKEN` 空=行为不变；设了才强制
  Bearer；**开了 `PAGERDUTY_ENABLED` 又不给 token 会拒绝启动**。跨机暴露该面仍需自行前置认证。
- **三域双轨的开关默认全关**（`*_SVC_URL` 显式化 + `OPSMESH_SERVICE_PROXY` 逐域 + `AUTH_SVC_HTTP_ENABLED=false`）
  ⇒ 升级后仍是单体路径在服务，切流是运维动作而非默认。
- **`--multi-schema` 启用时**，每租户首访承担整段 DDL（固定成本 ≈8s/schema），迁移未在部署前显式前置。
- **存量升级的迁移预算**：`ci_items` 约 30 万行 ⇒ 020+021 墙钟 117s，逼近 `deploy.sh` 的 120s 健康等待预算；
  大库请先按 §44 的阈值预约维护窗口。
- **告警外发的渠道仍只有已接的两类来源**（配置文件 + UI 渠道表），按规则选渠道的映射在 UI 侧刚接入，
  跨副本一致性未验。

### 本版可复核的验证证据（都带观测量，不是静态结论）

- tip `d22c4ac` 的 CI run `38282079631` = `completed/success`，13 条 job 中 **12 success + `release` skipped**
  （非 tag 推送属预期），其中 `Race detector` 耗时 34 分钟无竞态。
- 部署资产门禁整跑 `PASS=76 FAIL=0 SKIP=1`；第 16 节归版账目 `offenders=0`（本版把 50 个历史
  `[Unreleased]` 块全部归版，`[Unreleased]` 现为 0）；第 24 节台账 `rows=62 unique=62`。
- 版本源点位随本版整体前移：**14 个文件 40 处**（`internal/version`、`Chart.yaml` 两处、
  `values-production.yaml` 的 14 个生效 tag + 注释示例、`production-segment` 的 tag、5 份 `deployments/*.yaml`、
  `deploy-opsmesh.sh` 默认值、compose 与 `deploy.sh` 的报错示例、`README` 构建示例、门禁 §4 的 compose fixture），
  由逐处「预期命中数」断言脚本完成——第一次跑就拦下我数错的 22≠23；三处历史叙述里的 `0.13.0` **刻意没抹平**。

## v0.13.0 — 2026-10-07 CMDB 检索真实化 + 插件宿主可接线 + 发布链"先过门禁再提权"，并首次量出存量升级阈值

三件事：把能力表里那行 ❌ 的 CMDB 检索换成真的全文索引召回；把"可插拔扩展"从框架变成**能接线的功能**
（默认不启用）；把发布链门禁挪到提权之前，并给客户一条可自查产物的验收命令。证据与过程见
`docs/commercial-readiness-review-2026-09-25.md` §38–§44、`CHANGELOG.md` 的 `[0.13.0]` 各明细块。

### 先说发布本身（客户会直接撞到）

**本版是发布链改造后的第一次真实执行**。`promote`（registry 侧改标、不重建）、`:latest`/版本 tag 的提权时序、
验收脚本第 ⑤ 项 digest 等式，在发版前只被本地跑与静态断言验过形状，**真实提权执行次数为 0**（§39 实测）。
2026-10-07 打完 tag 后这条路径第一次真的跑过，结果已独立回核：
`deploy/scripts/verify-release-artifacts.sh 0.13.0` ⇒ **PASS=8 / FAIL=0 / UNVERIFIED=0**，其中第 ⑤ 项
**14/14** 个镜像的 `:0.13.0` 与 `:c4d69b6…`（发布提交）指向**同一个 manifest digest** ⇒ 提权确实只是改标，
客户拉到的版本 tag 就是被 Trivy/SBOM/cosign 看过的那一份。

自查命令（客户侧同样可用）：`deploy/scripts/verify-release-artifacts.sh 0.13.0`，五项判据为镜像 tag 存在 /
`.sig`+`.att` 挂在本版本 digest 上 / Release 存在且正文含能力降级清单 / chart 渲染出的引用真实存在 /
`:0.13.0` 与 `:<发布提交>` 同一个 manifest digest。任一项不符请以门禁结果为准，**不要手工补 tag**。

### 破坏性 / 行为变更（升级前必读）

1. **存量库升级会把 `ci_items` 整表重建两次，且窗口内禁止并发写**。迁移 020（加 STORED 生成列 + 建首个
   FULLTEXT 索引）与 021（先 `DROP` 再按 7 列重建）不是普通加索引：mysqld 自己拒绝
   `ALGORITHM=INSTANT`/`INPLACE`（`ERROR 1845`）与 `LOCK=NONE`（`ERROR 1846 ... requires a lock`）。
   实测阈值（出厂 `mysql:8.0` + 出厂 `mysql.cnf`，mysqld 8.0.46）：1 千行 7.9s ｜ 10 万行 41–48s ｜
   **30 万行 117s ＝ 120s 等待预算的 97%** ｜ 100 万行 375.6s。
   **判据：升级前查 `SELECT COUNT(*), SUM(LENGTH(CAST(attrs AS CHAR))) FROM ci_items`，超过约 20 万行 /
   45 MiB 请预约维护窗口**（按 0.85 s/MiB 外推并留一倍余量）。因为迁移在控制面启动路径上同步执行且**早于
   HTTP 监听**，大表下的症状是 `deploy.sh up` 报"120s 内未就绪"——看着像新版本部署失败，实际是数据量导致的
   迁移耗时。该缺口已记 **TD-83**，本版未修（本版没有"部署前迁移"这一步）。
2. **微服务健康路径与端口环境变量名统一（TD-77）**：规范路径为 `/health` + `/ready`；历史别名
   `/healthz`（log-svc）与 `/api/v1/health`（incident/runbook/autoscaler）**本版仍注册在同一 handler 上**，
   外部探针不会因升级而 404，计划下个版本摘除。净增能力：runbook-svc / autoscaler-svc 此前**没有就绪端点**，
   统一后 `/ready` 可用。废弃端口键不再注入。
3. **MySQL 容器的日志与 redo 容量**：`deploy/monitoring/mysql.cnf` 原写的 `innodb_log_file_size = 256M`
   在 MySQL 8.0.30+ **静默失效**（挂载后实测生效值仍是默认 100M），本版改用 `innodb_redo_log_capacity = 256M`
   ⇒ **redo 空间首次真正按 256M 分配**（磁盘占用与 checkpoint 行为会变）。同时移除 `log_error` 文件重定向，
   mysqld 错误改走 stderr ⇒ **`docker logs opsmesh-mysql` 从"空白"变成有内容**；若你的日志采集假设是
   "读容器内文件"，需要改成采集 stdout/stderr。
4. **交付镜像 tag 的推送时序**：`:latest` 与 `:<版本>` 不再跟构建一起推送，而是在 Trivy/SBOM/cosign 全绿后
   由 `promote` 改标（不重建 ⇒ digest 不变，被扫的那份就是交付的那份）。依赖"每次构建都会刷新 latest"的
   自动化需改为按版本 tag 或 digest 取镜像。
5. **插件宿主（TD-62）默认不启用、零行为变化**：`--plugin-manifest` 默认为空 ⇒ 不构造宿主、不注入管理器，
   `opsmesh_plugin_hook_calls_total` 恒为 0（出厂 Prometheus 规则已按"未配置时不触发"编写）。本版把它做成
   **可接线的功能**，不是"已经在跑的插件系统"——请按前者规划验收。

### 新增能力

- **CMDB 检索走全文索引**（迁移 020/021）：`ci_attrs_text` STORED 生成列 + `ngram` 全文索引覆盖 7 个召回列；
  检索按 token 分流（长度=1 或含下划线的 token 回退 `LIKE`，其余走 `MATCH`）。**分流是必要的而非可选项**：
  实测单字 token 在 MATCH 下一律召回为空，整体换索引会把中文检索变窄（漏召回无补救，多召回可由下游
  `matchCI` 前缀匹配过滤——这个非对称性就是设计约束本身）。
- **版本自证面（TD-76）**：`opsmesh_build_info{service,version,commit}` 进入抓取面，确认镜像里编进去的版本
  不再需要 exec 进容器。
- **发布物验收命令**：`deploy/scripts/verify-release-artifacts.sh <版本>`，五项判据、PASS/FAIL/UNVERIFIED 分立。
- **插件运行时模型**：独立进程 + HTTP 契约（`internal/plugin/remote.go`）；清单格式与示例见
  `plugins/remote-example/README.md`。生产模式下清单解析/校验失败**即终止启动**（fail-fast），非生产模式
  告警后按未启用继续。

### 缺陷修复

- **日志检索整次查询失败**：`internal/logstore` 写侧主动把空值落成 NULL，而读侧用裸 `string` 扫描 ⇒
  任一可空列为 NULL 时整条 Query 报错。修法为可空列经 `sql.Null*` 中转 + 真库往返用例
  （`TestSQLNullRoundTripRealMySQL`，CI 首次执行即 PASS），并把该包单列进 integration job——此前它
  永远以 skip 姿态"通过"。
- **发布物验收把网络抖动判成产物缺失**（含一次真实误报的收回）：取不到 token / 传输失败现记 `UNVERIFIED`
  而非 `FAIL`，只有确定 404 才算缺陷；判据本身不再"看起来全绿但没核对上"。
- **可空列↔Scan 守卫自身的三个假绿**（TD-74）：门禁从"抽样"换成"逐站点账目"，修好函数名取空、
  宽扫描两头不管、mock 从不喂 NULL 三类失明；覆盖率下限以棘轮方式钉住。

### 供应链与门禁

- 企业版前端 2 条 npm HIGH 清零（`1c21985`；Trivy 公告库当日新增，非本仓回归但确实存在于我们的 lockfile）。
- shellcheck 门禁从 `-S warning` 抬到 **`-S info`**：此前隐形的 44 处存量清零，现 18 个交付脚本 0 findings
  （本机与 CI 同为 v0.10.0；`-S style` 经逐条判定**不设卡**，理由记在台账 TD-78）。
- CI 基础设施死亡的**重试判据**从"报错文本白名单"换成现象级三条件（`deploy/scripts/ci-infra-death.sh`：
  0 可重试 / 1 判红 / 2 判据失明，调用方把 2 当判红），并由门禁第 19 节守住"判据真的被调用"。
- 发布链 `concurrency` 串行闸（排队不取消）；门禁第 17 节把"先过门禁再提权"、第 18 节把"入站只绑环回"
  从口头约定变成静态断言；第 16 节防 CHANGELOG 归版失真复发。

### 能力降级清单（本版如实标注；按能力表验收时请跳过这些或先确认前置）

| 能力 | 本版状态 | 前置 / 说明 |
|---|---|---|
| 插件式扩展 | **需显式启用** | `--plugin-manifest` 为空即完全不启用（默认）；示例仅 `plugins/remote-example`，无插件市场或第三方分发 |
| CMDB 相关性窗口 | 缓解但**未消除** | `LIMIT` 仍拼在 token 循环之外，"最相关 CI 落在窗口外"只是被全文召回缓解（TD-79 在册） |
| 单字 / 含下划线 token | 走 `LIKE` | 与 ngram 粒度不一致，MATCH 空召回，故显式回退；这类 token 从索引得到的收益为零 |
| 链路追踪 | 只有"发得出去" | 无查询后端（TD-75）：OTLP 导出可用，平台内查不到 trace |
| 微服务 gRPC 面 | **无鉴权** | 出厂 compose 把宿主端口除白名单外**只绑环回**（门禁第 18 节断言）；跨主机调用需自建 mTLS |
| 外发告警真实送达 | 未端到端复验 | PagerDuty 载荷已按契约修正，真实送达仍未在客户环境复验 |
| 存量大表升级窗口 | **未处理** | 见"破坏性 1"与 TD-83：本版无"部署前迁移"步骤，`deploy.sh` 内不存在迁移入口 |
| 许可与第三方合规 | 法务结论未出 | MPL-2.0 再分发口径、NOTICE/THIRD_PARTY 完备性属商务 + 法务项 |
| `main` 分支保护 | 无 | 免费档限制；推送即入主干，靠 CI 与门禁事后拦 |

### 本版可复核的验证证据（都带观测量，不是静态结论）

- 版本源一致性：门禁第 1 节 [PASS] `Chart.yaml version/appVersion = 0.13.0`、`values-production` **14 处 tag**
  全等、`gitops production-segment` 全等（`internal/version.Version` 已纳入对账）。
- 部署资产门禁整跑：**PASS=63 FAIL=0 SKIP=1**；第 16 节对归版后的 CHANGELOG 判 `offenders=0`。
- 存量迁移演练：1 千→100 万行完整曲线（§44.2）；10 万行跑两遍 41.2 / 48.0s（±16%）；活体写入器直接
  INSERT 被锁表时**最大间隔 19.8s**（021 墙钟 21.7s）。
- `verify-release-artifacts.sh 0.12.0` 正向 **PASS=8 FAIL=0**（含第 ⑤ 项 14 个镜像 digest 等式命中）；
  反向 `RELEASE_SHA=0000…` ⇒ 14 条 `[FAIL]`、退出码 1。
- `go build ./...` rc=0；`shellcheck -S info` 18 脚本 0 findings；CI 各 job（含 Race detector / E2E 真实后端）
  在归版前最后一笔上为绿。

---

## v0.12.0 — 2026-10-04 gRPC 契约真实化 + 规则引擎真实化 + 八处"声明了但不成立"的收口

本版的主线不是新功能，而是把**此前对外宣称存在、实际不成立**的能力逐条变成事实，
并把两条"版本声明领先于产物"的发布链缺陷纠正掉。评估全文见
`docs/commercial-readiness-review-2026-09-25.md` §31–§32。

### 先说发布本身（客户会直接撞到）

`v0.12.0` 的 tag 与镜像在 **2026-10-04** 才真实生成。2026-10-03 那次"归版"把
Chart.yaml `appVersion`、`values-production.yaml` 的镜像 tag、gitops production-segment 的 tag
都写成了 0.12.0，却从未打 tag；实测 GHCR 上 `opsmesh-binary` / `opsmesh-agent` / `auth-svc`
的版本 tag 都停在 0.11.0。后果是**按生产默认值 `helm install` 的客户对三个镜像 `ErrImagePull`**。
同一次归版还把 CHANGELOG 里 54 个"已归入 0.11.0/0.10.0/0.9.x"的历史明细块整批改成了
`## [0.12.0]`，等于宣称半年的东西都在这一版里——已按 `v0.11.0` 原状逐条还原。
防复发：`validate-deploy-assets.sh` 第 1 节的版本源对账现已包含 `internal/version.Version`
（实测它当时比 Chart.yaml 落后一整版而门禁毫无反应）。

### 破坏性 / 行为变更（升级前必读）

1. **alert-svc `alerts` 表新增 `rule_id` 列**，启动期按 `information_schema` 判缺后幂等 `ALTER`；
   存量库自动补列，**不自动回滚**（本仓 `.down.sql` 永不自动执行）。老行该列为 NULL 且读得回来。
2. **OTLP 端点解释改变**：`http://host:4317` 这类带 scheme 的写法以前**拨不通**（12 个微服务的
   span 一条都没到过 collector），现在按 OTel 规范解析；`https://host:4317` 现在**会走 TLS**
   （以前只看端口是否 443）。若 collector 只监听明文而配置写了 `https://`，升级后会连不上。
3. **PagerDuty `acknowledge`/`resolve` 不再发 `payload.severity` 键**：此前发的是空字符串，
   而 `severity` 是枚举（`critical|error|warning|info`），空串属非法值、真实端点会判 400。
4. **告警规则评估真实化**：引擎现在真读调用方传入的读数并输出五态
   （`met`/`not_matched`/`pending`/`no_data`/`invalid`）。以前 `op=">"` 且阈值 <100 的规则
   **每次评估都触发**（假告警风暴），其他写法**永不触发**（假健康）。升级后看到的告警量
   与历史不同是预期——历史那个数是假的。
5. **抓取面新增恒为 0 的序列**：`PAGERDUTY_ENABLED=true` 时
   `alert_external_notify_failures{action="ack"|"resolve"}` 启动即以 0 注册。
   这不是噪声：`increase()` 取窗口内样本之差，序列若到第一次失败才创建，第一个样本就是 1、
   没有 0 可比 ⇒ 增量算成 0 ⇒ 出厂 critical 规则**漏掉第一次失败**（实测：单次失败
   `increase=0`；两次才有 1.197）。
6. **SLO 状态不再恒 99.5/`met`**（返回真实的 `nodata`/`breached`/`met`）；
   **gpu-svc HPA** 从"引用一个从来没被产出的 Pods 指标"改回 `Resource cpu`；
   **autoscaler-svc** 默认 executor 为 `simulated`（决策记录有、集群副作用无）。
7. **6 个微服务的 gRPC pb 换成 protoc 生成物**：此前 `api/proto/v1` 下是**手写 Go struct**，
   不满足 gRPC 默认 codec 对 `proto.Message` 的要求 ⇒ 线上任何一次调用都会
   `failed to marshal, message is *alertv1.CreateRuleRequest, want proto.Message`，
   而所有测试都是进程内直调 Service，永远碰不到编解码路径——CI 全绿、健康检查全绿、
   **API 100% 不可用**。现在 100 个 unary 方法逐个过真编解码验证。新增字段向后兼容。

### 能力降级清单（本版如实标注；按能力表验收时请跳过这些或先确认前置）

| 能力 | 实际状态 | 前置 / 替代路径 |
|---|---|---|
| SLO/SLI 达成度 | 多数指标**没有生产者**，`/api/v1/slo/status` 通常 `nodata` | 先接指标来源；支持指标清单见 `internal/store/slo_eval.go` |
| 自动扩缩容 | 默认 `simulated`，不真改集群副本 | `AUTOSCALER_K8S_EXECUTOR` + kubeconfig（合并补丁只动 `spec.replicas`） |
| AIOps 智能分析 | 端点可能返回模拟数据（响应带 `source`/`simulated`）；`/ready` 现回报数据源，此前写死 `engines:"5/5"` | 配 `PROMETHEUS_URL`；且**没有宿主代理/前端消费者** |
| alert-svc 按指标自动告警 | 读数由调用方推，服务**不拉 Prometheus** | 要自动触发请走出厂 Prometheus + Alertmanager 链路 |
| 插件 / 应用市场"可插拔扩展" | 只有 Manager 框架，**控制面零钩子触发点**；市场条目无加载器 | TD-62（含四个待决策点） |
| 事故回溯到规则 | incident-svc 的记录**没有 `rule_id` 字段**（alert-svc 侧本版已补） | 目前靠 alert ↔ incident 的时间与设备关联 |
| 链路追踪可查询 | collector 的 traces pipeline 只接 `logging` exporter，**无 Jaeger/Tempo**；`tail_sampling` 对非错误、非慢请求只留 10% | TD-75；现在能做的是"看 span 计数"，不是"打开调用链图" |
| 可空列逐列穷举 | 门禁只覆盖 alert-svc 两个 store；控制面 `internal/store` 仍是抽样核对 | TD-74 |
| PagerDuty 真实 SaaS 送达 | 载荷契约由**自建校验端点**判定，未打过真实端点（无集成密钥） | 报告 §32.7 |
| 微服务 gRPC 面鉴权 | alert-svc 的 gRPC 只有 trace + ratelimit 拦截器，**无鉴权、无租户校验**，默认发布在 `127.0.0.1` | 跨机暴露需前置认证或反代限制；默认口径待产品定 |
| 企业版前端 | 社区授权下 `/enterprise/` 返回"企业版 · 未授权"页，SPA 资产链路只在企业授权下验得到 | 企业授权 + `make frontend` 装配 |
| 第三方许可 | MPL-2.0 / npm 依赖的**法务结论未出**（工程侧清单与 CI 门禁已就绪） | P1-7 |

**这张表的基准（2026-10-06 补）**：它记的是**已发货的 v0.12.0**（tag `v0.12.0` → 提交 `9f79dda1`）那一刻的实际交付状态，
不是 main 的当下状态，两种口径在同一条线上会分叉。逐行按 `file:line` 复核后，**有 2 行在 main 上已经不成立、
但对拿到 0.12.0 镜像的客户仍然成立**：

| 行 | 在 main 上的现状 | 对已发货 0.12.0 是否仍成立 | 证据 |
|---|---|---|---|
| 插件 / 应用市场"可插拔扩展"——控制面零钩子触发点 | **不再成立**：`AllHooks()` 冻结的 3 个扩展点全部有宿主触发点（`platform_config.go:117`、`:155`、`server_netsec.go:103` → `plugin_host.go:74`），并由 `plugin_hook_gate_test.go` 要求"新增扩展点必须同时有触发点与测试" | **仍成立**（接线在 tag 之后） | `git diff --name-only v0.12.0..HEAD -- internal/controlplane/plugin_host.go` 有输出；市场条目无加载器这半句在两侧都成立 |
| 可空列逐列穷举——门禁只覆盖 alert-svc，控制面 `internal/store` 仍是抽样核对 | **不再成立**：改为穷举门禁 `internal/store/nullable_scan_guard_test.go`，另有 15 份 `mysql_scan_test.go`（`internal/{cmdb,deploy,logstore,orchestration}` + 11 个服务 store 包）与 `services/alert-svc/internal/store/nullable_scan_guard_test.go` | **仍成立**（收口在 tag 之后） | `find . -name 'mysql_scan_test.go' \| wc -l` = 15；`internal/store/nullable_scan_guard_test.go:1-20` 自述"把抽样换成穷举" |

其余 12 行本轮逐条重测**仍然成立**，判据是"该能力对应的资产在 tag 之后没被动过，或动了但结论未变"：
`otel-config.yaml`（traces 仍只接 `logging`）与 `internal/store/slo_eval.go` 在 `v0.12.0..HEAD` 区间**零改动文件**；
alert-svc 里 `grep -rl prometheus services/alert-svc/internal` 无结果（仍不自行取数）；incident-svc 无 `rule_id`；
`grpc.ChainUnaryInterceptor` 的实参仍只有 `trace` + `ratelimit`（`services/alert-svc/cmd/alert-svc/main.go:97`）；
`values.yaml:827` 与 `docker-compose.prod.yml:1038` 的 `AUTOSCALER_K8S_EXECUTOR` 默认值仍为 `simulated`。
AIOps 那行的"`/ready` 现回报数据源"经核对**在 tag 上就已成立**（`services/aio-svc/cmd/aio-svc/main.go:75,87` 在
`v0.12.0` 里已是自检版本），所以它不属于上面的分叉行。

> 记账一处口径更正：本报告 §33 之前的口头结论说这张表"有 3 行在 main 上不再成立"，逐行取证后是 **2 行**——
> 第三行（AIOps `/ready`）我当时按"TD-76 的 `c99d0d6` 在 tag 之后"推断，没有实际比对 tag 上的源码，推断错了。

### 本版可复核的验证证据（都带观测量，不是静态结论）

- 出厂栈真机 `verify-runtime.sh`：`PASS=123 / FAIL=1`（唯一 FAIL 是本机跑着本地覆盖层镜像
  `0.11.0-nullfix` 与 `.env` 版本不一致，属真陈述的本地态）。改前是"连跑四次、
  每次报的缺失序列各不相同"——根因是门禁自己的 `producer | grep -q` 在 `pipefail` 下
  被 SIGPIPE 打成假阴性，已全量改为 herestring 并加门禁（见 §32.8）。
- `validate-deploy-assets.sh`：`PASS=45 / FAIL=0 / SKIP=1`。
- alert-svc 外发腿活体：`trigger`/`acknowledge`/`resolve` 三段都被按公开契约校验的端点收下（202），
  `dedup_key` 三段同值、`payload.source` 为真实设备名、ack/resolve 无 `severity` 键；
  失败腿（注入 503）本地状态照常落库、counter 0→1、WARN 带错误文本，
  出厂 critical 规则 `OpsMeshAlertExternalNotifyFailed` 真实 firing 并被 Alertmanager 收到。
- gRPC 契约：6 个服务 100 个 unary 方法过真 codec；pb 生成物版本漂移门禁不依赖 protoc。
- CI：本版本各批次在 main 上均为 12 job 全绿（含 `-race`、真实 MySQL 集成、E2E real/security、
  镜像构建+keyless 签名+SBOM），`release` 按设计仅在 tag 上运行。
- 发布后验收（2026-10-04，`deploy/scripts/verify-release-artifacts.sh 0.12.0`）：**PASS=6 / FAIL=0**
  —— 14 个镜像仓库都有 `:0.12.0` 且 `.sig`/`.att` 齐备、GitHub Release 有 5 个 assets（含本节正文）、
  chart 默认渲染出的 4 个镜像引用全部真实存在。另用**已发布镜像**做过存量库升级演练：
  同一测量在 `0.11.0` 上报 `want proto.Message`，在 `0.12.0` 上 `alerts` 表 14→15 列、
  两条 0.11.0 时代的老行（含全 NULL 可空列那条）全部读得回、重启不重复 ALTER；
  12 个官方镜像逐个起并各自命中健康端点。全文见报告 §33。

## v0.11.0 — 2026-10-01 可观测性语义收口 + 镜像级 SBOM 证据链 + 三域转正 + 许可合规工程化

本版主线不是加功能，而是把**已经在线但看不见**的东西变成事实：微服务指标的类型与基数、
只读日志后端的静默丢弃、无界的调度历史、被吞掉的外部通知失败、以及镜像侧的成分证据链。

### 破坏性变更（升级前必读）

1. **微服务指标家族与类型变更**（`pkg/metrics`，12 个服务共用）：
   - 9 个 `business_metrics{name="*_total" | *_failures}` **gauge 序列**迁为 `business_metrics_total{name="*"}` **counter**。
     原实现是 SET 语义、每事件写 1 ⇒ 恒为 1 的 gauge，`rate()/increase()` 与失败率计算全部无意义。
   - **删除 `queue_depth` 序列**（全仓零生产调用方，每次抓取恒输出 0）。
   - HTTP 与直方图的 `path` 标签值一律归一化（`/api/v1/devices/123` → `/api/v1/devices/:id`）；非标准方法
     收敛为 `:other`；超 2000 条时序后折叠，丢弃数暴露在 `http_metrics_series_dropped_total`。
   - 已核实**出厂告警规则与面板均未引用**上述名字 ⇒ 不断既有查询；自建查询的部署需按上表改写。
2. **ES/Loki 日志后端不再假装写入**：`POST /api/v1/logs` 由 `200/201` 改 **`501 Not Implemented`**，
   `log-svc` 的 `AppendLog` 改 gRPC `codes.Unimplemented`。此前 `Append` 是 `return nil` 的 no-op，
   agent 日志与任务输出被逐条丢弃而调用方收到成功。gRPC 侧改为**整轮跳过 + 仅一条 WARN**。
   需要 OpsMesh 写日志请把 `log-backend` 配成 `memory` 或 `sql`。
3. **cron 双实现语义对齐**（`pkg/cron` ← `internal/cron`）：`0 3 * * 7`（周字段 7）此前在 task-svc 侧
   **静默不执行**、在控制面正常执行 ⇒ 升级后这类表达式**会开始执行**；`60 * * * *` 这类单值越界由
   「静默不匹配」改为**报错**。新增 `internal/cron/parity_test.go`，两轨一致性由注释承诺变为 CI 强制。
4. **`deploy/docker/scripts/init-mysql.sql` 不再携带建表语句**（删 43 张表 DDL，只建库+授权）：该脚本自称
   只建库却带着与代码漂移的 DDL（6 张表 / 13 列零兜底），一旦被挂载，控制面 `INSERT INTO agents` 即
   `Unknown column 'agent_id'`。建表职责归代码迁移与服务自建 schema。
5. **`operator` 角色新增 gpu / runbook / incident / k8s 四组只读权限**：修正此前「operator 权限反而低于
   viewer」的层级倒挂。只补 read 不补 write（write 下放属产品未决）。
6. **autoscaler 决策历史上限 500 条**（此前无界增长且每次评估反向扫全量）：绕回后**保留最新**——
   冷却判定依赖尾部语义，裁剪方向是正确性的一部分。

### 新增能力

- **镜像级 SBOM 证据链（首个带 `.att` 的版本）**：12 个微服务 + 2 个核心镜像执行
  `cosign attest --type cyclonedx`，`cosign verify-attestation <image>` 可直接从镜像问到成分，
  不必登录 Actions 下载附件。v0.10.0 时 `.att` 为 0/14。
- **第三方许可合规工程化**：`deploy/scripts/gen-third-party-licenses.sh`（离线，gen / `--check` /
  `--emit-notice` 三模式）+ `docs/third-party-licenses.md`（162 模块、UNKNOWN 0、24 项 MPL-2.0 列入
  「需法务确认」）+ 仓库根 `NOTICE`（7 段上游署名逐字保留，满足 Apache-2.0 §4(d)）。CI `security`
  job 接入 `--check` 门禁（清单集合相等 / 双读判定一致 / 源码覆盖率下限）。
  **MPL-2.0 能否随商用分发属商务 + 法务判定，脚本不替它签字。**
- **三域转正落地**：incident / runbook / autoscaler 进 compose 生产栈（三段服务定义 + 三条 `*_SVC_URL`），
  `init-databases.sql` 补 `opsmesh_runbook` / `opsmesh_incident`；runbook 落地 MySQL 持久化、编辑器 Save
  由 `alert()` 假动作改真实 PUT；incident 的 MTTD 补上「发生时刻」来源 `occurred_at`。
- **业务指标接线第 1 步**：`task_reclaimed` / `task_scheduled_fired`（+ 各自失败数）、`log_memory_dropped`、
  `autoscaler_decision_history_entries`。另有 5 条候选经核查**不做**——要么只能全表扫描换数字，
  要么数据源是占位实现（在其上出指标等于编造数字）。
- 前端侧栏补第六个入口 `bot`（此前 `/bot` 只能手敲 URL 到达）；gpu 利用率图修正字段读取
  （`avg_utilization`）并按 `source` 显示徽标——**只有 `nvidia-smi` 标「真实采集」**，
  缺省/未知/simulated 一律告警呈现，不把未知当可信。

### 缺陷修复

- `incident-svc` 在「服务自建表」部署（K8s / 自备 MySQL）里**每次 `CreateIncident` 都失败**：
  `occurred_at` 只加进了引导脚本而没进服务自己的 `CREATE TABLE`。修法：DDL 补列 +
  `ensureIncidentColumns`（`information_schema` 预检 + 幂等 `ALTER`）+ `schema_drift_test.go` 防复发。
- `alert-svc` 的 ack/resolve 外部通知失败此前被 4 处 `_ =` 吞掉（本地已改、请求返回 OK，而 PagerDuty
  侧没收到）⇒ 现在 WARN + `alert_external_notify_failures{action}` 计数，且刻意不向上抛错
  （远端故障不应阻塞本地告警流转）。
- `aio-svc` 噪声压缩用例的分钟桶边界偶发失败；errcheck 收紧档 150 处逐点勘验（131 修 + 19 有据豁免）。

### 供应链与门禁

- **axios `1.19.0 → 1.20.0`**：Trivy 刷新漏洞库后暴露 7 条 HIGH（全在 axios、均有修复版本），与本次代码
  改动无关，属存量依赖问题 ⇒ 选择升级而非 `.trivyignore` 豁免。lockfile 的 `resolved` 已用官方 registry
  纠正，**不把第三方镜像固化进交付物**。
- `validate-deploy-assets.sh` 新增**第 12 节**（业务指标禁止实体 ID 当标签、counter 命名不重复 `_total`）与
  **第 13 节**（引导脚本不得含 `CREATE TABLE`；compose 每个 `*_SVC_DSN` 指向的库必须有建库来源），
  两节均经故障/变异注入验证。

### 能力降级清单（2026-10-06 复核追加；本节原正文未改动）

上面这一节当时**没有**写降级清单（`release.yml:266` 的"发布正文必须含能力降级清单"是 v0.12.0 才成为硬断言的，
v0.11.0 发布时该断言还不存在，所以 Release 页上客户看不到降级说明）。本表按**v0.11.0 那个提交时刻的装配**逐条取证，
每行都给出可核对的证据；不照抄 v0.12.0 的清单，因为两条线之间修掉的与仍没修掉的不是一回事。

| 能力 | 在 v0.11.0 当时的实际状态 | 前置 / 替代路径 | 证据 |
|---|---|---|---|
| 日志检索（SQL 后端） | **现行缺陷**：`log_entries.device_id/agent_id/task_id` 由写入侧 `nullStr()` **主动写成 NULL**（agent / system 来源的日志本来就没有 task 关联），而读侧用裸 `string` 承接 ⇒ 任一列为 NULL 就 `converting NULL to string is unsupported`，`Query` 向上抛错 ⇒ **整条日志检索失败**，不是少一条。默认装配不触发（compose `LOG_BACKEND:-loki`、helm `LOG_SVC_BACKEND: "memory"`），但 `sql` 是 `values.yaml:550` 明写的可选后端，一开就中 | 先用 loki / es / memory；要用 sql 需含本次修复的版本 | `git show v0.11.0:internal/logstore/sql.go` 实测 nullStr 2 处、`sql.Null*` 0 处；回归 `TestSQLQueryReadsNullColumns` 复现出该驱动错误文本 |
| 告警列表读取（控制面 + alert-svc） | **现行缺陷**：写入成功，但可空列为 NULL 时整行读不出来，列表"凭空变空" | 无——这是缺陷不是配置问题 | 真机实测 `Alerts 扫描失败` 1844 次（2026-10-02，记于 TD-74）；alert-svc 侧修复 `d98cd39` 在 tag **之后**；控制面 `sql.Null*` 收口在 `b0156ed`（2026-10-05） |
| 链路追踪可查询 | 只有"发得出去"，没有"查得到"：collector 的 traces pipeline 仅接 `logging` exporter，无 Jaeger/Tempo；`tail_sampling` 对非错误非慢请求只留 10% | 自建 Jaeger/Tempo 后改 pipeline | TD-75（至今仍 open，未修） |
| 插件 / 应用市场"可插拔扩展" | 只有 Manager 框架，控制面**零钩子触发点**；市场条目无加载器 | 等 TD-62 宿主接线 | 接线提交 `e8ffa68` 在 tag **之后** |
| CMDB 检索 | 7 列 `LIKE '%x%'` 全表扫描 + 按 `updated_at DESC` 截断 1000 条候选 ⇒ 命中多时最相关 CI 可能落在窗口外 | 无（当时无全文索引） | ngram 迁移 020/021 均在 tag **之后**（`e739da2` 起） |
| auth-svc 对外 HTTP 面 | 出厂 compose **刻意不设 `AUTH_SVC_URL`**，helm 亦默认关闭 ⇒ 登录态相关能力在默认装配下不可用 | 需显式开启并配 storeType=sql | `git show v0.11.0:deploy/docker/docker-compose.prod.yml` 第 427 行的注释即当时自述 |
| K8s（helm）路径的微服务 | 默认**不部署**：`enabled: false` 18 处 vs `true` 5 处 ⇒ 只装控制面是预期行为，不是缺漏 | 逐个 `--set services.*_svc.enabled=true` | `git show v0.11.0:.../values.yaml` 计数（实测 18/5） |
| 自动扩缩容真正生效 | 默认 `simulated`，不会真改集群副本数 | `AUTOSCALER_K8S_EXECUTOR` + kubeconfig（合并补丁只动 `spec.replicas`） | 同 v0.12.0 清单该条，v0.11.0 未变 |
| AIOps 智能分析 | 依赖 `PROMETHEUS_URL`；且**无宿主代理、无前端消费者**；另有不实自述：`/ready` 把数据源写死成 `engines:"5/5"` 而非自检 | 配 Prometheus 后仍需自建前端入口 | `/ready` 数据源自检的修复在 `c99d0d6`（tag **之后**）——所以 v0.11.0 的健康接口在这个字段上**不可信** |
| alert-svc 按指标自动告警 | 读数由调用方推入，服务自身**不拉 Prometheus** | 走出厂 Prometheus + Alertmanager 链路 | 同 v0.12.0 清单该条 |
| SLO/SLI 达成度 | 多数指标**没有生产者**，`/api/v1/slo/status` 通常 `nodata` | 先接指标来源；支持清单见 `internal/store/slo_eval.go` | 同 v0.12.0 清单该条 |
| 事故回溯到告警规则 | `incident` 与 `alert` **两侧都没有** `rule_id`（alert-svc 侧是 v0.12.0 才补的） | 靠时间与设备关联近似回溯 | v0.12.0 清单自述"本版已补"⇒ 反推 0.11.0 两侧皆无 |
| PagerDuty 真实 SaaS 送达 | 载荷契约由自建校验端点判定，未打过真实端点（无集成密钥） | 提供密钥后补真集成 | 报告 §32.7（该状态延续到 v0.12.0） |
| 微服务 gRPC 面鉴权 | alert-svc 的 gRPC 只有 trace + ratelimit 拦截器，**无鉴权、无租户校验**，默认发布在 `127.0.0.1` | 跨机暴露需前置认证或反代限制 | 同 v0.12.0 清单该条 |
| 企业版前端 / 第三方许可 | 社区授权下 `/enterprise/` 只给"未授权"页；24 项 MPL-2.0 依赖的**法务结论未出**（工程侧清单与门禁已就绪） | 企业授权 + `make frontend`；P1-7 待法务 | 同 v0.12.0 清单该条 |

**怎么读这张表**：它不是在说 v0.11.0 不好，而是把"代码里有"与"默认装配下能用"分开记账。这仓库已经栽过两次同形状的跟头
（v0.9.1 有 tag 无产物、v0.12.0 归版时把镜像 pin 指到从未发布的 0.12.0），两次都是**清单声明领先于交付物**。
按能力表验收 v0.11.0 时，请先把上表逐条跳过或确认前置，否则会撞上未声明的缺口并把它们当成新缺陷报回来。

## v0.10.0 — 2026-09-29 TD-60 阶段 2 收口：五服务删除 + 域完善与身份头治理 + 流量取数出口

本次发布把 TD-60「先接通、再裁决」推进到**可裁决**状态：五域接线与权限逐条镜像本地、五个从未进部署清单的服务删除、两个真 bug 修复（自动伸缩指标读取恒失败、RBAC 权限目录缺失导致含 admin 一律 403）、代理身份头统一治理（多租户落错桶 + 同租户内审计伪造），并补上裁决所缺的真实流量取数出口。因含三类破坏性变更，按 0.x 惯例走 minor。

### 破坏性变更（升级前必读）

1. **五个服务模块删除**：`deploy-svc` / `plugin-svc` / `bot-svc` / `workflow-svc` / `grafana-bridge`。判据 = 从未进任何部署清单 + 无消费方 + 能力已被替代（`internal/deploy`+`internal/helm`、`internal/plugin`+迁移 015、聚合层 `bot_bridge.go`、`internal/orchestration`、Prometheus 直抓 `/metrics`）。**影响面**：`services/` 18→13（12 服务 + tf-provider 工具链）、`release.yml` 镜像矩阵 17→12、Helm chart 删 4 个服务段、`init-mysql.sql` 删 workflow/plugin 建库段、`prometheus.yml` / `verify-runtime.sh` / 抓取豁免清单同步、集成测试端口表 12→9。自建镜像流水线或直接引用上述镜像 tag 的客户需清理引用。
2. **代理域写方法权限收紧**：gpu/runbook/incident/autoscaler/portal 五域与 device/task 的写方法此前统一只校验 `*:read`——持有只读凭证可经代理完成创建 GPU 负载、执行 Runbook、审批门户请求甚至删除设备。现按 `permRules` 逐条镜像本地：写方法→`*:write`、`DELETE /device-svc/devices/{id}`→`device:delete`、provision→`provision:execute`。**影响**：以只读角色经代理前缀做写操作的集成会开始 403（前端页面守卫不变，仍是 `*:read` 准入；动作级校验本就该在服务端）。
3. **代理身份头一律剥离重注入 + X-User-Id 交叉校验**：客户端自带的 `X-Tenant-ID` / `X-User-Id` / `X-User-Roles` 在 director 里全部剥离，改以聚合层已校验身份重注入（`X-User-Roles` 仅剥离，下游无消费方）；令牌用户与 `X-User-Id` 头不一致直接 403 `user mismatch`。**影响**：依赖「自发身份头直连控制面」的部署（README IAM 路径 B）必须显式声明 `--trust-gateway-headers=true`（生产模式强制 false，该模式下网关头为权威声明）。**收益**：gpu-svc / portal-svc 多租户数据不再兜底落 `default` 桶；同租户内伪造审计主体的链路关闭。

### 新增能力

- **task-svc 接通为第二代理域**：双轨前缀 `/api/v1/task-svc/*` → task-svc HTTP 网关（容器内 8102），`TASK_SVC_URL` 进 prod / dual-track compose；新机制 `permRules`（方法+路径→权限点，首条命中）使代理与本地对同一操作的权限要求逐一对齐。**约定**：规则路径按上游（改写后）形态书写，匹配前先 `rewriteProxyPath`。
- **`GET /api/v1/admin/service-traffic`**：逐域真实流量聚合（域→前缀派生自转发路由表，与 `/admin/service-routing` 同源）。TD-60 §5.3 把五域裁决定为「待真实流量」却无取数出口，本端点补上；零流量域显式返回 `requests=0`。窗口是进程内计数（重启归零），跨重启/多副本用 PromQL `increase(opsmesh_http_requests_total{path=~"/api/v1/<前缀>(/.*)?"}[Nd])`。裁决阈值口径与两条判读陷阱见 `docs/td60-decision-2026-09-26.md` §5.8。
- **portal-svc 前端契约补齐**：`GET /api/v1/approvals`、`POST /api/v1/approvals/{id}/approve|reject`、`GET /api/v1/cost`（14 天窗口，仅 approved/fulfilled 计入分摊）三组端点；`requestView` camelCase 视图层 + 列表 `{requests:[...]}` 包裹；`createRequest` 双解析兼容前端体与旧 snake_case 体；租户/请求人从身份头回退。
- **RBAC 权限目录 87→102**：15 个被 handler 的 `requireProd` 引用却从未进 `rbacPermSpecs` 的权限串（`schedule:*` / `approval:*` / `task:approve` / `helm:*` / `quota:*` / `secrets:*` / `alert·middleware·os:write`）⇒ **任何角色含 admin 恒 403**（`git log -S` 印证从未存在，全站性缺陷）。修复含老库预置角色并集回填自愈 + `sql_rbac_catalog_test.go` 守护（含派生效应断言）。

### 缺陷修复

- **autoscaler-svc 指标读取恒失败**：`ReadMetric` 请求 `/api/v1/query`（JSON API）却按 exposition 文本逐行解析，真实 Prometheus 下恒报 `no metric found`、评估器恒 `no_action`——自动伸缩链路第一步即断。改按 JSON 契约解析（`status`/`errorType` 报错、空 `result` 保留原语义、`value[1]` 非数字显式报错）。
- **portal 前端数据面全不可用**：三端点 404、`GET /api/v1/requests` 返回 snake_case 裸数组致前端列表全空、`POST /api/v1/requests` 因缺 title 400。
- **aio-svc 噪声压缩测试偶发失败**：去重按分钟桶（`FiredAt.Unix()/60`）而样本用 `time.Now()`+10s，跨分钟边界不合并（CI run 36453413667 实测）→ 测试改用固定桶内时间戳。
- **task-svc 选主租约：释放后同毫秒不可接管**（边界缺陷，非回归——同一代码在上一个绿 run 通过，真 MySQL 后端撞上毫秒边界才现形）。`Release` 写 `lease_until = NOW(3)`，而 `Acquire` 的接管条件只判 `lease_until < NOW(3)`，落在同一毫秒时接管落空，「优雅退出后其余副本不必等自然过期即可接管」的语义在释放那一刻不成立。接管条件补 `holder_identity = ''`（无持有者即空闲），并发单赢家语义不变；新增不等 sleep 的 20 轮回归用例把偶发固化为必然判据。**影响**：`TASK_SVC_LEADER_MODE=mysql` 且 `replicas>1` 时，接管可能延迟到一个续租周期之后（生产上是可用性毛刺，不是双主风险）。
- **本仓 self-inflicted**：批次① 在 portal-svc 引入的 `_ = json.NewDecoder(...).Decode(...)` 被 errcheck `check-blank`（TD-71 收紧档）拦下，令 `services` job 红；改用仓库既有 best-effort 惯例（`io.EOF` 按零值继续、其余落日志留痕）。

### 工程与门禁

- **errcheck 收紧档全量收口（TD-71 收官）**：`check-blank` + `check-type-assertions` 开启后 +150 处清零（131 修 + 19 有据豁免），19 模块严格档零报点；`.golangci.services.yml` YAML 坏损修复（此前 HEAD 加载必失败，CI 实测红）。
- **`-race` 打通**：本机补 PATH（msys64 gcc 16.1.0）后开启竞态检测，全量跑根模块 + 全部服务模块，抓到两处普通测试视野外的竞态并修复。

### 升级须知

- **版本源已同步至 0.10.0**：`Chart.yaml`（version/appVersion）、`values-production.yaml` 两处 tag、`gitops/segments/production-segment.yaml` tag、`internal/version.Version`、`deploy/k8s/deployments/*.yaml` 五份镜像 tag、`deploy-opsmesh.sh` 默认 `IMAGE_TAG`。`release.yml` 的「标签==appVersion」硬门禁与 `validate-deploy-assets.sh` 第 1 节共同兜住版本一致性。
- **数据卷升级走 P0-5 迁移链路**（勿直接改 `.env` 的 `OPSMESH_VERSION` 后原地起服务）。
- **逐域开关判读**：被 `OPSMESH_SERVICE_PROXY` 停用的纯代理域，同前缀请求会以 **404** 计入该域流量桶（路由未注册）——读 `service-traffic` 时先看 `byStatus`。

### 验证

- `deploy/scripts/validate-deploy-assets.sh` → **PASS=36 / FAIL=0**；根模块 + 12 个存量服务模块 build / vet / 测试全绿。
- 两套 lint 配置均 `0 issues`（golangci-lint 2.13.2，与 CI 同版）：根 `.golangci.yml`、服务 `.golangci.services.yml`。
- 新增/收口测试：身份头治理 5 例（含非 default 租户传播直接证据）、流量聚合 10 例、RBAC 目录守护、portal/autoscaler 防回归 17 例；controlplane 全包 `-race` 由 CI `Race detector` job 复验。
- **发布链实测（tag `v0.10.0` = commit `c517df5`）**：
  - `release.yml` run `36550147538` **success**——12 个微服务 `build-and-push` 矩阵 + `github-release` 全通过（矩阵 17→12 之后的第一次真发版）。
  - GitHub Release `v0.10.0` 已发布（非 draft），assets **5 个**：`checksums.txt` + `opsmesh-0.10.0-linux-{amd64,arm64}.tar.gz` 及各自 `.sbom.json`。
  - GHCR 逐镜像实测（取 `manifests/0.10.0` 的 `docker-content-digest`，再请求 `<digest>.sig`）：**14/14 镜像 tag 可解析且 cosign 签名在位**（12 微服务 + `opsmesh-binary` + `opsmesh-agent`），无缺失。
  - **一处缺口如实登记**：`<digest>.att`（镜像级 SBOM 证明链）**14/14 全 404**——该链由 tag 之后的 `b092df5` 才引入，v0.10.0 产物不可能含它；Release 页那 2 份 `.sbom.json` 只覆盖核心二进制的 tarball，不覆盖任何镜像。镜像级 SBOM 需下一版 tag 才成为交付物。
- 同 head 的 `ci` run `36545861598`：**12 job success**（`release` skipped 属非 tag 触发预期）。其中 `services` job 在真 MySQL 后端上实跑了 task-svc 选主租约三条用例 ⇒ §5.8 之后那处「释放后同毫秒不可接管」的修复属**已复验**（本机无 Docker/无 `OPSMESH_TEST_MYSQL_DSN`，这些用例在本地只能 SKIP）。

### 已知问题（本版未覆盖，已在册）

- 五域最终裁决：`gpu` / `portal` / `autoscaler` 仍**待真实流量观察期**（取数出口已具备，见新增能力与 §5.8 口径）；`incident-svc` / `runbook-svc` 经静态取证改判为**「已接线但部署不可达、流量恒 0 是结构性的」**，不必等观察期，需按 §5.9 的三条路（转正 / 冻结 / 删除）择一。`auth-svc` 有据暂缓接通（部署侧 `AUTH_SVC_HTTP_ENABLED` 全量未设置，helm `auth_svc.enabled=false` + `storeType: memory`）。
- **三域能力缺陷（§5.9 登记，本版未修）**：gpu 指标来自 `math/rand` 且无样本时回退到模拟值（面板利用率非观测值）+ 节点表 4/6 列无数据源；incident 复盘读不到 `content`、MTTD 恒 0、时间轴 `evt.content` vs `description`；runbook 只有内存 store（重启全丢）+ 编辑器 Save 是 `alert()` 假动作。另：`operator` 角色因权限白名单不含这三域，**连页面都进不去（403）**。
- 微服务存储层测试覆盖极低（config-svc 0.7% / alert-svc 1.7% / gpu-svc 1.6% / auth-svc 2.4%）却在 prod 以 `*_STORE_TYPE=sql` 跑真 DSN——单体侧 P0-4 的修复不覆盖它们。
- TD-61 父包下沉（controlplane 顶层 134 文件 / store 96 文件）、TD-63 `buf generate` 根治、P1-7 许可与第三方合规（NOTICE / MPL-2.0 再分发）。

---

## v0.9.2 — 2026-09-27 商用就绪收口 + 发版链路加固

本次发布为**商用就绪评估收口批次**：P0/P1 全量修复、可支撑性能力补齐、发布链路从「首次真跑」推进到「带签名与 SBOM 的全链产物」，并推进 TD-60 阶段 2 三域生产路径。重切 tag `9347554` 后四条验收全部达成。

### 商用就绪收口（P0 / P1 全量）

- **P0-1 / P0-2 / P0-4 / P0-7**：预置弱口令可被公开接管（初始口令显式交付 + 首登强制改密）、生产模式 Web/REST 明文 HTTP（`--http-tls`）、主要部署资产开箱即坏（compose 端口丢失 / 监控假告警）、微服务持久化静默降级（DSN 幂等归一 + fail-fast）——真机 `verify-runtime.sh` **PASS=38 / FAIL=0**（详见 `docs/commercial-readiness-review-2026-09-25.md` §9）
- **P0-3 / P0-5 / P0-6 / P1-8**：企业版前端交付路径、迁移安全、多租户隔离、子存储失败静默降级改 fail-fast（`206247c`）
- **P1-1 / P1-3 / P1-4 / P1-5**：白名单绕过、审计哈希链防篡改（180 天）、无界内存上界、指标熔断限流（`4fd6411`）
- **P1-2 agent 身份绑定**：per-agent 密钥 + 载荷签名 + 环境隔离（`01475e6`）

### 可支撑性（P1-6）

- **新增端点**：版本 / 日志级别 / 配置转储（脱敏）/ 诊断包 / pprof，并修掉四处静默失效（`5c7a052`）
- **运行期控制**：日志级别运行期开关（匿名 POST `/admin/loglevel` 实测 401）、metrics 计数 TTL 缓存、17 服务日志接入统一管道（`205388b` `c78532e`）

### 发布链路与 CI 加固

- **镜像发布名与消费方引用收敛**：CI 发布名 ↔ chart / 文档 / operator CRD 同时对齐 + 标签策略（sha / latest / X.Y.Z，feature 分支刻意不打 latest）+ 三道防分叉门禁（含 `tr` 区间陷阱与 `helm template` 四组合实测）（`29614da`）
- **两轮发版尝试失败的根因修复**：`Dockerfile.service` COPY 不存在的 `go.work.sum`；发布矩阵混入非服务模块（tf-provider）——修复后 19/19 镜像全链发布（`c6f0a2e`）
- **镜像 job 私有 / GHCR 双路径**消除「空转绿」+ keyless 签名（cosign v2.2.4）+ SBOM（syft v1.51.1）；签名自验证改有界退避重试（GHCR 写后读窗口，判据不放宽）——最终 tag 头提交（`a939d61`）
- **CI 首跑暴露 3 处失败 + 被掩盖的第 4 处夹具缺陷**；`go mod download` 5 次退避重试；build-test 内存型 flaky 仅 OOM 重试一次；actionlint v1.7.7 入 CI（12 条 shellcheck 真修）（`68ff539` `51b0333` `184ec29` `21bae16`）
- **解除 golangci-lint 阻塞**（8 项告警，下游 7 个 job 自 2026-09-20 起全被 skip）（`b67fa59`）
- **Trivy**：agent 镜像 56 条 HIGH/CRITICAL 均无上游修复 → `ignore-unfixed` 登记留档（`0dc4ece`）

### TD-60 阶段 2（三域生产路径）

- A-2 三域生产路径补齐（`4a85fefe`）+ 切流前缺失端点（`125828962`）；task-svc M5 增强 batch-exec / canary / approval 与 schedules pause/resume 对齐（`9fba2955` `00c5310c`）
- 双轨阻塞修复：task-svc 存储错误贯穿 + auth-svc 鉴权对齐；ShadowMode 真正只读 + 裸数组响应（`d449718e` `e05c2fb`）

### 监控与交付资产

- **出厂告警对账**：告警与面板引用的每个序列经核在抓取面真实存在（`e292be4`）
- **交付脚本首次静态检查**：13 个 bash 入口 shellcheck——修掉哑按钮、口令字符集声明不实、「权限 0600」不实陈述等（`a9e4b4f`）

### 升级演练（0.9.0 → 0.9.2）

- 用真的 0.9.0 二进制 + 隔离 MySQL 建老库（17 迁移），换 0.9.2 二进制升级至 **19/19**：`019_audit_chain` 幂等放行、老用户回填 `tenant_id=default`、链校验如实标注遗留行、客户改过的口令哈希不被 seed 覆盖
- **实抓缺陷**：预置账号的强制改密标记随每次重启复活（客户可见）——改为仅当哈希仍等于预置口令时才补标记，回归测试 + 变异检验证明会红；修复含入最终 tag（`375f7549`）

### 已知问题

- Prometheus `/metrics` 暴露面此时仍限于 alert / device / task 三个服务（缺口已列入后续批次）
- agent 镜像 56 条 HIGH/CRITICAL 为无上游修复（`ignore-unfixed` 登记在案）

### 验证

- 重切后四条验收全部达成（tag `9347554`，run `36327166836`，19/19 job success）：① Release assets 5 个；② 核心镜像 `:0.9.2` 可解析且 `.sig` 200；③ 微服务镜像 17/17 发布；④ 17/17 微服务镜像带 `.sig`（加核心共 19/19）+ 17 份 SBOM 产物
- 静态门禁 `validate-deploy-assets.sh` → PASS=30 / FAIL=0 / SKIP=0（CI step 级证据）
- 同 tag 的 `ci` run 有一处 actionlint style 级红（`release.yml:163` SC2004，不影响产物链），已事后修复

---

## v0.9.1 — 2026-09-17 全面评估修复（35 项发现全量落地）

基于 6 维度全面评估（架构 / 质量债务 / 测试 CI / 安全 / 文档契约 / 运维部署），35 项发现全部修复。

### 高风险（H1–H8，全部修复）

- **H1**：controlplane 5 个超长文件拆分为 22 个 ≤500 行（`a2546b6`）
- **H3**：gRPC AgentService 适配层解耦（`ec835b7`）；**H2** 注释修正（`7c7d100`）；**H4** 文档包数统一 + CI 校验（`446782f`）
- **H5 / H6 / H8**（`cab1c7d`）：Operator Privileged → capabilities 白名单；MySQL 明文密码 → SecretKeySelector；Operator 补齐 metrics / probe / resources / securityContext
- **H7**：微服务端口统一 9091 + ServiceMonitor（`7c7d100`）

### 中风险（27 项，全部修复）

- **M1–M15**：文档对齐 / 供应链加固 / 代码安全加固；**M7** KMS provider 实现（HTTP API 解密）；**M14** 根模块路径合法化
- **S1–S12**：API Key 熵 / mTLS / 签名校验 / ChainProvider 降级等

### TD-60 阶段 2 双轨批次（并入本 tag）

- 阶段 2 第一批：task-svc 双轨对照补齐（`a4d819d`）；D1 device-svc HTTP 网关接入 + Shadow 模式（`7aeb388`）；D2 Discovery 真实化（`1e1d0aa`）
- A1+A2 auth-svc 方案 B 用户中心后端（`3aae39b` `1761793`）；双轨观察 GH Actions 落地 + 双 NULL 扫描 bug 清剿（`07447da` → `9506f8c`）
- 第十二轮：技术债 TD-60~64 全量复核 + 留档小项清零（`be272e8`）

### 产物说明

- **本版本没有镜像与二进制产物**：Release 为空壳（`assets=0`）——经核由打 tag 时创建，两条发布路径当时均判 skip，流水线自身门禁正确（详见 `CHANGELOG.md` 2026-09-26 条目）。发布链问题在 v0.9.2 期间修复，重切标签后完成首度全链产物交付

### 验证

- `go build ./...` ✅ / `go vet ./...` ✅ / `golangci-lint run ./...` 0 issues ✅ / `go test ./...` 57 包全过 ✅

---

## v0.9.0 — 2026-09-05 UI 覆盖面清零 + 六域微服务接线 + 安全清零

### 版本亮点（相对 v0.8.0）

- **UI 覆盖面清零**：20 个后端域补齐管理页面（19 view + 19 api 封装 + 46 路由 + i18n 中英对齐）——此前只能 curl 操作的域全部可视化（计费 / API Key / 网关路由 / 审计事件 / 通知渠道 / 定时任务 / 自动化 / Webhook / 脚本 / 工单 / SLO / 流量策略 / 流水线 / ArgoCD / 合规 / HA / 备份 / 配额 / 租户）
- **前端 P0-P3 功能补齐**：企业版多子域（Helm 应用商店等）+ 个人版功能域 + 幽灵 API 修复
- **六域微服务接线闭环**：controlplane 聚合层（`service_proxy` 五域反向代理 + `bot_bridge` ChatOps Web 命令台）+ RBAC 12 权限点 + 部署配置（5 服务 Dockerfile + compose + helm values，默认 disabled 零行为变化）
- **测试规模翻倍**：前端 631 → **1121 用例**全绿；**pkg/ 12/12 包全覆盖**（+130 用例），测试驱动实抓 3 个真 bug——migrate `Rollback` 记账反向（真实 MySQL 回滚必炸）、tenant `RequireTenant` 403 不可达、tenant `EnforceQuota` 数据竞争（CI `-race` 实测）
- **安全清零**：CVE-2026-84304（grpc HIGH）10 模块升 v1.83.1；openssl / musl CVE 随 alpine 3.23 + `apk upgrade` 修复；GO-2026-5932（openpgp）经符号级不可达确认后豁免留档；36 文件 BOM 污染剥离；Trivy 扫描报告 artifact 取证通道
- **其他**：`database-design.md` 补档 55 表（007-017 迁移全量入档）

### 验证

- 发布链第二次全链真跑：镜像 8/8 + goreleaser 13/13 ✅
- 前端 vitest 1121/1121 ✅

---

## v0.8.0 — 2026-09-01 CI 全绿攻坚 + 首次全链发布

五 / 六 / 七轮合并发布：从「CI 从未跑通」到 11/11 job 全绿，并完成首次真实全链发布。

### 安全

- **修复生产越权**：裸 `X-Tenant-ID` 头可冒充任意租户（E2E-sec 实测 200 穿透）——`requireAuth` 下默认 401，显式 `--trust-gateway-headers` 才放行
- **修复生产静默丢数据**：MultiSchemaStore 从未建 schema，首租户写入即失败且静默——先建库再连
- **备份 DATA RACE**：CI `-race` 实证的指针竞争——goroutine 持独立副本
- **依赖 CVE 清零**：x/crypto CRITICAL + x/net HIGH 等，19 个模块全部升级

### CI/CD

- **11/11 job 全绿**（23 连红 → 全绿，19 个修复提交）：lint 112 项、E2E-sec 78 用例、agent OOM 三层根因、MySQL 8.0 保留字迁移链修复
- **release 全链首次真跑打通**：6 微服务镜像（GHCR + Trivy 零 HIGH/CRITICAL）+ 二进制产物
- runtime 基础镜像 alpine:3.19（EOL）→ 3.23 升级

### 告警正确性

- notifyLoop 水位线跨租户漏推 → **AlertID 指纹去重**（对乱序 / 时钟偏差免疫，推送失败撤销下轮重试）

### 部署

- Helm 微服务部署通道（18 服务 range 模板，默认 enabled=false 零行为变化）

### 验证

- Release 5 个资产：linux/amd64 + arm64 tar.gz + SBOM×2 + checksums.txt（amd64 实测 SHA256 与 checksums.txt 逐字节一致）
- GHCR 6 微服务镜像带 `0.8.0` / `latest` / 每 SHA 标签，Trivy 扫描零 HIGH/CRITICAL

---

## v0.5.0 — 2026-08-24 文档全面同步批次

本次发布为**文档同步批次独立发版**，聚焦 2026-08-24 文档全面同步、第三轮安全终审修复、前端 P0/P1/P2 修复、质量与覆盖率提升以及部署加固。本次版本号独立于内核演进主线（内核已到 0.7.0），用于标记文档与配套修复的发布节点。

### 新功能

- **README 功能矩阵扩展**：功能域从原范围扩展为 14 个（设备管理 / 任务执行 / 监控告警 / CMDB / 日志检索 / 编排部署 / OS 优化 / 中间件部署 / K8s 管理 / 用户中心 / 审计日志 / 联邦 / SSE 实时推送 / 工作流），对齐 `docs/feature-design.md` F1–F18 与 `docs/product-roadmap.md` M1–M4
- **README 技术栈章节**：新增「技术栈」章节（Go 1.26 + Vue3 + Vite + Pinia + MySQL + Redis + gRPC + OTel）与「internal 包职责（30 个）」章节，按 7 个领域分组列出全部 internal 包
- **API 端点补全**：
  - `GET /api/v1/devices/{id}/metrics`（设备监控指标，支持 `?range=15m|1h|2h|6h|24h` 历史时序）
  - K8s 资源管理章节补全 15 个端点（namespace / pod / deployment + scale/restart/rollback / service / configmap / secret / node / dashboard / health）
- **技术债登记**：新增 TD-50~TD-54（controlplane 覆盖率 / helm 覆盖率 / discover-discovery 边界 / 文档同步 / 版本发布流程）

### 改进

- **文档边界澄清**：明确 `internal/discover`（设备发现，控制面→网段找设备）与 `internal/discovery`（控制面服务发现 + 负载均衡，agent→控制面 failover）的边界
- **快速启动补全**：README 快速启动补充 docker-compose / Helm / systemd 三种部署方式
- **开发指引补全**：README 开发指引补全 30 个 internal 包（新增 alertengine / approval / circuitbreaker / discovery / helm / k8s / otelx / provision / secrets）
- **交付清单刷新**：DELIVERY.md 代码规模刷新至 2026-08-24（179 源码 + 167 测试 = 346 Go 文件，84 前端文件，34 包），功能交付清单对齐 14 个功能域
- **构建上下文瘦身**：`.dockerignore` 补全，构建上下文从 ~250MB 缩减至 215KB
- **工具链锁定**：toolchain 锁定 go1.26.6，解决多版本冲突

### 修复

#### 安全（第三轮终审 P0/P1/P2）

- **多处安全漏洞与部署阻断修复**（`35e2375`）：security/deploy/store 多处安全漏洞与部署阻断修复
- **refresh token 过期清理**（`5199f4e`）：周期清理过期刷新令牌 + blacklist，避免 goroutine 泄漏
- **demo JWT 默认密钥移除**（`f0fc51e`）：未设置 `OPSMESH_JWT_SECRET` 时二进制自动生成随机密钥（重启后旧 token 失效），生产务必显式注入
- **rows.Err() 补齐 20 处**（`f0fc51e`）：SQL 迭代错误路径覆盖
- **Dockerfile digest 钉死**（`af9a914`）：base image 摘要固定，防供应链漂移

#### 前端

- **HttpOnly Cookie 会话恢复**（`3af70a7`，P0）：修复 SSE 帧分割边界残留
- **SSE 401 刷新重连**（`612d59b`，P1）：URL 编码统一 + i18n 错误消息
- **列标题 i18n 化**（`20629b2`，P2）：vite 代理环境变量 + eslint 恢复 no-v-html + 移除 msw
- **E2E 断言改用 data-testid**（`85d4d2f`）：替代中文文案，防语言切换失败

#### 质量

- **去 AI 化全面收尾**（`9014081`）：注释 / 标识符 / 文档清理 + TestExecute_Timeout 阈值修复
- **log.Fatalf → return error**（`e3f9324`，P1）：错误处理规范化
- **flaky 测试根治**（`08827f8`）：CMDB 节流测试与采集耗时解耦 + E2E 超时预算放宽

#### 部署

- **HPA replicas 冲突修复**（`5199f4e`）：Helm Chart HPA 与 Deployment replicas 去冲突
- **NetworkPolicy 补全**（`5199f4e`）：Helm Chart 网络策略加固
- **pipefail 补全**（`5199f4e`）：CI shell 脚本 pipefail 加固

#### CI

- **CI release 触发/secret 复用修复**（`cb2f58a`）：审计遗留问题修复
- **SSE 契约/canceled 拼写修正**（`5199f4e`）：五态 dead_letter 修正

### 覆盖率提升

- **store 包覆盖率 75.7%**（`3e86452`）：BadDB 方法覆盖 SQL 错误路径（49.8% → 57.5% → 75.7%）
- **6 个低覆盖包补全**（`17708be`）：
  - grpcx：99.5%
  - otelx：97.2%
  - secrets：96.4%
  - authctx：93.1%
  - cmdb：95.4%
  - deploy：81.0%

### 已知问题

- `internal/controlplane` 单包 ~14.5k 行待拆分；`memory.go` 2020 行待按域拆分（见 `docs/tech-debt.md`）
- agent 每次 RPC 重新 Dial 无连接池；Windows agent 仅可编译不可用
- 前端 E2E 真实后端 spec 仅覆盖健康检查；核心交互流程待补充
- demo 模式下未显式注入 `OPSMESH_JWT_SECRET` 时，重启后旧 token 失效（设计如此，生产务必显式注入）

### 升级指南

1. **备份现有数据**：升级前务必备份 MySQL 数据与配置文件
2. **显式注入 JWT 密钥**：本次移除 demo JWT 默认密钥，生产环境必须显式设置 `OPSMESH_JWT_SECRET` 环境变量，否则重启后旧 token 全部失效
3. **更新工具链**：本地开发环境请对齐 Go 1.26.6（toolchain 已锁定）
4. **检查 HPA 配置**：若启用 Helm Chart HPA，确认 Deployment replicas 与 HPA minReplicas 不冲突（本次已修复 Chart，但自定义 values 需自查）
5. **重建镜像**：Dockerfile base image 已 digest 钉死，建议执行 `docker compose up -d --build` 强制重建镜像
6. **验证**：升级后执行 `opsmesh --version` 确认输出 `0.5.0`，并检查 `/healthz` 与 `/readyz` 端点

### 验证

- `go build ./...` ✅
- `go vet ./...` ✅
- `go test -timeout 300s ./...` ✅

---

## 历史版本

- **v0.7.0**（2026-08-16）：CMDB 关系图谱可视化 + 全文本检索倒排索引 + 多集群联邦发布 + 13 个核心设计文档建立 + 测试覆盖率提升。详见 `CHANGELOG.md`。
- **v0.1.1**（2026-08-07）：部署配置对齐修复 + 测试覆盖率提升 + 前端企业版功能对齐 + 性能优化 + 安全加固。详见 `CHANGELOG.md`。
- **v0.1.0**（2026-08-01 ~ 2026-08-06）：初始版本，控制面 + Agent 双模式架构及核心功能。详见 `CHANGELOG.md`。
