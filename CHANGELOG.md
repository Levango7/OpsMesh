# Changelog

本文件记录 OpsMesh 所有重要变更。格式参考 [Keep a Changelog](https://keepachangelog.com/)，版本号遵循 [Semantic Versioning](https://semver.org/)。

> 当前最新已发布版本：`v0.18.2`（**tag `v0.18.2` → 发布提交 `5b5ff2c9`，Release 2026-12-29 22:41:19Z 上线、assets=5（双架构 tar.gz + 双 SBOM + checksums）；发布链全绿：tag ci run 52605030673 attempt 2 completed/success（14 测试 job + release job 含 goreleaser/二进制 smoke 全绿）、release run 52605030771 attempt 2 completed/success（ci_green → build-and-push 12/12 → promote → verify-preflight → github-release → verify-artifacts 全绿）；Release 正文由 body_path 自动写入含「能力降级清单」；本机独立回核 `verify-release-artifacts.sh 0.18.2` → `PASS=8 FAIL=0`**；**发布过程如实记录：attempt 1 因 ci_green 75 分钟 deadline 到点（tag Race detector -count=3 耗时 49m、build-test 30m，总 ~87m）判红后 rerun attempt 2 全绿；deadline 已前移修复（120min，#385）**）。 上一版 `v0.18.1`（**tag `v0.18.1` → 发布提交 `1731171a`，Release 2026-12-29 09:06:13Z 上线、assets=5（双架构 tar.gz + 双 SBOM + checksums）；本机独立回核 `verify-release-artifacts.sh 0.18.1` → `PASS=8 FAIL=0`——14/14 镜像 `:0.18.1` 与 `:1731171a` 同 manifest digest、`.sig`/`.att` 齐全、chart 渲染引用全部可解析、Release 正文已用 `gh release edit` 修复为含「能力降级清单」**；**如实注明 incident：tag 时 4 处发布链 CI 脚本缺陷使 tag ci `release` job 与 release `verify-artifacts` job 判红，由 PR #382 在 main 修复并以 `v0.18.2` 补丁版重发完整绿链**）。上一版 `v0.18.0`（**tag 与产物于 2026-11-07 生成，发布提交 `f4e08f2`，Release 2026-11-07 08:58:06Z 上线、assets=5（双架构 tar.gz + 双 SBOM + checksums）**；**发布链 28 个 job 全绿（含「发布前回核」「发布物回核」）；切 tag 前置：该发布的 main 推送 CI run `42350616936` 全绿后才切 tag——让 tag 构建成为 `:f4e08f2` 的最后写者，`:f4e08f2` 与 `:0.18.0` 因此同 digest；本机独立回核 `PASS=8 FAIL=0`——14/14 镜像 `:0.18.0` 与 `:f4e08f2e76c5a93e325f1c35edf443080c713ceb` 同 manifest digest、`.sig`/`.att` 齐全、chart 渲染引用全部可解析、Release 正文含「能力降级清单」**）。上一版 `v0.17.1`（**tag 与产物于 2026-11-03 生成，发布提交 `7315622`，Release 04:34:05Z 上线、assets=5（双架构 tar.gz + 双 SBOM + checksums）**；**发布链 28 个 job 全绿（含「发布前回核」「发布物回核」），tag 的 ci run 13/13 绿；本机独立回核 `PASS=8 FAIL=0`——14/14 镜像 `:0.17.1` 与 `:7315622` 同 manifest digest、`.sig`/`.att` 齐全、chart 渲染引用全部可解析**。上一版 v0.17.0（**tag 与产物于 2026-11-02 生成，发布提交 `ddec516`，Release 02:17:09Z 上线、assets=5**；其 release run `41376901208` 红在「发布前回核」门禁自身把 `--pre-release` 当版本号的缺陷（`6a5364a` 修），产物 14/14 存在；**但 `opsmesh-binary`/`opsmesh-agent` 的 `:ddec516` 被同日 main 推送构建二次覆盖 ⇒ ⑤「同 digest」不成立，按 owner 裁定该 tag 不改写**，根治规则见下方 [0.17.1] 节）。上一版 v0.16.0（**tag 与产物于 2026-10-26 生成，发布提交 `267a104`，Release 00:00:44Z 上线、assets=5（双架构 tar.gz + 双 SBOM + checksums）**；**发布链「发布物回核」等 tag 的 ci run 收敛后自验通过、全 job 绿——TD-95 机制在 v0.15.0 首验后于本版复用成功**。上一版 v0.15.0（**tag 与产物于 2026-10-13 生成，发布提交 `5eba13f`，Release 17:22:00Z 上线、assets=5（双架构 tar.gz + SBOM + checksums）**；**发布链「发布物回核」首跑即绿——29m14s，期间按新逻辑等 tag 的 ci run 收敛到终态，无任何人工重跑**，这正是 TD-95 的交付判据。上一版 v0.14.0（**tag 与产物于 2026-10-13 生成，发布提交 `f4968bb`，产物回核 `PASS=8 FAIL=0`（含 14/14 镜像 `:0.14.0` 与发布提交同 manifest digest）**；其回核 job 的红是门禁自身缺陷、产物完好，见下方 [0.14.0] 与 release-notes 的更正说明）。上一版 v0.13.0（**tag 与产物于 2026-10-07 生成，并已通过发布物回核**：`deploy/scripts/verify-release-artifacts.sh 0.13.0` ⇒ `PASS=8 FAIL=0 UNVERIFIED=0`，含"14 个镜像的 `:0.13.0` 与发布提交 `c4d69b6…` 指向同一 manifest digest"这一项）。上一版 `v0.12.0`（2026-10-04 首次真实发布；此前 2026-10-03 曾把清单/Chart 钉到 0.12.0 却从未打 tag、GHCR 上也没有 0.12.0 镜像，按生产默认值安装的客户直接 ErrImagePull，见该节开头）。再上一版 `v0.11.0`（2026-10-01，可观测性语义收口 + 镜像级 SBOM 证据链 + 三域转正 + 许可合规工程化）、`v0.10.0`（2026-09-29，TD-60 阶段 2 收口）。第九轮（UI 覆盖面+六域接线）、第十轮（部署配置+pkg 测试+3 真 bug）、追加固化（BOM 剥离+CVE 修复）+ 前端 P0-P3 功能补齐均归入 v0.9.0 发布。


## [0.18.2] — 2026-12-30（补丁版：发布链 CI 脚本修复，应用代码同 v0.18.1）

> 本版为 **patch 补丁版**：应用代码/镜像内容与 v0.18.1（`1731171a`）相同；仅合入 v0.18.1 首发暴露的发布链 CI 脚本修复（PR #382，`68aebb7a`）。
> 归集范围：`1731171a..68aebb7a`（仅 CI/脚本/文档；详见 `docs/release-notes.md` 的 v0.18.2 小节）。

- **v0.18.1 首发 incident（如实记录）**：tag `v0.18.1` → `1731171a` 于 2026-12-29 09:06:13Z 发布，14 镜像与 5 个 Release assets 齐全、
  本地独立回核 `verify-release-artifacts.sh 0.18.1` → `PASS=8 FAIL=0`；但 tag 时暴露 4 处发布链 CI 脚本缺陷，使 tag ci 的 `release` job
  （smoke 短哈希断言写死 7 位 vs goreleaser 实测 8 位）与 release.yml 的 `verify-artifacts` job 判红、Release 正文因 runner 丢弃 `body`
  job output 而缺失（已用 `gh release edit` 修复为含「能力降级清单」）。tag 受 ruleset 保护不可变，故以 v0.18.2 补丁版重发完整绿链。
- **ci_green 同 SHA 取消竞态**（#382）：改按本 tag 的 ci.yml run（`head_sha`+`event=push`+`head_branch==GITHUB_REF_NAME`）取 jobs，
  不再受同 SHA 的 main push run 被并发取消遗留的 `cancelled` check-run 影响。
- **wait-tag-ci.sh --pre-release**（#382）：pre-release 判据移到「终态即判」之前（整条 run completed/failure 但仅 release job 失败、
  其余全绿时按已收敛处理）；selftest 加 H/I 两例（9/9）+ 变异反证。
- **Release 正文传递**（#382）：新增 `deploy/scripts/release-notes-section.sh` 单一提取实现；`github-release` 用 `body_path` 文件传入，
  避开 actions/runner 的 `Skip output 'body' since it may contain secret.` 过滤。
- **tag release smoke**（#382）：commit 断言改为「≥7 位且是 `GITHUB_SHA` 前缀」。
- **门禁**（#382）：`validate-deploy-assets.sh` §17 接受两种 ci_green 实现。
- **版本源**：`0.18.1` → `0.18.2`（Chart / values-production / gitops segment / 5 份 K8s deployment / compose / deploy 脚本 / internal/version）。


## [0.18.1] — 2026-12-29（安全加固 + 租户严格隔离 + 发布链门禁 + OpenAPI 全量覆盖 + TD-60 代理收口）

> 本版归集 `v0.18.0..856f0688` 共 **366 个提交**（2026-12-10 原冻结点 `0cf5f1fb` 前 160 个 + 2026-12-11~12-29 追加 206 个；
> 按 patch 线发布——owner 决定，实际规模为 minor 级，详见 `docs/release-notes.md`）。
> 下列 `###` 子节为本版归版的工作块：`### 2026-12-29` 为 12-23~12-29 的汇总块，其后 10 个为原 `[Unreleased]` 块（12-13~12-22）
> 逐字折叠（标题由二级降为 `### `）。

- **租户身份可验证性**：`pkg/tenant` 在 `X-Tenant-ID` 与 JWT `tenant_id` 冲突时一律 403，
  不再静默头覆盖或降级 `default`；device/task 改 `RequireTenant` 并拆 infra/api 分层。
- **11 服务 JWT 接线**：Helm `jwtEnvName` 3 → 11；此前 8 服务 `authSecret` 恒空。
- **网关 RS256 租户凭证**：`--jwt-public-key` 配置后接受网关 token，仅取 `tenant_id`。
- **AI/告警能力**：LEVEE mTLS 投递、相似告警去重、LOF 检测、PagerDuty、容量预测、
  每租户 outbox 配额、副本切换 Proposal、告警处理结果展示。
- **安全**：运行镜像 HIGH CVE 清除、控制面租户 fail-open 收口、base64 Strict、install 白名单。
- **部署资产**：版本字面量全部 = `0.18.1`，`validate-deploy-assets.sh` 对账通过。
- **安全加固 D1–D8（12-26~29）**：空租户 fail-closed 归一（`SameTenant` 132 处 + 防回流门禁）、审批租户隔离、
  空 scope API key 创建拒绝、human-only 审批与自审批拒绝、生产任务强制 ApprovalRequired、compose 默认 sql+MySQL 选主、
  coord-gate 严格校验 + selftest 接 CI、tag CI 全绿才发版/`:latest`、死工件收口（`AcquireAIChangeLease`、`<pre>` 原型页退出导航）。
- **发布链**：`wait-tag-ci --pre-release` 消除 verify-preflight 与 `ci.yml` release job 的循环等待；
  `verify-artifacts-ci.sh` 的 `UNVERIFIED > 0` 一律判红（不再 warning 放行）。
- **OpenAPI**：`scripts/openapi-sync.py` 生成器 + 496 条缺失路由补全（653 注册全覆盖，674 paths / 753 ops）+ CI 覆盖门禁。
- **TD-60 / D-1**：batch/canary 代理改走 task-svc（device→agent 翻译 + batchStore 持久化 + CanaryStore 接线）；
  D-1 独立审计与 M1/L1/L2/L3/Nit 修复（#378 #380）；device/task 真栈冒烟、B1–B5 收口；ABAC M4 收尾归档（默认 off）。

### 2026-12-29（安全加固 D1–D8 + 空租户 fail-closed + OpenAPI 496 + 发布链门禁 + TD-60 代理收口）

- **空租户 fail-closed 归一**（#369）：`pkg/tenant.SameTenant` / `tenantguard.TenantSame` 把空 `X-Tenant-ID`/空租户统一归一到 `default`，
  收口控制面 + task-svc/device-svc/log-svc 共 132 处 `TenantID != "" && ...` 的 bypass 写法；新增 `internal/gates` 防回流门禁
  （扫 `internal/controlplane/**` 与 `services/**`，出现旧形态即红）。
- **安全加固 D1–D8**（#343 #359 #361 #362 #363 #364 #369）：
  - 审批租户隔离统一（approval / task approval 交叉租户拒绝）、空 scope API key 创建拒绝（fail-closed）、
    human-only 审批与自审批拒绝、生产任务创建全路径强制 ApprovalRequired；
  - compose 默认 task-svc 改 `sql` + MySQL 选主（D5 出厂配置分裂修复）；
  - coord-gate 严格校验 + selftest 接入 CI（D7）；tag 的 CI 全绿才发版 / `:latest`；
  - 死工件收口（D8）：删 `AcquireAIChangeLease`、`principal_type` 凭据推导、`<pre>` 原型页退出导航；
  - 控制面 5xx 不再泄漏原始 setenv 错误（#343）；`event-bus=kafka` 构造失败启动期 fail-fast（#339）。
- **发布链门禁**（#371 #372）：
  - `wait-tag-ci.sh --pre-release`：`verify-preflight` 在标签 run 未完成时按已收敛 job 判定，消除与
    `ci.yml` release job 的循环等待；失败 job 名字提前暴露。
  - `verify-artifacts-ci.sh`：`UNVERIFIED > 0` 不再 warning 放行——一律判红并要求重跑；`rc != 0` 但 FAIL=0/UNVERIFIED=0
    的异常汇总同样判红。
- **OpenAPI 全量覆盖**（#370）：新增 `scripts/openapi-sync.py`（纯 stdlib 扫描 `internal/controlplane` 路由注册，
  支持 `HandleFunc`/`Handle` 与 `for _, t := range []string{...}` 动态路由、方法推断与 doc 注释回退），
  补全 496 条缺失路由（476 新增 + 20 由旧路由补全），`docs/api/openapi.yaml` 653 注册全覆盖（674 paths / 753 ops，旧 178 条逐字未动）；
  CI `build-test` 增加 `--check` 覆盖门禁（缺口必须为 0）。
- **TD-60 / D-1 代理收口**（#347 #348 #351–#358 #366 #368 #373 #375 #377 #378 #380）：
  - D-1：控制面 batch/canary 代理改走 task-svc（device→agent 翻译、batchStore 持久化、CanaryStore 接线）；#378 修复独立审计
    M1/L1/L3——`X-User-Id` 透传落到 `createdBy`/canary 审计 userID（仅无 token 身份时采信）、`maxRetries` 三入口透传、
    全失败批次本地回落记录在 task-svc 不可达时仍可查；#380 收尾 L2/Nit——`displayDeviceIDs` 透传 + 状态回映优先原始
    deviceID（同 agent 多设备不再显示错设备）、batch-exec 代理成功路径刷新队列深度指标、canary service 租户校验改 SameTenant；
  - device 真栈冒烟脚本（MySQL 8 + Redis 7，#375）、task 真栈 Go/No-Go 冒烟（PASS=14）、
    B1 agents v1 契约、B2 真栈 Playwright（license 注入 + UI/batch spec）、B3 MySQL 门控（1244 pass/0 fail/18 skip）、
    B4 文档漂移刷新、B5 台账收口；P5 device 基线采集脚本 + 影子读对账方案（#377，仅工具/模板，真实数据未采、不宣称闭环）；
  - 12-23~12-29 期间还有：k8slifecycle SSH 凭证 P0 修复、HA 路由挂载、device federation 下沉（共享 `pkg/federation`）、
    k8slifecycle 节点清单源 + 软回退热切、ABAC M4 收尾归档（默认 off、kill switch 保留）、
    S5 device Go/No-Go 记录（#368/#373）、S7 kill-switch 本地缩比预演、60min real-stack soak lab、规模化压测 1k/2k/5k（#355）、
    人工建议评估入口（#346）、event-bus fail-fast、axios 1.21.0（CVE-2026-139876 HIGH）、Race detector 超时预算上调（#347）。
- **文档与账本**：文档漂移刷新、S5 签字记录、owner 决策落盘（T-2 收口点 ① + 切流窗口 A + device 关单，12-25；12-28 D-1 后软回退语义；
  12-29 device 50% 切流窗口顺延），CHANGELOG 工作块折叠。

### 2026-12-22（AI 变更治理：OpsMesh→LEVEE mTLS 客户端证书签发与轮换 runbook）

- 新增 `docs/runbooks/aiops-levee-mtls-cert-rotation.md`：补齐 P0-1 欠的「证书签发/轮换 runbook」——覆盖 OpsMesh→LEVEE mTLS 客户端身份模型（`spiffe://<trust-domain>/tenant/<id>/service/opsmesh` URI SAN、LEVEE `--http-client-ca`）、首次签发（openssl 命令与 SAN 约束）、部署接线（`OPSMESH_AIOPS_LEVEE_TLS_CERT/KEY/CA`）、验证（`opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds` 指标 + 日志 + 端到端投递）、客户端证书免重启轮换（`--aiops-levee-tls-reload-interval` 原子重载、失败保留旧身份）、CA 轮换（重叠信任）、回滚与故障排查。
- 明确边界：证书签发/分发/吊销仍为人工步骤，未自动化；仅文件内容可轮询重载，路径/flag 变更仍需重启 OpsMesh；部署验收仍需按实际环境补齐。
- 同步更新 `docs/plans/ai-change-p0-p1-2026-11.md` 的 P0-1 状态与「下一刀顺序」。

### 2026-12-19（工程收尾：CI 降频 + 发布单一所有者 + 文档/账本切片）

- **CI 降频（`ci.yml` race job）**：PR 上 `-count=1`、main 推送与 `v*` tag 保留 `-count=3`（实测 `-count=3` 近 4 次 43.7–59.3 分钟，长期是 PR 关键路径；PR 单跑约 1/3，build-test 的 `-race + coverage` 腿仍在）。`release` job 的 needs 不变（tag 上仍是完整门禁）。
- **新增 `deploy-scripts` 快检 job**（无 needs，约 1 分钟）：把 `changelog-fold-gate.py` + 自测、`upgrade-rehearsal.sh` 契约（LF / `bash -n` / 样本数 13红5绿18 / 4 处 `judge_*` 接线 / 无 `BASE_DSN` 时 `--selftest` exit 2）从 `security` job（needs build-test，约 30 分钟才跑到）左移到 PR 首分钟；`security` 的 `validate-deploy-assets.sh` §16/§25 保持不动。
- **发布单一所有者**：`release.yml` 的 `github-release` 是 Release 对象与正文的唯一创建者（`docs/release-notes.md` 本版小节 + 三条硬断言，在 `promote` + `verify-preflight` 之后）；`ci.yml` 的 `release` job 在 goreleaser 前轮询等待该 Release 存在（上限 25 分钟，超时判红并指路 `release.yml`），随后只补二进制产物（`.goreleaser.yml` 显式 `release.mode: keep-existing`，不改正文）；`validate-deploy-assets.sh` §17 增补断言钉住该性质。顺带修 `gh release upload` 的 tag 形态（`${GITHUB_REF_NAME#v}` → `${GITHUB_REF_NAME}`：Release tag 是 `vX.Y.Z`，此前只有配置 `COSIGN_PRIVATE_KEY` 才会执行到）。
- **CHANGELOG 切片**：986 KB → 约 16 KB；`v0.18.0` 及更早各 minor 系列**原样**切至 `docs/changelog/v0.1.md … v0.18.md`（逐字未改写，索引 `docs/changelog/README.md`）；`CHANGELOG.md` 保留顶部版本引用块（未动）、全部 `[Unreleased]` 块与 `v0.18.1` 标题+摘要+归档指针；归版门禁（`changelog-fold-gate.py`）仍通过。
- **账本归档**：`docs/COORDINATION.md`（307 KB，2026-10-03~10-26 散文日志九十六则）原样移至 `docs/archive/COORDINATION-2026-10.md` 并留指针桩；`docs/CLAIMS.md` 132 KB → 60 KB（2026-12-17 前条目原样切至 `docs/archive/CLAIMS-2026-12-04-to-12-16.md`，一条销 INBOX 旧认领的 RELEASE 行保留）；同时给 8 条过期未闭环 CLAIM 补 `[RELEASE]` 销号——main run `50403514944` 的 `Coordination Gate` 红即由此产生，销号后 `coord-gate.py` issues=0。
- **路线图/交付**：`docs/product-roadmap.md` 增补 M5（工程收敛）；`DELIVERY.md` §7 CI job 数 14 → 16，补 race 降频与发布单一所有者说明。
- 未做：`t.Parallel()` 批启用（race 已不在 PR 关键路径；批量改 883 个测试文件需逐包审计共享状态，单列后续批次）；`kind` 冒烟。

### 2026-12-18（gpu-svc 删除死包 internal/cache）

- 删除 `services/gpu-svc/internal/cache`（`redis.go` + `cache_test.go`）：全仓零 importer，`go-redis` 在 gpu-svc 内仅被此包引用；刻意不改 `go.mod`（未用 require 无害），避免许可证清单「模块@版本」集合漂移——`go-redis v9.22.0` 仍由根模块及 alert/auth/config/device/portal 提供，集合不变。
- 验证：`cd services/gpu-svc && go build ./... && go test ./...` 全通过（无 cache 依赖残留）。

### 2026-12-18（依赖 CVE：brotli 升级消除 GO-2026-6888）

- `github.com/andybalholm/brotli` `v1.1.0` → `v1.2.8`：`govulncheck ./...` 原报该模块 `GO-2026-6888`（本项目仅「导入但未达脆弱符号」，但仍在依赖树内），升级到含修复的版本后扫描干净。根模块与 `alert-svc`/`device-svc`/`task-svc` 三个子模块同步升级（它们的 `go.sum` 也进入许可证清单），并同步更新 `docs/third-party-licenses.md`（许可证门禁按 `模块@版本` 集合相等判定，版本漂移必须回改清单）。
- 仅依赖版本变更，`pkg/compress` 使用的 `brotli.NewReader`/`NewWriterLevel`/`BestSpeed` 接口与压缩行为不变。
- 验证：`go build ./...` 通过，`go test ./pkg/compress` 通过，`govulncheck ./...` 无漏洞；`go vet ./...` 干净。

### 2026-12-17（alert-svc 升级引擎接线：告警触发即进入升级状态机）

- 修复 `services/alert-svc` 升级引擎"已建成未接线"：此前 `Escalator.StartEscalation` 全仓零调用，后台 `checkEscalations` 遍历的 `escalations` 恒空，P1「未确认→升级上级」实际从不工作；`SetNotificationFunc` 亦从未接线，通知回调为 nil。
- 新增 `Escalator.StartForAlert(tenantID, alertID)` 作为生产入口：`Evaluate` 触发告警后按**租户唯一启用策略**进入升级状态机（0 条跳过、多条视为歧义返回错误不臆测、同告警幂等）。
- `Service.SetEscalationStarter` 注入；`main` 接线：PagerDuty 启用时把每个升级级别经 `TriggerEvent` 外发（级别 `channels` 为空或含 `pagerduty` 才外发，其余通道未实现则仅推进状态），未启用则只推进状态。
- 不改告警触发判定（`Evaluate` 的 firing 逻辑不变）；升级失败按 best-effort 只记指标 `alert_escalations_started` + 日志，绝不影响评估。
- 验证：新增 escalation 4 例（单策略启动/幂等/无策略不启动/多策略歧义）与 service 1 例（触发即调用、未触发不调用）；`go test ./services/alert-svc/...` 全 12 包通过。

### 2026-12-17（TD-60 #4 方案 A：task-svc 调度单权威 + 事件权威接线）

- **task-svc 调度单权威（TD-60 #4 方案 A 收口）**：`TASK_SVC_OWNS_NEW_TASKS=true` 时控制面不再启动本地 `scheduleLoop`/`reclaimLoop`，定时派生与租约回收只由 task-svc 的 scheduler 执行，杜绝双引擎重复派生；新增 `internal/gates` 归属门禁（两条 loop 必须位于归属开关块内）与开关判定单测。默认行为不变。
- **task-svc 事件权威接线（TD-60 #4 方案 A，第一步）**：新增服务间回灌端点 `POST /internal/v1/{events,audit}/ingest`（服务令牌、租户交叉校验、事件类型白名单；未配置密钥时 503）；task-svc 设置 `TASK_SVC_CONTROLPLANE_URL` 后由 `events.HTTPIngest` 回灌任务事件，`/api/v1/events` 能收到 task-svc 产生的任务状态，审计写入控制面同一条审计链；未设置时行为不变。

### 2026-12-15（AI 变更故障矩阵：LEVEE down 演练）

- 新增真实两进程 `ai-change-outage-drill`：停 LEVEE 后提交高危 Proposal，断言 outbox 进入 `retry`、`last_error`/`next_attempt_at` 可见；同端口重启 LEVEE 后第 2 次尝试投递成功，acceptance 为 `awaiting_approval`；同 payload 重放仍只有 1 条 outbox、同一 `change_id`。本机与 GitHub Actions `ubuntu-latest` 均已实跑通过。
- 新增 OpsMesh 故障矩阵单测：连接拒绝后重启 worker 续投、重试预算耗尽转 `failed`、跨租户 acceptance 终态拒绝。
- 新增 `ai-change-outage-drill` 手动 workflow 与 `docs/runbooks/ai-change-failure-matrix.md`；OpsMesh down 的两仓人工项仍未演练，不宣称 `JOINT-P0-EXIT` 全闭合。

### 2026-12-13（LEVEE 投递客户端证书过期预检）

- `NewLEVEEClientWithTLS` 启动时解析客户端证书 leaf：已过期直接失败；剩余 <30 天 WARN（`not_after` + 剩余天数）。轮换仍需重启，预检只把过期从运行期前移到启动期。
- 验证：新增过期证书启动失败用例；真实 mTLS 投递用例继续通过。

### 2026-12-15（多变量 Isolation Forest 批量评分，#268/#271）

- `BatchAnomalyScorer` 新增按设备维度的多变量滚动窗口：`RecordMulti` 记录跨指标特征向量，`ScoreMultiIsolationForest` 以既有多维 `DetectIsolationForest` 核对整窗重评，捕捉单指标视角正常、多指标联合视角异常的样本。
- 特征顺序按指标名排序固化；窗口内指标集合变更以 `ErrMultiMetricSetMismatch` 拒绝，空指标以 `ErrMultiNoMetrics` 拒绝。
- 产出仅作候选异常建议，不改变既有告警触发行为（`Evaluate` 不变）。
- 验证：#271 附 203 行测试，`go test ./internal/alertengine -count=1` 全包通过。

### 2026-12-15（v0.18.1 之后合入的能力与修复补登）

- **API**：新增 OpenAPI 3.0 规格与 oapi-codegen 生成类型（`131c6a63`）。
- **AIOps 算法核心**（均已落地核心包）：告警优先级预测（#236）、AI-03 拓扑根因排序（#244）、AI-12 时序特征工程（#246）、AI-06 RCA 多源证据融合（#249）、AI-11 模型评估与 A/B 测试（#251）、AI-02 告警密度聚类 DBSCAN（#253）。
- **告警引擎**：inhibit 规则生成（#237）。
- **logstore**：Drain3 日志模板解析器（#238）。
- **修复**：#241 补上缺失的 `model.ErrNotFound` 定义并升级 oapi-codegen 运行时；#255 删除误提交的 swaggo 生成物 `docs/api/docs.go`，恢复 lint；`dca33f6e` 修复 HA failover 文档 501 契约与 http.Error 白名单过期。


> **完整条目（73 个 `###` 工作块，约 222 KB）已原样归档至 [`docs/changelog/v0.18.md`](docs/changelog/v0.18.md)。**
---

## 历史版本（已归档）

> 2026-12-19 起，`v0.18.0` 及更早的发布条目**原样**切出至 [`docs/changelog/`](docs/changelog/README.md)（逐字未改写）；
> 本文件只保留顶部版本引用块与最近版本（`v0.18.2` 补丁 / `v0.18.1` 归版）的标题+摘要+工作块；下个版本的工作块以 `## [Unreleased]` 形式加在本节之前。

| 系列 | 归档文件 | 版本块数 | 含版本 |
|---|---|---|---|
| v0.18 | [docs/changelog/v0.18.md](docs/changelog/v0.18.md) | 28 | v0.18.1, v0.18.0 |
| v0.17 | [docs/changelog/v0.17.md](docs/changelog/v0.17.md) | 12 | v0.17.1, v0.17.0 |
| v0.16 | [docs/changelog/v0.16.md](docs/changelog/v0.16.md) | 17 | v0.16.0 |
| v0.15 | [docs/changelog/v0.15.md](docs/changelog/v0.15.md) | 9 | v0.15.0 |
| v0.14 | [docs/changelog/v0.14.md](docs/changelog/v0.14.md) | 51 | v0.14.0 |
| v0.13 | [docs/changelog/v0.13.md](docs/changelog/v0.13.md) | 27 | v0.13.0 |
| v0.12 | [docs/changelog/v0.12.md](docs/changelog/v0.12.md) | 8 | v0.12.0 |
| v0.11 | [docs/changelog/v0.11.md](docs/changelog/v0.11.md) | 11 | v0.11.0 |
| v0.10 | [docs/changelog/v0.10.md](docs/changelog/v0.10.md) | 10 | v0.10.0 |
| v0.9 | [docs/changelog/v0.9.md](docs/changelog/v0.9.md) | 25 | v0.9.2, v0.9.1, v0.9.0 |
| v0.8 | [docs/changelog/v0.8.md](docs/changelog/v0.8.md) | 14 | v0.8.0 |
| v0.7 | [docs/changelog/v0.7.md](docs/changelog/v0.7.md) | 1 | v0.7.0 |
| v0.1 | [docs/changelog/v0.1.md](docs/changelog/v0.1.md) | 2 | v0.1.1, v0.1.0 |
