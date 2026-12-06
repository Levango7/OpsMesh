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

## 后续切片

1. 将 backlog 证据喂入 P0-5a 的 `mysqlReplication` 入口，生成真实 Proposal；
2. 在独立实验网络中经 LEVEE L2 审批执行 `mysql.replica_switch`，验证 GTID 覆盖、候选可写性、目标 `super_read_only` 与 relay 排空；
3. 验证切换结果并回传 Resolution；失败/回滚同样保留证据，不写成成功。
