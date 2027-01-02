# Finding B 决策材料：服务面 gRPC 鉴权默认关与生产模板缺口（2027-01-02）

- 性质：**只读分析 + 决策材料**，不改任何运行时默认与部署模板（owner 拍板后再施工）。
- 基线：`main = b9c73b32`（#391 Finding A 已合 `64823e44`、#392 DONE 回执 `9f893f4e`、#393 登记式门禁 `d288b191`、#395 DONE 回执 `b9c73b32`）。
- 来源：`docs/audit-empty-tenant-wildcard-2026-12-31.md` §四 Finding B；本材料补齐现状代码/模板行号、与旧描述的差异、可选方案与建议。

## 一、结论先行

1. **task-svc gRPC 默认无鉴权且关闭租户范围校验**：`TASK_SVC_GRPC_AUTH_SECRET` 为空（默认）时不挂 `AuthorizationInterceptor`，并 `SetSkipTenantScope(true)`；任何能连到 `:50052` 的调用方可 `ListTasks`（空租户=全量）、`ClaimTask`（skip 模式跨租户领取）、`GetTask/ReportResult`（`ownedTask` 在 skip 模式直接返回任务租户）。**当前实现是默认开放，不是 fail-closed**；`docs/task-grpc-auth.md:3` 原写「未配置密钥时除健康探针外全部拒绝（fail-closed）」与代码相反，本 PR 已订正该文档。
2. **alert-svc gRPC 默认无鉴权**：`ALERT_SVC_GRPC_TOKEN` 为空（默认）时 `rpcauth.New("")` 返回 passthrough；`ListRules` 固定 `engine.ListRules("")` 返回全租户规则，`UpdateRule/DeleteRule/ListAlerts/AckAlert/SilenceAlert/ResolveAlert` 无租户/身份校验。仅当 `PAGERDUTY_ENABLED=true` 时 `config.Validate` 会强制要求 token 非空（否则启动失败）。token 非空时也只是**共享密钥**，无租户/权限绑定。
3. **控制面 gRPC 默认 `--require-auth=false`，但生产口径已有守卫**：`--production` 自动开启 `require-auth`；持久化 store（mysql 等）+ 未开 require-auth 默认启动 fail-fast（`--allow-insecure-store` 可显式降级为 WARN，仅限隔离 dev lab）。
4. **生产模板缺口**：
   - Helm `values-production.yaml` 已 `controlplane.requireAuth: true`（`:35`）且 `observability.networkPolicy.enabled: true`（`:345`；11-01 审计时「生产未打开 netpol」的描述已过时——模板现已覆盖微服务入站，仅允许 controlplane pod + 可选 metricsFrom + agent→device HTTP）。但 `services.*` 默认全 disabled；若启用 `services.task_svc.enabled=true` 而未配 `taskGrpcAuth.existingSecret`，模板**不注入** `TASK_SVC_GRPC_AUTH_SECRET` 与两侧 `TASK_SVC_GRPC_TOKEN`，task-svc 即以无鉴权模式运行（且控制面/agent 也无 token，能互通）。`alert-svc` 在 Helm 模板里**根本没有 `ALERT_SVC_GRPC_TOKEN` 注入路径**（只能靠 `services.alert_svc.env` 写明文）。
   - compose `docker-compose.prod.yml`：alert-svc gRPC 发布到 `127.0.0.1:${ALERT_SVC_GRPC_PORT:-50053}:50053`，`ALERT_SVC_GRPC_TOKEN: ${ALERT_SVC_GRPC_TOKEN:-}` 默认空；task-svc gRPC `50052` 不发布到宿主，但同一 Docker 网络内其它容器可达，且未设 auth secret。
5. **暴露面取决于部署形态与威胁模型**：Helm 生产 netpol 下 pod 间访问被限制到 controlplane（依赖 CNI 真正执行 NetworkPolicy）；compose 下同宿主进程 / 同 backend_net 容器 / 回环可达。这与 Finding A 的「内网即信任」问题同源：是否把集群内 pod/同宿主容器视为潜在攻击者，是 owner 要拍的威胁模型。

## 二、现状证据（main=b9c73b32）

| 面 | 事实 | 证据（file:line） |
|---|---|---|
| task-svc 默认开关 | `TASK_SVC_GRPC_AUTH_SECRET` 默认空；空 ⇒ `SetSkipTenantScope(true)` 且不挂鉴权拦截器；非空才挂 `AuthorizationInterceptor` | `services/task-svc/pkg/config/config.go:80`；`services/task-svc/cmd/task-svc/main.go:191-203` |
| task-svc skip 语义 | skip 模式 `ownedTask` 不做 claims 校验直接返回任务租户；`ClaimTask` 仅 `!skipTenantScope` 才要求 service identity | `services/task-svc/internal/server/server_ownership.go:25-28`；`services/task-svc/internal/server/server.go:65-71` |
| task-svc 空租户=全量 | `ListTasks(req.TenantId)` 直通 store；store 过滤 `tenantID != "" && ...` ⇒ 空租户返回全部任务 | `services/task-svc/internal/service/service.go:177-187`；`services/task-svc/internal/store/store.go:135-141` |
| task-svc 模板 | `taskGrpcAuth.existingSecret` 默认空；为空时不渲染 task-svc secret / controlplane token / agent token | `deploy/helm/opsmesh/values.yaml:27-31`；`templates/microservices.yaml:110-118`；`templates/controlplane-deployment.yaml:206-213`；`templates/agent-daemonset.yaml:77-84` |
| alert-svc 默认开关 | `ALERT_SVC_GRPC_TOKEN` 默认空；`rpcauth.New("")` = passthrough；仅 `PAGERDUTY_ENABLED=true && token==""` 时启动拒绝 | `services/alert-svc/pkg/config/config.go:28-33,45-48,65`；`services/alert-svc/cmd/alert-svc/main.go:143-156`；`services/alert-svc/internal/rpcauth/rpcauth.go:40-45` |
| alert-svc 全租户面 | `ListRules` 固定 `engine.ListRules("")`；其余规则/告警读写无租户/权限校验 | `services/alert-svc/internal/service/service.go:166-176`；`services/alert-svc/internal/server/server.go:26-135` |
| alert-svc 模板 | Helm 模板无 `ALERT_SVC_GRPC_TOKEN` 注入（grep templates/values 零命中）；compose 发布 127.0.0.1:50053 且 token 默认空 | `deploy/helm/opsmesh/templates/*.yaml`（零命中）；`deploy/docker/docker-compose.prod.yml:765-770` |
| controlplane | `--require-auth` 默认 false；`--production` 未显式指定时自动 true；持久化 store 未开 require-auth 默认启动 fail-fast（`--allow-insecure-store` 降级 WARN） | `internal/config/config.go:670,971,1192-1195,2022-2044` |
| controlplane gRPC | `RequireAuth=false` 时部分 RPC 取 `req.TenantID`（可空直通 store）；`RequireAuth=true` 时拒绝缺租户/签名不符 | `internal/controlplane/grpc/grpc.go:62,275-277,429-442,750-763` |
| 生产 Helm | `values-production.yaml`：controlplane.requireAuth=true、networkPolicy.enabled=true、services.* 默认 disabled（仅钉 tag）；netpol 微服务入站仅允许 controlplane pod（gRPC/HTTP 端口）+ 可选 metricsFrom + agent→device HTTP | `deploy/helm/opsmesh/values-production.yaml:35,259-320,345`；`deploy/helm/opsmesh/templates/network-policy.yaml:150-210` |
| 文档订正 | `docs/task-grpc-auth.md:3` 原称「未配置密钥即 fail-closed」与代码相反（已在本 PR 订正）；`docs/operations.md:1224-1245` 的「两条 POST 无认证 / gRPC 无租户校验也无鉴权」在 Finding A #391 后只对 gRPC 默认态成立，HTTP 面的匿名描述已过时（本 PR 同批订正） | `docs/task-grpc-auth.md:3`；`docs/operations.md:1224-1245` |

## 三、方案对比

### 方案 A｜生产模板强制 + 文档订正（不改变代码默认；推荐先做）
- Helm：`services.task_svc.enabled=true` 时若 `taskGrpcAuth.existingSecret` 为空 ⇒ 模板渲染 `fail`（缺 secret 不静默无鉴权）；新增 `alertGrpcAuth.existingSecret/secretKey`（默认空），启用 `services.alert_svc` 时注入 `ALERT_SVC_GRPC_TOKEN` 并在为空时渲染 `fail`。
- compose：`ALERT_SVC_GRPC_TOKEN` 改为必填（`${ALERT_SVC_GRPC_TOKEN:?}`；`PAGERDUTY_ENABLED=true` 时本就拒启动，统一为显式要求，升级说明写入 release notes）；若 compose 启独立 task-svc gRPC 直连，补 `TASK_SVC_GRPC_AUTH_SECRET`/两侧 token 注入。
- 测试：validate-deploy-assets 加 helm template 断言（启用 service 且无 secret 必失败）+ compose 渲染/门禁；文档同步。
- 破坏面：已有生产部署若启用微服务但未配 secret 会在升级渲染期失败（可见、可回滚，配置补上即恢复）；默认未启用微服务的存量部署零变化。**不改代码运行时默认**，非 Helm/compose 的自定义部署仍默认开放。

### 方案 B｜代码默认 fail-closed + 显式 opt-in（零信任口径）
- task-svc：`TASK_SVC_GRPC_AUTH_SECRET` 为空 ⇒ 启动失败，除非显式 `TASK_SVC_ALLOW_INSECURE_GRPC=true`（或未配置时仅绑 `127.0.0.1`，但会破坏容器间 gRPC 调用故需评估）。
- alert-svc：同理 `ALERT_SVC_ALLOW_INSECURE_GRPC=true`；同时 `rpcauth` 只能做共享密钥，若要求租户隔离需为 gRPC 引入 per-service claim（可复用 `pkg/auth` service token 模式，Reference：task-svc `AuthorizationInterceptor`），或至少对 ack/resolve 校验请求内租户与调用方身份。
- 同时把 Helm/compose 按方案 A 硬化（否则默认部署直接起不来）。
- 破坏面：**破坏性变更**——所有当前未配 secret 的 task-svc/alert-svc 部署升级即启动失败，必须配 secret/token；需 release notes + 迁移步骤 + 版本策略。符合本仓既有「未配置密钥即 fail-closed」叙事（`docs/task-grpc-auth.md` 原期待）。 

### 方案 C｜仅文档记录风险（不推荐单独做）
- 仅订正文档、保持默认开放；适用于 owner 判定「内网全可信 + 非 Helm/compose 自定义部署很少」的场景。作为 A 的文档子集可保留。

## 四、给 owner 的问题

1. **威胁模型**：集群内其它 pod / 同宿主其它容器/进程是否视为潜在攻击者？（决定 A 还是 B；Finding A 的同类裁决已按「auth 边界按已验签租户」处理，但 gRPC 服务间身份另属一层。）
2. **是否接受默认翻转的破坏性变更**（方案 B）：未配 secret 的既有 task-svc/alert-svc 部署升级即失败，需版本说明与迁移窗口。
3. **alert-svc gRPC 是否要 per-tenant 身份**：当前共享 token 即使配置也只证明「持有 token」，不绑定租户；ack/resolve/silence 可按告警 ID 跨租户操作。若要租户隔离，需第二期 service token + tenant claims（工作量大于 A）。
4. **Helm/compose 缺 secret 是否允许渲染期/启动期 fail-fast**（方案 A 的前置）：现有启用微服务但未配 `taskGrpcAuth` 的安装会在升级时暴露并需补 secret。

## 五、建议

- **立即做（本 PR）**：文档订正（`docs/task-grpc-auth.md` 如实写当前默认开放；`docs/operations.md` 同步 #391 后的 HTTP 认证与 gRPC token 现状）——不改行为、消除文档与实现的矛盾。
- **owner 拍板后**：若维持「内网容忍」→ 做方案 A（模板强制 + CI 断言，不改默认）；若按零信任 → 做 A + B（默认 fail-closed + 显式 `ALLOW_INSECURE_GRPC` 逃生门 + 迁移说明），再评估 alert-svc per-tenant gRPC 身份。
- **不要在未拍板前**自动翻转默认或改动生产模板必填项，避免破坏现有部署。

## 六、边界与未核

- 纯代码/模板静态阅读（main=b9c73b32）；未起真集群/真 compose 验证 netpol 与 helm 渲染（模板改动实施时需 `helm template` 断言 + kind/compose 演练）。
- 本材料覆盖审计 §四 列出的 task-svc / alert-svc / controlplane 三个面；未审计其它服务的 gRPC 入口（如 auth-svc/device-svc/config-svc 等），如需「服务面身份统一」专项应另行立项。
- 11-01 审计文中「netpol 生产默认关」等描述基于当时快照，现行 `values-production.yaml` 已开启（见 §二）；以本材料（2027-01-02）为准。

## 七、实施状态（2027-01-02：owner 拍板「可以」→ 方案 A 已落地）

owner 2027-01-02 拍板采用**方案 A（生产模板强制 + 文档）**，方案 B（代码默认 fail-closed / 显式 `ALLOW_INSECURE_GRPC` 逃生门）**未实施**，留待下个 breaking 版本或 GA 前按 §三 触发条件决定。

已落地改动（不改任何服务代码默认行为）：

- **Helm chart**：
  - `deploy/helm/opsmesh/values.yaml`：新增 `alertGrpcAuth: {existingSecret: "", secretKey: ALERT_SVC_GRPC_TOKEN}`；订正 `taskGrpcAuth` 注释（启用 task_svc 时必须设 existingSecret）。
  - `deploy/helm/opsmesh/templates/microservices.yaml`：`services.task_svc.enabled=true` 且未设 `taskGrpcAuth.existingSecret` ⇒ 渲染期 `fail`（提示见 `docs/task-grpc-auth.md`）；`services.alert_svc.enabled=true` 且未设 `alertGrpcAuth.existingSecret` ⇒ 渲染期 `fail`；启用 alert_svc 时从 Secret 注入 `ALERT_SVC_GRPC_TOKEN`（`secretKeyRef`）。task-svc 既有三处注入（task-svc 服务端 + controlplane/agent 客户端）保持不变，现在由 fail-fast 保证不会静默缺 secret。
- **compose 生产栈**：`deploy/docker/docker-compose.prod.yml` 的 `ALERT_SVC_GRPC_TOKEN`、`TASK_SVC_GRPC_AUTH_SECRET` 改为必填（`${VAR:?}`）；`deploy/docker/scripts/deploy.sh` 将两键加入 `REQUIRED_VARS`、`generate_env_file` 用 `rand_hex 32` 自动生成并写入 `.env`（校验 `TASK_SVC_GRPC_AUTH_SECRET != JWT_SECRET`）。
- **门禁**：`deploy/scripts/validate-deploy-assets.sh` §3 新增 3e/3f——启用 task_svc/alert_svc 但不配 secret 的 `helm template` 必须失败；配了 Secret 后必须渲染出 `TASK_SVC_GRPC_AUTH_SECRET` / `TASK_SVC_GRPC_TOKEN`（controlplane + agent）/ `ALERT_SVC_GRPC_TOKEN` 与对应 Secret 名；ServiceMonitor 全开渲染命令同步带两个测试 Secret；compose TMPENV 夹具补两键。
- **文档**：`README.md` Helm 微服务示例补 `taskGrpcAuth.existingSecret` 与 alert_svc 必填说明；`docs/task-grpc-auth.md` 补模板 fail-fast 与 compose 必填/迁移；`docs/operations.md` §4.6.0 补 compose/Helm 必填现状（并保留「代码默认仍为空，自定义/裸机部署方案 B 未做」）。

**升级提示（对既有部署的影响）**：

- Helm：未启用微服务的默认/生产部署零变化；启用了 `services.task_svc` 但未配 `taskGrpcAuth` 的安装升级时会在渲染期失败（可见错误），按 `docs/task-grpc-auth.md` 建 Secret 并设 `taskGrpcAuth.existingSecret` 即恢复；启用了 `services.alert_svc` 的安装需建含 `ALERT_SVC_GRPC_TOKEN` 的 Secret 并设 `alertGrpcAuth.existingSecret`。
- compose：既有 `.env` 需补 `ALERT_SVC_GRPC_TOKEN` 与 `TASK_SVC_GRPC_AUTH_SECRET`（均可用 `openssl rand -hex 32` 生成，后者不得等于 `JWT_SECRET`）；`deploy.sh` 预检会列出缺失变量，`init` 仅对新 `.env` 自动生成、不覆盖已有文件。
- 残余（方案 A 边界）：非 Helm/compose 的自定义/裸机部署代码默认仍开放（方案 B）；alert-svc gRPC 共享 token 仍无租户/权限绑定（per-tenant 身份为独立二期）。
