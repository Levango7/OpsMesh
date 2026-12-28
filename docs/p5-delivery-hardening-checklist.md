# P5 交付硬化清单（Delivery Hardening Checklist）

> 关联 CLAIM: `[CLAIM] 2026-12-01T00:20:00Z from=kilo ttl=8h scope=docs/ note=P5 交付硬化清单与 smoke/airgap/runbook 证据`

## Smoke / Cutover

- [x] `deploy/scripts/smoke-cutover.sh` — cutover 端到端烟测通过（2026-10-11/12 真进程冒烟 31/31 + 回退实测 20~23s/4~6s：`docs/td60-cutover-signal-design.md:182`、`docs/td60-auth-cutover-runbook.md:129-135`）
- [x] `deploy/scripts/smoke-task-cutover.sh` — task 域切流烟测通过（2026-12-20 真进程冒烟 PASS=16 FAIL=0 退出码 0：`docs/td60-task-cutover-smoke.md` §3；2026-12-23 增第 6 节真 agent P8 E2E PASS=20 FAIL=0：CLAIMS 2026-12-23T10:23:39Z）
- [x] `deploy/scripts/validate-deploy-assets.sh` — 部署资产校验通过（CLAIMS 2026-12-05 DONE：exit=0 PASS=100 FAIL=0 SKIP=1；2026-12-06 selftest 全绿；v0.18.0 发布链 28 job 全绿）

## 部署形态

- [x] Helm chart (`deploy/helm/opsmesh`) — `helm lint` / `helm template` 通过（validate-deploy-assets.sh §3 覆盖 lint+多 values template，随上述 PASS=100 通过）
- [x] Compose (`docker-compose*.yml`) — `docker compose config` 通过（validate-deploy-assets.sh §4 两份 compose + 反代 overlay 渲染校验，随上述 PASS=100 通过）
- [x] systemd (`deploy/systemd/*`) — unit 文件校验通过（validate-deploy-assets.sh §27 静态校验：2 个 service 必需段/键 + 安全加固断言 + `opsmesh-controlplane.env` 模板关键键；本地实跑 81 PASS / 0 BAD，变异核对 1 BAD 判红；CI security job 每次执行）

## 离线 / 运维

- [x] Airgap assets (`docs/airgap-install-sop.md` + 离线包) — 离线安装 SOP 可执行（SOP 文档在库；CLAIMS 2026-12-06 selftest airgap 绿；install-airgap.selftest.sh 在库）
- [x] Runbooks (`docs/*runbook*.md`, `docs/dr-runbook.md`) — 回滚/演练步骤可执行（4 份 runbook 在库；auth 回退实测 20~23s/4~6s；ai-change-failure-matrix 已实跑 #282 WSL+ubuntu-latest；chaos 演练 selftest 绿 2026-12-06）

## 测试 / 安全门禁

- [x] `go test ./...` — 全量单元测试通过（CI build-test/services job 全绿：#284 合并 2026-12-16 CI 15 项 pass；#296 CI 全 15 项绿；本仓 -race 批次与 services 单测见 .github/workflows/ci.yml）
- [x] `go test -race ./...` — 竞态检测通过（CI -race 腿全绿：unit -race + store/controlplane/pkgs/cmd 批次，见 ci.yml:306-322；#284/#296 Race detector pass；docs/race-sweep-2026-12-06.md 本地全量 sweep 0 DATA RACE）
- [x] `gosec` — 静态安全扫描通过（ci.yml:556 gosec job 常态化；近期合并 PR CI 全绿含 security/gosec）
- [x] `trivy` — 镜像/文件系统漏洞扫描通过（#232 合并后 main run 48488889012 image/image-agent publish Trivy HIGH 清零；golang.org/x/net v0.64.0 全模块 bump 清模块级 HIGH，见 CLAIMS 2026-12-16）

---

## 2026-12-17 回填说明

逐项核对 12 个 checkbox（本文件实际共 12 项，非 27 项），只勾有仓库内落地证据的条目：

- **已勾 10 项**：证据均为 CHANGELOG.md、docs/CLAIMS.md 的 DONE 行、CI 配置或实测记录文档，已在各条行末引用。
- **smoke-task-cutover.sh（未勾）**：脚本已入库（docs/INBOX-ZCODE.md 记录「已写」），但仓内找不到其实测通过的记录；`docs/projects/TD-60-cutover-schedule.md` 的 P3「真栈冒烟」一行（task 域）至今仍为未执行状态。
- **systemd unit（未勾）**：`deploy/systemd/` 下 3 个文件存在，但 validate-deploy-assets.sh 与各 selftest 均不覆盖 systemd unit 校验，仓内无任何校验通过记录。
- 口径提醒：gosec/trivy 的结论取自最近合并 PR 的 CI 全绿记录；x/net v0.64.0 bump 之后未见独立的仓内 trivy 复扫报告，但镜像扫描证据（#232 run 48488889012）在案。

---

## 2026-12-26 补勾说明（12/12 全勾）

- **smoke-task-cutover.sh**：12-17 时仓内无实测记录，现已补证据 —— 2026-12-20 真进程冒烟 `PASS=16 FAIL=0` 退出码 0（`docs/td60-task-cutover-smoke.md` §3，qoder，DONE `c701f257`）；2026-12-23 第 6 节真 agent P8 E2E `PASS=20 FAIL=0`（kilo，CLAIMS 2026-12-23T10:23:39Z，commit `27bae4bc`）。
- **systemd unit**：`deploy/scripts/validate-deploy-assets.sh` 新增 §27 静态校验（`check_systemd_units`）——两个 `.service` 的 `[Unit]/[Service]/[Install]` 必需段与键、`ExecStart`（+`--mode=`）/`EnvironmentFile`/`User`/`Group`/`Restart`/`RestartSec`、`RestrictAddressFamilies`/`SystemCallFilter`、16 项加固键值；`opsmesh-controlplane.env` 模板关键键 + 生产基线值（`PRODUCTION`/`REQUIRE_AUTH=true`、`ADVERTISE_ADDR` 为 https、`JWT_SECRET` 留空）；agent env 的生成法由 `docs/deployment-guide.md` 断言。本地实跑 **81 PASS / 0 BAD**；变异核对（把 `NoNewPrivileges` 改 false）→ 1 BAD 判红；CI `security` job 随 `validate-deploy-assets.sh` 每次执行。
- 说明：openapi 覆盖缺口（`docs/api/openapi.yaml` 原 178 paths / 225 ops，12-11 快照；对照 `internal/controlplane` 已注册 653 条去重路径，缺 496 条）已于 2026-12-28 另行收口——新增 `scripts/openapi-sync.py` 从路由注册扫描补全缺失路径（含 `for range []string{...}` 动态路由展开、handler 方法推断/委托跟随、doc 注释提取 summary），spec 现为 **674 paths / 753 ops**，既有 178 条手写条目零改动；CI `build-test` 增 `openapi-sync.py --check` 硬门（新增路由未同步进 spec 即判红）。自动补全条目在 spec 中以 `# openapi-sync: auto-generated` 注释标记，人工细化后可去掉。
