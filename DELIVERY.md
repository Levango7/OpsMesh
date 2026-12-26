# OpsMesh 网段运维中枢 — 交付说明

> 版本：MVP（自研 gRPC 管控通道）·  数据刷新 2026-12-24（代码规模按 `git ls-files` 复测；2026-12-19 P1 收敛后曾刷新 CI 状态/SSE 事件数 11 种）·  仓库：https://github.com/Levango7/OpsMesh

## 1. 产品定位

私有化单中心 B/S 自动化部署与运维平台。核心差异：服务部署后，**整段网络打通的设备自动纳管**，各设备可并行执行各自自动化任务。

**管控通道（已冻结决策：自研 gRPC，2026-07-27）**：MVP 管控通道 = **自研 gRPC（direct + proxy）**。原"蓝鲸 GSE 社区版底座 / GSE 级联纳管"**移出 MVP、降格为可选增强**（未来超大规模级联再独立立项）。跨网段规模化改为「每段一套控制面 + agent 集群 + 控制面联邦 / 任务跨段转发」。

## 2. 代码规模（实测 2026-12-24 更新，含 services/ 13 微服务 + GPU/AIOps/ChatOps 新域）

> 统计口径：`git ls-files` 枚举已跟踪文件 + Python 逐文件统计行数（`\n` 计数）；主模块 + operator 子模块 + `services/` 13 个模块（12 服务 + `tf-provider`，各自独立 go.mod）。
> 前端按 `web/enterprise/src/` 下 `.js` + `.vue` 统计（不含 `.json` i18n 资源）。
> 2026-12-24：代码规模按 `git ls-files` + Python `\n` 计数重新实测刷新；此前 2026-12-19 为 P1 收敛删除 `api_gen.go`（45,214 行）等 18 个生成/死文件后的复测值。

| 指标 | 数值（实测 2026-12-24） |
|------|----------------------|
| 仓库文件合计 | 2,902 |
| Go 文件合计 | **1,820**（含 916 测试文件，7,611 个 `func Test`） |
| Go 行数合计 | ~490,100（其中测试 ~221,200，生产 ~268,900；测试占比约 45.1%） |
| 前端文件（`.js` + `.vue`） | 340（Vue 120 + JS 220，`web/enterprise/src/`） |
| 微服务子模块 | 13 个（`services/`，独立 go.mod，与主模块双轨并存，见 README「services/ 微服务目录」） |

> 分组实测（2026-12-24）：主模块 1,399 个 Go 文件 / 381,335 行（生产 202,274）；`services/` 409 个文件 / 105,928 行（生产 64,466）；`operator/` 12 个文件 / 2,847 行（生产 2,158）。

直接依赖清单（主模块 `go.mod` 非 indirect）：
- 数据/消息：`go-sql-driver/mysql`、`redis/go-redis/v9`、`segmentio/kafka-go`
- RPC/序列化：`google.golang.org/grpc`、`google.golang.org/protobuf`（已启用 protobuf 代码生成，stub 在 `internal/grpcx/pb/`）
- 安全/认证：`golang-jwt/jwt/v5`、`golang.org/x/crypto`
- 系统采集：`shirou/gopsutil/v3`
- K8s 客户端：`k8s.io/api`、`k8s.io/apimachinery`、`k8s.io/client-go`

operator 子模块额外引入 `sigs.k8s.io/controller-runtime`（K8s CRD 控制器框架）。`services/` 各微服务子模块依赖独立声明于各自 go.mod。

## 3. 全量验证结果（go1.26.0）

> Go 版本要求：主模块 `go.mod` 声明 `go 1.26.12`（2026-12-17 实测，无独立 toolchain 行）；operator 子模块声明 `go 1.26.0`，`services/` 子模块多为 `go 1.26.0`（部分带 `toolchain go1.26.6`），见 `docs/tech-debt.md` TD-29/TD-30 已解决。构建需本机安装 Go ≥ 1.26.12。

| 命令 | 结果 |
|------|------|
| `go build ./...` | ✅ RC=0 |
| `go vet ./...` | ✅ RC=0 |
| `go test ./...` | ✅ RC=0（测试包 `ok`，无 DSN 时 SQL 测试自动 Skip） |

## 4. 功能矩阵（均已落地，14 个功能域）

> 14 个功能域对齐 `README.md` 功能矩阵、`docs/feature-design.md` F1–F18 功能模块编号、`docs/product-roadmap.md` M1–M5 里程碑编号。

### 4.1 14 个功能域交付清单

| # | 功能域 | 落地文件 / 入口 | 关键能力 |
|---|---|---|---|
| 1 | **设备管理** | `internal/controlplane/server_devices.go`、`internal/discover/`、`internal/provision/` | Agent 即设备 / 网段发现 / 候选纳管 / 退役归档 / SSH 推送 / 设备指纹 |
| 2 | **任务执行** | `internal/controlplane/server_tasks.go`、`internal/agent/`、`internal/cron/` | Shell/svc/file / 超时 / 重试+死信 / 取消 / 定时 cron / 批量 / 租约回收 / 审批门禁 |
| 3 | **监控告警** | `internal/controlplane/server_alerts.go`、`internal/alertengine/`、`internal/notify/` | 死信告警 / 规则引擎 / 静默+抑制+聚合 / 6 通道 / 通知模板 |
| 4 | **CMDB** | `internal/cmdb/`、`internal/controlplane/cmdb_*.go` | 模型+实例 CRUD+SQL+采集 / 关系图谱 / 变更审批 / 倒排索引 |
| 5 | **日志检索** | `internal/logstore/` | 双后端(Memory/SQL)+Loki/ES / offset 分页 / 倒排索引 / gRPC 上报 |
| 6 | **编排部署** | `internal/deploy/`、`internal/controlplane/server_deploy.go` | 计划+fan-out+Reconcile+Rollback / 三策略 / 灰度自适应 / 多集群联邦发布 |
| 7 | **OS 优化** | `internal/controlplane/os_optimize.go` | 14+ 预置模板 / 在线 CRUD / 在 agent 执行 / 幂等 seed |
| 8 | **中间件部署** | `internal/controlplane/middleware_deploy.go` | 10+ 中间件 × docker/systemd / CRUD / 实例查询 / 卸载 |
| 9 | **K8s 管理** | `internal/controlplane/k8s_cluster.go`、`k8s_manage.go`、`internal/k8s/` | 多集群接入 / 资源 CRUD / scale/restart/rollback / kubeconfig 加密 |
| 10 | **用户中心** | `internal/controlplane/auth*.go` | 注册/登录/RBAC / JWT 双 Token / 防爆破 / 注册审批 / 首登改密 |
| 11 | **审计日志** | `internal/controlplane/server_audits.go` | 100% 留痕 / 检索 / 等保三级 ≥6 月 / bootstrap 审计 |
| 12 | **联邦** | `internal/controlplane/federation.go`、`internal/deploy/federation.go` | 跨网段转发 / 设备视图聚合 / mTLS / HMAC 签名 / 多集群联邦发布 |
| 13 | **SSE 实时推送** | `internal/controlplane/sse.go`、`docs/sse-protocol.md` | 11 事件 / 心跳保活 / 契约守护测试 / 替代 5s 轮询 |
| 14 | **工作流** | `internal/orchestration/`、`internal/dag/` | DAG 引擎 / 子工作流 / 条件分支 / 节点级超时重试 / 执行历史回放 / 画布 |

### 4.2 运维场景化能力（增量，对应功能域）

| # | 能力 | 对应功能域 | 落地文件 / 入口 | 说明 |
|---|------|-----------|----------------|------|
| ⑦ | OS 基础环境优化 | 7 | `internal/controlplane/os_optimize.go` | 预置模板（内核/网络/安全/时间同步/SSH/磁盘/系统/用户）+ 在线 CRUD + 在指定 agent 执行；模板 store 持久化，幂等 seed |
| ⑧ | 中间件部署 | 8 | `internal/controlplane/middleware_deploy.go` | 10+ 中间件（MySQL/Redis/Kafka/Nginx/Tomcat/Zookeeper/PostgreSQL/MongoDB/RabbitMQ/Elasticsearch）× docker/systemd 双模式 + CRUD + 实例查询 |
| ⑨ | K8s 集群与资源管理 | 9 | `internal/controlplane/k8s_cluster.go`、`k8s_manage.go`、`internal/k8s/` | 集群增删查 + 测试连接；资源只读/写（namespace/pod/deployment/service/configmap/secret/node）+ scale/restart/rollback；基于 client-go，无 kubectl 依赖；租户隔离 |
| ⑩ | 灰度发布 | 6 | `internal/deploy/`（model/handler/sql/store） | 三策略：rolling / canary（按权重分流）/ bluegreen（蓝绿切流）；发布门禁 Gate（失败率/延迟阈值）+ 自动回滚 + Promote 拥级 |
| ⑪ | 告警规则 | 3 | `internal/store/`（AlertRule CRUD）、`internal/controlplane/` | 基于指标阈值的告警触发规则（metric/op/threshold/for/severity/message）+ CRUD + 按租户隔离 |
| ⑫ | 作业审批 | 2、14 | `internal/controlplane/server.go`（handleApproveTask/handleRejectTask）、`internal/store/sqlstore/sql.go` | 高风险任务 `pending_approval` 状态 + approve/reject 端点 + 审批人记录 + 越权防护 |
| ⑬ | 用户注册审批 | 10 | `internal/controlplane/auth.go`、`internal/config/config.go` | 注册安全：公开注册开关 + pending 审批流程 + approve/reject + 失败锁账号 |

### 4.3 K8s Operator（独立子模块）

`operator/`（独立 `go.mod`，module `opsmesh/operator`）：基于 `controller-runtime` 的 K8s CRD 控制器，将 OpsMesh 自定义资源纳入 K8s 原生 Reconcile 循环。

### 4.4 其余已落地能力（横切）

定时/周期调度、失败重试+死信队列、设备自动退役(F5)、自动纳管令牌闭环、多副本保护+agent 多控制面 failover+真 HA leader 选举、生产基线、前端壳层重构、Prometheus 指标 + /healthz + /readyz、OTel 链路追踪、多阶段 Dockerfile + CI(gosec/Trivy/golangci-lint/-race)。**Helm Chart（`deploy/helm/opsmesh/`）已落地可用**，systemd 部署资产齐全（`deploy/systemd/`），docker-compose 一键起栈，**Argo CD ApplicationSet 网段批量渲染已落地（`deploy/gitops/`）**。

### 4.5 前端功能差距补齐（P0–P3，2026-09-03 完成）

> 通过 5 个 commit（cc3f826 / dee012e / 2f41aac / 2fc3bba / ec30913 / fcd4853，156 files，+18,262/−163）完成企业版与个人版前端对后端 API 的全量对齐，并补齐测试覆盖、API 契约校验与代码质量优化。详细差距分析见 `docs/enterprise-gap-analysis.md`、`docs/personal-gap-analysis.md`。

#### 4.5.1 企业版新增 13 个子域（`web/enterprise/`）

| # | 子域 | 关键能力 | 引入 commit |
|---|---|---|---|
| 1 | 告警规则 | 规则 CRUD + 多条件 + 静默/抑制/聚合 | cc3f826 |
| 2 | 批量运维 | 批量任务下发 + 进度聚合 + 取消 | cc3f826 |
| 3 | 灰度发布 | 灰度策略 + 自适应推进 + Promote 拥级 | cc3f826 |
| 4 | 平台配置 | 平台参数 CRUD + 热推送 | dee012e |
| 5 | 控制面联邦 | peer 管理 + 跨段任务转发视图 | dee012e |
| 6 | 联邦部署 | 多集群联邦发布协调 | dee012e |
| 7 | 配置热推送 | 配置项热推 + 版本回滚 | dee012e |
| 8 | CMDB 高级 | 变更审批 / 属性模板 / 采集配置 | dee012e |
| 9 | 审批流 | 审批流定义 + 节点 + 请求 approve/reject | 2f41aac |
| 10 | 网络拓扑诊断 | 设备拓扑 + 子网发现 + 监控指标 | 2f41aac |
| 11 | 审计检索 | 租户/动作/时间窗过滤 + ≥6 月导出 | 2f41aac |
| 12 | 自动纳管 | 候选设备状态机 + SSH 推送 bootstrap | 2f41aac |
| 13 | Helm 应用商店 | 仓库/Chart/Release + 24 个预置应用 | 2fc3bba |

#### 4.5.2 个人版新增 21 个功能域（`internal/controlplane/web/`）

| # | 功能域 | 引入 commit | # | 功能域 | 引入 commit |
|---|---|---|---|---|---|
| 1 | 设备管理 | cc3f826 | 12 | 中间件部署 | dee012e |
| 2 | 任务执行 | cc3f826 | 13 | K8s 集群 | dee012e |
| 3 | 告警监控 | cc3f826 | 14 | SSE 实时推送 | 2f41aac |
| 4 | 告警规则 | cc3f826 | 15 | 自动纳管 | 2f41aac |
| 5 | 批量运维 | cc3f826 | 16 | ChatOps | 2f41aac |
| 6 | 通知管理 | dee012e | 17 | 控制面联邦 | 2f41aac |
| 7 | 日志检索 | dee012e | 18 | 定时任务 | 2f41aac |
| 8 | 部署中心 | dee012e | 19 | 审批流 | 2fc3bba |
| 9 | 作业编排 | dee012e | 20 | 密钥管理 | 2fc3bba |
| 10 | CMDB | dee012e | 21 | Helm 应用商店 | 2fc3bba |
| 11 | OS 优化 | dee012e | | | |

#### 4.5.3 验证结果

| 维度 | 指标 | 结果 |
|---|---|---|
| 单元测试 | vitest passed | 783 → **1121**（新增 338 用例，12 个 store 测试文件，commit ec30913） |
| Lint | eslint errors / warnings（企业版 + 个人版） | **0 / 0**（企业版修复 12 warnings；个人版新增 eslint 配置，修复 24 个 `$` 语法错误 + flow.js duplicate export + 5 个 badge 函数移至 `render-common.js` + 清理 413 个未使用导入，commit fcd4853） |
| 语法检查 | `node --check`（个人版 88 文件） | **88 / 88 通过** |
| API 契约 | 后端 165 路由 vs 企业版 243 API vs 个人版 120 API（**2026-09-03 审计快照**） | **匹配率 100%**，幽灵 API = 0（详见 `docs/api-contract-audit.md`，commit fcd4853）；**2026-12-24 复核**：`docs/api/openapi.yaml` 实测 **175 paths / 219 operations**（2026-12-11 生成快照；新增路由如 `POST /api/v1/admin/service-routing/task-owning` 尚未入 spec） |

## 5. 网络分区（CIDR）

```
mgmt-net  10.20.0.0/24
data-net  10.21.0.0/24
soc-net   10.22.0.0/24
seg-net   10.30.0.0/16
```

## 6. 构建 / 运行 / 部署

```bash
# 构建（双模式二进制：controlplane / agent，由 --mode 切换）
go build -o opsmesh ./cmd/opsmesh

# 运行控制面
./opsmesh --mode=controlplane

# 运行 agent（向控制面注册）
./opsmesh --mode=agent --control-addr=<addr> --install-token=<token>

# 完整校验
go build ./... && go vet ./... && go test ./...
```

- 容器：`Dockerfile`（controlplane，多阶段）+ `Dockerfile.agent`（agent，多阶段），已含 gosec/Trivy 扫描门禁
- 编排：**Helm Chart 已提供**（`deploy/helm/opsmesh/`，含 values / values-production overlay），可直接 `helm install`；**Argo CD GitOps 仓库已落地**（`deploy/gitops/`，含 ApplicationSet + projects + segments）。非 Helm 路径仍可用 Dockerfile + docker-compose（controlplane 用 `Dockerfile`，agent 用 `Dockerfile.agent`）

### 6.1 多架构构建（标书准入 A1，2026-12-18）

构建矩阵：**linux/amd64 + linux/arm64**（agent 部署到 ARM 网段设备；龙芯/飞腾仅做
「可应答的范围声明」，不立项，见 `docs/p0-bid-access-estimate-2026-11-10.md` §2.1）。
三处构建面同口径，互为单一事实源：

| 构建面 | 覆盖 | 用法 |
|---|---|---|
| Makefile | 主二进制 + services/ 全部子模块，产物落 `dist/multiarch/linux-{amd64,arm64}/` | `make multiarch` |
| Dockerfile\*（4 个） | 镜像（build 阶段 `BUILDPLATFORM` 原生交叉编译，`GOARCH=${TARGETARCH}`） | `docker buildx build --platform linux/amd64,linux/arm64 -t opsmesh/controlplane:<v> .` |
| `.goreleaser.yml` | release 归档（tar.gz + checksums + SBOM），goarch 本就含 amd64+arm64 | git tag `v*` → release job |

- 交叉编译均为纯 Go `CGO_ENABLED=0`，与 `.goreleaser.yml` env 一致；镜像 runtime 层
  （debian:bookworm-slim / alpine）有官方 arm64 变体，无需 QEMU 编译。
- 校验：`make verify-multiarch`（= `scripts/verify-multiarch.sh`）重新交叉编译全部产物，
  用 `go version -m` 核对每个产物的 `GOOS=linux / GOARCH=<arch> / CGO_ENABLED=0`——
  纯 go tool 判据，不依赖 `file` 命令，可离线审计；`--check-only` 只校验既有产物。
- release.yml 的 buildx 链路（只读）：主镜像/agent 镜像本就以 `--platform
  linux/amd64,linux/arm64` 发布并做 imagetools 双平台核验；Dockerfile 接 `TARGETARCH`
  后该链路由 QEMU 模拟整条 Go 工具链变为原生交叉编译（更快更稳，产物不变）。
- 离线安装（D1）与本节的衔接：airgap bundle 仍按「构建机架构」打包镜像层，
  arm64 bundle 产出方式见 `docs/airgap-install-sop.md` §1.1。

## 7. CI 状态

`.github/workflows/ci.yml` 在 GitHub Actions runner 上真实执行（PR / push 触发），共 18 个 job：`coord-gate`、`td60-consistency`、`deploy-scripts`、`build-test`、`contract-tests`、`services`、`integration`、`security`、`proto`、`release-dryrun`、`image`、`image-agent`、`promote-images`、`release`、`frontend`、`e2e-real`、`e2e-sec`、`race`。要点：
- `coord-gate` / `deploy-scripts`：无 needs 的快检 job（约 1 分钟）——前者跑 `scripts/coord-gate.py`（领地日志门禁，issues=0 才绿），后者跑 `changelog-fold-gate.py` + 自测与 `upgrade-rehearsal.sh` 契约（LF / `bash -n` / 样本数 13红5绿18 / `judge_*` 4 处接线 / 无 `BASE_DSN` 时 `--selftest` exit 2）；判据本体仍在 `security` 的 `validate-deploy-assets.sh` §16/§25，这两 job 只是把纯静态判据左移到 PR 首分钟
- `integration` job：mysql:8 + redis:7 service container，注入 `OPSMESH_TEST_MYSQL_DSN` / `OPSMESH_TEST_REDIS_ADDR` 跑 `go test -race`（启用竞态检测，SQL 集成测试真正执行）
- `build-test` job：golangci-lint（启用 revive/govet/staticcheck/errcheck 等）、全量 `go test`、覆盖率门禁（整体 ≥45%，实测基线约 48%）、覆盖率上传 Codecov
- `security` job：`gosec`（钉版本，避免上游 breaking）+ `Trivy`（`--exit-code 1`，发现漏洞即失败）+ `validate-deploy-assets.sh`（20+ 节部署资产/版本/账目门禁）
- `frontend` job：`npm run lint`（`eslint src`，不再 `--fix`）→ `npm run build` → `vitest run` → 组装企业版产物 → 真实产物态测试
- `image` job：构建镜像并把 chart `global.image.tag` 钉死为本 commit sha（含占位符守卫）
- `race` job：PR 上 `-count=1`、main 推送与 `v*` tag 保留 `-count=3`（2026-12-19 降频：`-count=3` 实测 43.7–59.3 分钟长期是 PR 关键路径；tag 上本 job 是 `release` 的 needs，发布语义不变）
- 发布：`.github/workflows/release.yml` 由 tag 触发，`release_notes_check` 为 `build-and-push` / `github-release` 的前置 job；**`github-release` 是 Release 对象与正文的唯一创建者**（`docs/release-notes.md` 本版小节，排在 `promote` + `verify-preflight` 之后），`ci.yml` 的 `release` job 先等该 Release 存在再跑 goreleaser 只补二进制产物（`.goreleaser.yml` `release.mode: keep-existing`）

## 8. 仓库

- 远端：`github.com/Levango7/OpsMesh`，分支 `main`
- 根提交链：以 `git rev-list --count HEAD` 实测为准（初始 README → 内核实现 → 六大运维模块 → CI/容器加固 → 文档同步，持续演进中）
- 提交内容：~1,820 Go 文件（含 916 测试，实测口径见 §2）+ ~340 前端文件（`web/enterprise/src/`）+ 6 个 Dockerfile（`Dockerfile`、`Dockerfile.agent`、`Dockerfile.service`、`Dockerfile.task-svc`、`deploy/docker/Dockerfile.controlplane`、`operator/Dockerfile`）+ docker-compose + Helm Chart + systemd unit + README + DELIVERY + CHANGELOG + 设计文档 + `.github/workflows/ci.yml` + `.gitignore`

---
## 9. 生产安全加固

在 MVP 基线之上，针对"上线即崩 / 越权 / 爆破 / 伪造"风险追加了企业级加固（代码位于 `internal/controlplane`、`internal/tlsutil`、`internal/store`）：

| 编号 | 加固项 | 落地文件 / 入口 |
|---|---|---|
| | RBAC 持久化三表 + 种子（修复 mysql 后端启动即 panic、HA 多副本身份一致） | `internal/store/sqlstore/sql.go`（`initSchema` 建表 + `seedRBAC`）、`internal/store/sqlstore/sql_rbac.go` |
| | HTTP / gRPC 兜底恢复（handler panic 不再拖垮控制面） | `internal/controlplane/server.go`（`recoveryMiddleware` + `grpcRecoveryInterceptor`） |
| | 请求体限流（1 MiB，统一 `decodeJSONBody`） | `internal/controlplane/server.go`（`MaxBytesReader`）、`auth.go` 全部解码调用 |
| | 登录防爆破 + 失败锁账号（令牌桶 + 5 次锁 15min） | `internal/controlplane/auth.go`（`loginGuard`） |
| | metrics CIDR 白名单 + bootstrap 端点审计 | `internal/controlplane/server.go`（`metricsAllowed`）、`config.go`（`--metrics-allow-cidr`） |
| | 联邦 mTLS + HMAC 转发签名验签（防伪造/重放） | `internal/controlplane/server.go`（`buildFederationServer`/`verifyFederationRequest`）、`federation.go`（`signFederationRequest`）、`tlsutil.go`（`HTTPServerTLSConfig`/`HTTPClientTLSConfig`）、`config.go`（6 个 `--federation-*` flag） |

### 验证状态

- ⚠️ **本地构建/测试**：以上改动需在用户本机（Go ≥ 1.26.0）或 CI runner 执行：
  ```bash
  go build ./... && go vet ./... && go test -timeout 300s ./...
  ```
  其中 `internal/controlplane/federation_test.go` 已同步更新为新四参数签名 `NewFederationManager(peers, store, secret, tlsConfig)`。
- ✅ **CI 集成/安全扫描**：`integration`（`-race` + MySQL/Redis service container）、`security`（gosec/Trivy）、`golangci-lint` 等 18 个 job 均在 GitHub Actions runner 真实执行（PR / push 触发）。

---

*本说明随 MVP 交付生成；后续若启用蓝鲸 GSE 级联增强，将单独立项并更新本文档。*
