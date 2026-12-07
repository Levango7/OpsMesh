# MySQL 三节点复制实验室（GitHub-hosted，免 AWS）

## 目的与边界

在不占用开发者本机内存、不使用 AWS、不接触生产环境的前提下，证明三件真实事实：

1. A（源）→ B（候选）/C（目标）的 GTID 复制可用；
2. 停止 C 的 SQL 线程后，源继续写入会在 C 形成真实 relay backlog；
3. 恢复 SQL 线程后，C 能排空 backlog 并恢复 IO/SQL 双线程健康。

本切片**不是**审批执行或自动 failover：不调用 `mysql.replica_switch`，不修改拓扑，不创建 OpsMesh 任务，不宣称 P1 的 Proposal→审批→执行→Resolution 已完成。

## 运行方式

GitHub Actions 中手动运行 **mysql-replication-lab**。也可在仓库根目录执行：

```bash
gh workflow run mysql-replication-lab.yml
```

默认镜像为 `mysql:8.4`，也可在 dispatch 输入中指定兼容镜像。runner 只执行 Python 标准库脚本和 Docker CLI，不需要本机 AWS 凭据。

## 隔离与清理

- 每次运行使用 `GITHUB_RUN_ID` 派生独立容器名和 Docker network；
- root 与 replication 密码由 `secrets.token_hex(16)` 随机生成；
- 凭据只写入 `$RUNNER_TEMP/p05-lab/p05-lab.env`，权限 `0600`，仅通过 Docker `--env-file` 使用；
- 每个 MySQL 容器限制为 768 MiB / 1 CPU；
- 成功或失败都会删除容器、network 和凭据文件；最终步骤断言没有遗留容器、凭据文件或含密码 artifact；
- 原始 SQL 错误与日志会先经凭据脱敏，再输出。

## 证据 artifact

运行结束后保留 7 天：

- `replication-backlog.json`：C 停止 SQL 线程时的 IO/SQL 状态、延迟、pending GTID set、观测/过期时间；
- `c-replica-status.txt`：同一时刻的原始 `SHOW REPLICA STATUS`（不含密码）；
- `replication-recovered.json`：恢复后的健康状态。

这些证据可继续用于 P0-5 的 Proposal/审批/执行验证。它们不包含连接密码、session token 或云凭据。

## 实跑修复记录（2026-12-05）

首次 GitHub-hosted 与本地 WSL 实跑暴露了三个只有真容器才能发现的问题，均已修复：

1. MySQL 官方镜像初始化期要修改 root 密码，不能在 `docker run` 时直接带 `--super-read-only=ON`（ERROR 1290）。现在先完成初始化，再设置 `read_only/super_read_only`。
2. `caching_sha2_password` 要求安全连接，复制链路使用 `SOURCE_SSL=1`，不降级认证插件。
3. `mysql -N` 会去掉 `SHOW REPLICA STATUS` 的字段名，导致健康检查永远失败。现在仅行数、pending GTID 等标量查询使用 `-N`，状态查询保留字段名。
4. 失败诊断会同时输出 `SHOW REPLICA STATUS` 和容器日志；pending GTID 使用有界轮询，避免 IO 尚未到达时假红。

本地 WSL 实跑已通过：初始 GTID 复制、真实 relay backlog、恢复排空与健康检查全部成立；生成证据含非空 pending GTID、恢复标记，不含密码字段。

## 治理链路实验室（P0-5c）

`mysql-replica-governance-lab` workflow 在同一隔离网络上把真实链路串起来：

1. `mysql-replication-lab` 创建 A/B/C 并制造 C 的真实 relay backlog；
2. OpsMesh `POST /api/v1/aiops/propose` 接收 backlog 证据 + `replicaSwitch` 规格，生成高风险 `ai-proposal/v1`（确定性 `mysql.replica_switch`，不含模型 shell）；
3. LEVEE 本地实验驱动创建 change、计划到 C、由 alice 与 bob 各审批一次（high floor）、执行 `mysql.replica_switch` 到已提升的 B；
4. 驱动回读 `SHOW REPLICA STATUS` 确认 C 跟随 B、relay 排空、再写 B 验证 C 收到新事务；
5. OpsMesh 的 Resolution 端点必须返回 200，才写出 `governance-result.json`；否则整个 job 判红。

artifact：`proposal.json`、`governance-verification.json`、`governance-result.json`，不含密码、token 或连接串。

OpsMesh 以 `--demo` 启动只为预置 `alert-demo-1` 这条真实告警行；显式 `--admin-password`
仍然生效（demo 默认弱口令不参与本实验），登录后完成强制改密，再用 admin JWT 创建两个最小
scope 的 `om_` Key（写 `levee:resolution`）；回执读取是操作者读，使用 admin JWT（`alert:read`
+ 租户头）。Resolution 写端点只认服务 Key，不会因为 demo 模式放宽。

驱动代码位于 LEVEE 仓 `scripts/drill/mysql_replica_governance.go` 与 `approval_store.go`；
`levee_ref` 输入用于在 LEVEE 驱动尚未落入 master 前指定分支或 SHA。本实验只在
GitHub-hosted Linux runner 上运行：LEVEE 的 local 通道在 Windows 上按设计拒绝执行命令。

## 后续切片

1. mTLS 证书身份到 tenant 的映射（P0-3 剩余边界）；
2. LEVEE ApprovalManifest 与 proposal revision 的绑定；
3. 失败/回滚路径同样保留证据，不写成成功。
