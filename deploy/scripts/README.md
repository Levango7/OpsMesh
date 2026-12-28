# deploy/scripts 运行手册（哪个脚本回答哪条判据）

> 目的：避免把「memory 机制冒烟」误当「真栈证据」、重复造脚本。新脚本请在此登记。
> 所有脚本都需要 **Git Bash + go + curl**；Windows 下若 `python` 指向坏的解释器，先
> `export PATH=/e/dev-tools/python-3.14.3:$PATH`。

## TD-60 切流相关（auth / task / device）

| 脚本 | 回答哪条判据 | 后端/形态 | 边界（不能证明什么） |
|---|---|---|---|
| `smoke-cutover.sh` | auth 域切流机制（名册、改密、切流/回退、真进程） | memory store，自包含二进制 | 非真栈；不涉及 MySQL/Redis/网关 |
| `smoke-task-cutover.sh` | task 域切流机制（HTTP 代理/开关/联锁/回退 + §6 真 agent 经 task-svc gRPC 领取上报） | memory store；task-svc leader 为 stub | **不是 P3 真栈证据**；未验 MySQL 持久化 / mysql 选主 / 回退计时 |
| `smoke-task-realstack.sh` | **P3 真栈 + leader=1 + P4 回退计时**（MySQL 8 + Redis 7 + `--session-store=redis://…` + task-svc sql/mysql leader + 真 agent 注册 + 重启持久化 + 增量开关热切 `POST /api/v1/admin/service-routing/task-owning` + 硬回退 `TASK_SVC_PROXY_ENABLED=false`） | MySQL 8 + Redis 7 容器；controlplane `--store mysql`；dev-lab 姿态（`--allow-insecure-store --demo --trust-gateway-headers`） | 增量开关热切只验 toggle 200 + service-routing `ownsNewTasks=false`（**D-1 ① 后代理模式下不撤流量**，2026-12-27 实测 1179ms；撤流量须硬回退，需重启+mysql 初始化，实测 15.3s 随负载）；`SKIP_BUILD=1` 会复用旧二进制（证据需注明，且新端点需重编译控制面） |
| `smoke-device-cutover.sh` | device 域切流机制（gRPC 转发、租户闸门签名 JWT、401 守卫、双跳路由、重试/审计） | memory store，自包含二进制 | 非真栈；不涉及 MySQL/Redis |
| `smoke-device-realstack.sh` | **P3 真栈 device 等价冒烟**（MySQL 8 + Redis 7 容器 + device-svc `DEVICE_SVC_STORE_TYPE=sql` + 日志「MySQL store 已启用」+ MySQL devices 表落地行 + 重启 device-svc 后列表/详情仍可读 + 探针/租户闸门/核心链路/D-1-D-2-D-3/退役全断言） | MySQL 8（13307）+ Redis 7（16380，占位；device-svc 数据面只落 MySQL）；device-svc HTTP 19720 / gRPC 19721；2026-12-29 实测 PASS=39 FAIL=0（135s） | 仅本机真栈证据（单容器 MySQL，无 TLS/跨节点 HA）；不替代 staging 观察窗/影子读对账；`MYSQL_IMAGE`/`REDIS_IMAGE` 可覆盖镜像（默认 mysql:8 / redis:7） |
| `smoke-device-rollback.sh` | **S5/P4 device 回退演练**：`OPSMESH_SERVICE_PROXY=device` + 重启 → 代理前缀 404、本地 `/api/v1/devices` 200；记录回退耗时（2026-12-23 实测 22.4s） | 真进程（controlplane+device-svc，memory）；dev-lab 姿态（`--demo --trust-gateway-headers`；device-svc `DEVICE_SVC_ALLOW_INSECURE_DEV_SECRET=true`） | 只验回退路径切换，不验 staging 数据对账；固定端口 19700/19780 |
| `sim-users.sh` | 多用户/多角色模拟（含 `--mode=agent` 注册与任务流） | 需已有 controlplane（默认本机 gRPC 端口） | 手动演练辅助，非判据脚本 |

## 发布 / 交付 / 运维

| 脚本 | 用途 |
|---|---|
| `build-airgap-bundle.sh` / `.selftest.sh` | 离线 airgap 介质构建（自测为假 docker/helm） |
| `install-airgap.sh` / `.selftest.sh` | 离线安装（真实离线实装演练归交付机动线） |
| `deploy-verify.sh`、`validate-deploy-assets.sh`、`verify-runtime.sh` | 部署资产/运行时校验（可离线运行） |
| `upgrade-rehearsal.sh` | 升级演练 |
| `chaos-*.sh` | 混沌演练（依赖 down / 恢复矩阵） |
| `soak-healthz.sh` | 健康探针巡检 |
| `probe-collection-shapes.sh` | 采集形状探测 |
| `changelog-fold-gate.py`、`wait-tag-ci.sh`、`verify-artifacts-ci.sh`、`verify-release-artifacts.sh` | CI / 发布门禁辅助 |

## 相关测试（非脚本）

- `internal/agent/abac_killswitch_drill_test.go::TestKillSwitchScaledDrill`：**kill-switch 单测级回归**
  （3 模拟 guard + 重建计时），**不作为 S7/D7 验收证据**（D7 待 staging 12 台真设备）。
- `internal/k8slifecycle/handler_ssh_test.go`：SSH 凭证解析 + `rotateAllCerts` 命令序列
  （`execSSHOverride` 假执行器；未连真 SSH/kind）。
- `internal/controlplane/ha_routes_test.go`：HA 路由挂载（health 匿名 / status JWT+网关头 / 无 token 401）。
