# P5 交付硬化清单（Delivery Hardening Checklist）

> 关联 CLAIM: `[CLAIM] 2026-12-01T00:20:00Z from=kilo ttl=8h scope=docs/ note=P5 交付硬化清单与 smoke/airgap/runbook 证据`

## Smoke / Cutover

- [ ] `deploy/scripts/smoke-cutover.sh` — cutover 端到端烟测通过
- [ ] `deploy/scripts/smoke-task-cutover.sh` — task 域切流烟测通过
- [ ] `deploy/scripts/validate-deploy-assets.sh` — 部署资产校验通过

## 部署形态

- [ ] Helm chart (`deploy/helm/opsmesh`) — `helm lint` / `helm template` 通过
- [ ] Compose (`docker-compose*.yml`) — `docker compose config` 通过
- [ ] systemd (`deploy/systemd/*`) — unit 文件校验通过

## 离线 / 运维

- [ ] Airgap assets (`docs/airgap-install-sop.md` + 离线包) — 离线安装 SOP 可执行
- [ ] Runbooks (`docs/*runbook*.md`, `docs/dr-runbook.md`) — 回滚/演练步骤可执行

## 测试 / 安全门禁

- [ ] `go test ./...` — 全量单元测试通过
- [ ] `go test -race ./...` — 竞态检测通过
- [ ] `gosec` — 静态安全扫描通过
- [ ] `trivy` — 镜像/文件系统漏洞扫描通过
