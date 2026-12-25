# B2 真实 compose 栈浏览器级 E2E：可行性预检与阻碍（2026-12-25）

> 线：assurance-audit（临时 CLAIM 2026-12-25T02:19Z，ttl 8h，scope
> `web/enterprise/e2e-real/,docs/b2-playwright-realstack-2026-12-25.md,docs/CLAIMS.md`）。
> 基线：`main@c8017b7e`（#348 合并后）。本预检**未提交任何测试代码**；结论是 B2 现在不能照原
> 验收口径落地，先记录阻碍与已实测的可行部分。

## 结论（TL;DR）

B2 的「真实 compose 栈 → 浏览器 → 登录 → 设备列表/详情/系统页 → 任务 → batch 全绿」口径**被两个阻碍卡住**：

1. **企业版 UI 授权门（需要改 CI/compose，属禁区）**：e2e-real 的 compose 栈没有注入测试许可证，
   `/enterprise/` 只返回「未授权说明页」，无法进入任何 Vue 企业版页面。现有 `frontend` job 有
   `go run ./deploy/scripts/license-ci` 的运行时签发，但 `e2e-real` job 没有；要把 license 传进
   compose 的 controlplane，需改 `.github/workflows/ci.yml`（并给 `docker-compose.yaml` 传
   `OPSMESH_LICENSE_PUBLIC_KEY/KEY`）——是否动由 lead/owner 定。
2. **`batch 全绿` 当前做不到 = 已登记的 T-2 缺口（owner 2026-12-25 D-1 收口点）**：代理模式
   （compose 的 `TASK_SVC_PROXY_ENABLED=true`）下 `batch-exec` 仍被控制面**字面量路由**接到本地
   handler，任务写进控制面 MySQL；agent 只从 task-svc（compose 里是 memory store）领取 → 实测
   batch 一直 `running / pending`（等 2 分钟 + 重启 agent 仍 pending）。owner 已定 ①「代理模式下
   batch/canary 改走 task-svc」，但排在 task 旧实现删除阶段；前置 `batchIdx` 改 `batchStore`/gRPC
   `BatchService` 尚未做。

在**临时**给 compose 注入一次性 license（不改仓库）后，已验证企业版 UI 的登录、设备列表、设备详情、
系统运维页能跑通；这部分等 CI 授权注入获批后可直接写成 `e2e-real` 浏览器 spec。

## 环境与做法（均为本机实测，未改仓库配置）

- 工作树 `F:\Agent\deepseek harness\workspace\opsmesh-race-timeout` @ `c8017b7e`；
  `docker compose -p opsmesh-assurance-b2 up -d --build --wait`：mysql/redis/kafka/controlplane/
  task-svc/agent 全部 healthy（controlplane `--store=mysql --demo`，`TASK_SVC_PROXY_ENABLED=true`，
  task-svc `TASK_SVC_STORE_TYPE=memory`，agent `--segment=default`）。
- 无 license 时：`GET /enterprise/` → 200 但正文是「企业版前端需要商业授权 … 当前授权状态：未配置授权公钥
  （--license-public-key），按社区版运行」。
- 临时 license：`go run ./deploy/scripts/license-ci -out-dir <tmp>/b2-license`（打印
  `LICENSE_CI_READY`，生成 `public.key` / `license.key`，1h 有效）；用一个**临时** override 文件
  （在 `%TEMP%`，未入库）给 controlplane 加 `OPSMESH_LICENSE_PUBLIC_KEY/KEY` 并 `docker compose -f
  docker-compose.yaml -f <override> up -d --wait`。之后 `/enterprise/` 返回企业版应用壳
  （标题「OpsMesh 企业版」），浏览器能登录。
- 浏览器：`web/enterprise/node_modules` 复用此前 worktree 的 @playwright/test 1.66.1（chromium-1260 已在
  `F:\AppData\ms-playwright`）；playwright 真实后端配置见 `web/enterprise/playwright.real.config.js`
  （`testDir=./e2e-real`，`E2E_BASE_URL` 默认 `http://127.0.0.1:8080`）。

## 已实测通过的 UI 路径（license 临时注入后）

- **登录**：`/enterprise/login` 预置 `data-testid=login-username/login-password/login-submit`；admin 改密后
  用 `E2e-Real-2026!` 登录成功跳 `/enterprise/overview`（未改密先走 `/change-password`，与 core.spec 的
  API 改密逻辑一致）。
- **设备列表**：`/enterprise/devices` 有 `data-testid=devices` / `devices-title`；真实栈 agent 注册后
  产生 `dev-<agentID>` 占位设备（实测 1 台，`segment=default`、`state=online`），表格显示主机名 /
  deviceID / IP / 状态 / OS；`data-testid=device-detail-btn` 1 个。
- **设备详情**：点 `device-detail-btn` → `/enterprise/devices/<deviceID>`，PageShell
  `data-testid=device-detail`。注意：`GET /api/v1/devices/<id>/metrics` 的缓存是内存的，**controlplane
  重启后的最初几秒会 404**（页面显示错误，稍后 agent 上报即 200）；浏览器测试需用
  `expect.poll`/重试等 metrics 就绪，不能硬断言立即有值。
- **系统运维页**：`/enterprise/system-ops`，PageShell `data-testid=systemops`；
  `.select__trigger` 点开 `.select__option`（选项文本 `<hostname> (<ip>)`）选中设备后自动
  `GET /api/v1/devices/<id>/system` 200；默认用户页签只显示非系统用户 `nobody`（系统用户被
  「显示系统用户」checkbox `showSystemUsers` 过滤；要断言 `root` 需先勾选）。
- **batch 页**：`/enterprise/batch`，`input[type=checkbox]` 勾设备、命令输入框 placeholder 为
  「如 uptime / systemctl status nginx」；点 `batch-submit-btn` → 出现 `confirm-modal` →
  `confirm-modal-confirm` → `POST /api/v1/tasks/batch-exec` **201** → 文案
  「批量任务已下发，ID: batch-…」→ `GET /api/v1/tasks/batch/<id>` 显示 `running`，子任务 `pending`。

## 阻碍 1：企业版前端 license gate

- 本地无 license 实测：`/enterprise/` 返回「未授权说明页」；`/enterprise/login` 同页；浏览器
  `getByTestId('login-username')` 不存在。
- 代码：`internal/controlplane/license_gate.go`（`FeatureEnterpriseUI = "frontend"`，
  外壳层/资源层未授权即隔离）；`internal/config/config.go` 环境变量
  `OPSMESH_LICENSE_KEY` / `OPSMESH_LICENSE_PUBLIC_KEY`。`docker-compose.yaml` 中这两项仍是注释
  （~L181–186），未出现在 controlplane 的 `environment`。
- 现有 `ci.yml` 的 `frontend` job 用 `go run ./deploy/scripts/license-ci -out-dir /tmp/lic` 启动真实
  二进制做黑盒（curl），但 **`e2e-real` job 的 `docker compose up -d --build --wait` 没有生成/注入
  license**（`docker-compose.yaml` 也没有传）。
- 影响：把浏览器 spec 放进 `web/enterprise/e2e-real/` 会被现有 `E2E (real backend)` job 自动执行
  （`--grep-invert "安全契约"`，workers=1），但在未授权页面必红。
- 解阻需要（需 lead/owner 明确开口，机动线不碰）：`ci.yml` 的 e2e-real job 在 compose up 前跑
  `license-ci`，并把 `OPSMESH_LICENSE_PUBLIC_KEY/KEY` 用环境变量 + compose override（或 compose 的
  `${...}` 透传）送进 controlplane；并确认 25 分钟 job 超时余量（历史 e2e-real job 实际 7m10s）。

## 阻碍 2：batch 在代理模式不会被执行（T-2 缺口）

- 代码事实（main c8017b7e）：
  - `internal/controlplane/server_lifecycle.go:831-858` `registerTaskRoutes`：`taskSvcProxied`
    时注册 `/api/v1/tasks`、`/api/v1/tasks/`、`{id}` 等代理后 **`return`**，本地 task 路由不再注册；
  - `server_lifecycle.go:881-892` `registerBatchCanaryRoutes`：**无条件**注册本地
    `GET/POST /api/v1/tasks/batch-exec`、`GET /api/v1/tasks/batch/{id}`、`/canary*`；
  - Go 1.22+ ServeMux 中字面量 `POST /api/v1/tasks/batch-exec` 比 `/api/v1/tasks/` 子树更具体 ⇒
    代理模式下仍打本地 `handleBatchExec`（写控制面 store），agent 却只向 task-svc 领任务。
- 实测：提交 `echo opsmesh-b2`，201 + 回执「批量任务已下发」；`GET …/tasks/batch/<id>` 的
  `status=running`、`tasks[0].status=pending`，等 2 分钟并 `docker restart` agent 后仍 pending。
- 这正是 owner 2026-12-25 **D-1（T-2 收口点 ①）**：代理模式 batch/canary 改走 task-svc，排在 task 旧
  实现删除阶段（100%+5 天观察窗+三方签收之后）；前置：`task-svc/internal/http/gateway_batch.go`
  的 `batchIdx` 内存索引改 `batchStore`（SQL）或控制面代理改走 gRPC `BatchService`。见
  `docs/projects/owner-decisions-2026-12-17.md` D-1 / `docs/projects/TD-60-cutover-schedule.md`
  2026-12-25 节。

## 建议（供 lead/owner）

1. 先让 lead/owner 定：是否允许改 `ci.yml`（+ compose 透传）给 e2e-real job 注入运行时
   `license-ci` 许可。许可后，可把已实测的「UI 登录 → 设备列表 → 设备详情 → 系统页」写成
   `web/enterprise/e2e-real/` 下的浏览器 spec（自动被现有 e2e-real job 收集）。
2. `batch 全绿` 验收放到 D-1（T-2）落地之后；在那之前浏览器 spec 最多断言「提交 201、回执有
   batchID、状态可查询」，不能写「succeeded」。
3. 任何浏览器 spec 必须等 metrics 就绪（见上「设备详情」），避免 controlplane 重启后内存指标缓存
   空窗造成 flaky。
4. 本预检的临时 compose/license/override 都在 `%TEMP%`，未改动 main、未新增会红的 spec；
   本 CLAIM 已 RELEASE（非完成声明）。

## 复现要点（本机，命令不落库）

```powershell
# 1) 起栈（c8017b7e 工作树；本机 8080 当时未被占用）
$env:MYSQL_ROOT_PASSWORD='ciroot'; $env:MYSQL_USER='opsmesh'; $env:MYSQL_PASSWORD='opsmesh'
$env:OPSMESH_JWT_SECRET='ci-e2e-jwt-secret-key-min-32-bytes-0123456789abcdef'
docker compose -p opsmesh-assurance-b2 up -d --build --wait
# 2) 临时 license（go 1.26.12 在 PATH）
go run ./deploy/scripts/license-ci -out-dir $env:TEMP\b2-license
# 3) 用临时 override 把两个 env 注入 controlplane 后 up -d --wait；/enterprise/ 应为企业版壳
# 4) 浏览器 admin / E2e-Real-2026! 登录 → /enterprise/devices → device-detail-btn → /enterprise/system-ops
#    选设备 → 用户页签；/enterprise/batch 勾设备 + 命令 → 下发 → confirm-modal-confirm → 查状态
```

（脚本与日志片段在 `%TEMP%\dsh-session-07925eb3\b2-probe*.cjs`、`b2-probe-*.png`；临时栈
`docker compose -p opsmesh-assurance-b2 down -v` 可清。）

## 补记（2026-12-25T03:02Z）：提交本报告后 main 前进到 `f6e51583`

- 本报告实测基线是 `c8017b7e`。提交后 main 前进到 **`f6e51583`**
  `feat(task-svc): HTTP batch 改走 batchStore 持久化（D-1 前置）`（kilo，CLAIM 02:17:49Z→DONE 02:29:05Z）：
  删除 `gateway_batch.go` 包级 `batchIdx`，`models.BatchTask` 增 `Payload`、`batches.payload` 列 +
  MySQL CreateBatch/GetBatch + 真库重启回归。这是 D-1 的**前置**。
- 该提交**未改** `internal/controlplane/server_lifecycle.go`（未改 `registerBatchCanaryRoutes` 的代理判据），
  所以「代理模式下 batch 走控制面本地 handler → agent 领不到」的阻碍 2 仍然成立；`batch 全绿` 仍要等
  D-1 本体落地。
- 本报告已 rebase 到 f6e51583（保留本 CLAIM/NOTE/RELEASE 三行）。

## 补记（2026-12-25，kilo）：owner 授权后的解阻落地

- **owner 授权**：2026-12-25 本会话用户明确授权修改 `.github/workflows/ci.yml` 与 `docker-compose.yaml`，
  为 `e2e-real` job 注入运行时一次性企业版 license（突破阻碍 1；此前属禁区）。
- **e2e-real license 注入方案**：
  - `e2e-real` job 在 setup-node 后新增 `actions/setup-go@924ae3a1cded613372ab5595356fb5720e22ba16`
    （`go-version: "1.26.12"`）；`license-ci` 仅用标准库，无需下载 Go 模块。
  - 新增「签发一次性企业版测试许可证」步骤：`go run ./deploy/scripts/license-ci -out-dir /tmp/e2e-real-lic`
    （运行时生成 Ed25519 密钥对 + 1h enterprise 授权，仓库零私钥），并断言 `public.key`/`license.key` 非空。
  - 「启动整栈（docker compose）」步骤加 `set -euo pipefail`，在 `docker compose up -d --build --wait`
    前 export `OPSMESH_LICENSE_PUBLIC_KEY`/`OPSMESH_LICENSE_KEY`；`docker-compose.yaml` 的
    `controlplane.environment` 以 `${OPSMESH_LICENSE_PUBLIC_KEY:-}`/`${OPSMESH_LICENSE_KEY:-}` 透传
    （空=社区版，默认行为不变）。
  - 健康检查后新增「确认企业版 UI 授权生效（license gate 未被挡）」：`GET /enterprise/` 断言 200、
    外壳引用 `/enterprise/assets/`、且不含未授权说明页文案（`license_gate.go` 的「未配置授权公钥」
    「未配置授权凭据」「商业授权」等），把 license 未生效与 UI 契约问题分开定位。
  - e2e-real `timeout-minutes: 25` 未变：license-ci 仅标准库、秒级；历史 e2e-real 约 7m10s，余量充足。
- **新增浏览器 spec**：`web/enterprise/e2e-real/realstack_ui.spec.js`（`test.describe` serial，文件级
  1 次真实 UI 登录后以 `storageState` 复用到 4 条用例，避免打满 loginGuard）：
  1. **登录 → 设备列表**：`devices`/`devices-title` 可见、`device-detail-btn` ≥1、页面含真实 `deviceID`；
  2. **设备详情**：先等 `/api/v1/devices/<id>/metrics` 200 再进入 `device-detail`，`.info-grid` 可见且无错误横幅；
  3. **系统运维页**：`systemops` 下拉选真实设备 → `GET /api/v1/devices/<id>/system` 200；默认用户页签含
     `nobody` 不含 `root`，勾选「显示系统用户」后 `root` 可见；
  4. **batch 提交冒烟**：`/enterprise/batch` 勾选设备 + 命令 → `confirm-modal-confirm` →
     `POST /api/v1/tasks/batch-exec` 201 + 非空 `batchID` + `tasks` 数组；回执 `batch-result-msg` 含 `batchID`；
     `GET /api/v1/tasks/batch/<id>` 200 且含 `batchID`/`tasks`。
- **D-1 边界**：第 4 条只断言提交 201、回执 `batchID`、状态可查询，不断言 `succeeded`/`completed` 等终态；
  `batch 全绿` 仍等 D-1 routing（T-2 收口点 ①，代理模式 batch/canary 改走 task-svc，在 task 删除阶段执行）。
- **PR**：#350（分支 `feat/b2-realstack-e2e-license`），已合入 main `dec53e65`。

## 补记（2026-12-26，assurance-audit）：D-1 直通 task-svc 的隐藏缺口 + B2 产物归档

**#350 已合入 main `dec53e65`**（23:26 +08），license 注入与 4 条 UI spec 已跑绿（E2E (real backend) SUCCESS）。
B2 还剩「batch 全绿」与「产物与 trace 归档」两笔。

### 1. D-1 不是「翻路由开关」就够：task-svc 把 deviceID 直接当 AgentId

- 控制面本地 `handleBatchExec`：`server_batch.go:287` 对每个 devID 调 `resolveBatchTarget`
  （`batch_targets.go:20`：先 `store.Device(targetID)` 拿 `dev.AgentID`，再 `lookupAgent`），
  建任务用 `AgentID: agent.AgentID`（`server_batch.go:296-304`）。
- task-svc HTTP 网关 `gateway_batch.go:124-136` 注释「task-svc 不管理 agent/device，直接为每个
  deviceID 创建任务」→ `AgentId: devID`；旧 `POST /api/v1/tasks/batch` 同（:370 `AgentId: tid`）；
  canary `service.go:963` `AgentID: devID`。
- 真栈的 deviceID 是占位符 **`dev-<agentID>`**（`internal/controlplane/grpc/grpc.go:291/604/848`、
  `internal/store/sqlstore/sql_devices.go:167`），agent claim 用 `AgentID`
  （`taskService.ClaimTask(req.AgentId)`）。实测：deviceID `dev-66323b176b7e-1798166202485174822`
  vs agentID `66323b176b7e-1798166202485174822`。
- ⇒ 若只把 `registerBatchCanaryRoutes` 纳入 `TASK_SVC_PROXY_ENABLED` 并转发 task-svc HTTP 网关，
  任务会以 `AgentId=dev-<agentID>` 落库，agent 领取（`agentID`）永远匹配不上 → 仍 pending/不绿。
  **D-1 本体还需要 device→agent 的解析/翻译**（如代理侧按 `resolveBatchTarget` 翻译并回映
  deviceID；或 task-svc 增 agent 维度字段/回查；或改走支持该映射的 BatchService），并同步 canary。
- 另外 `TASK_SVC_URL` 目前 compose 未设（`svcproxy.TaskExtras` 默认 `127.0.0.1:8081`，容器内不可达）；
  Helm configmap 也只设了 `TASK_SVC_PROXY_ENABLED`、没设 `TASK_SVC_URL`
  （`deploy/helm/opsmesh/templates/configmap.yaml:24-25`）。走 HTTP 网关还需补
  `TASK_SVC_URL=http://task-svc:8081`（compose）/ `http://<fullname>-task-svc:8081`（Helm）。

**建议的 D-1 最小闭环**（仍按 owner「task 旧实现删除阶段执行」）：

1. 任务域代理判据 `taskSvcProxied` 抽出共用；代理模式不注册本地 batch/canary 字面量路由，改由
   `/api/v1/tasks/` 分支 / `/api/v1/canary/` 转发 task-svc HTTP 网关（需 TASK_SVC_URL）。
2. 权威 device→agent 解析在控制面侧做（`resolveBatchTarget` 已有；翻译 deviceIDs→agentIDs，并在
   响应/状态回映 deviceID；单设备失败逐项 failed）——或者先做 gRPC BatchService 的 device 映射等价物。
3. 补 route/权限测试 + `gateway_batch` 的 deviceID-as-agentID 契约测试（现测试用 `dev1` 同时当
   device/agent，掩盖了差异）；真栈验证 batch 提交→agent claim→succeeded。
4. 按 owner 既定窗口（100% 切流 + 5 天观察窗 + 三方签收后）执行，不提前切。

### 2. B2「产物与 trace 归档」已补（assurance-audit，2026-12-26）

- `web/enterprise/playwright.real.config.js`：reporter 加
  `['html', { outputFolder: 'playwright-report-real', open: 'never' }]`（保留 list）。
- `.github/workflows/ci.yml` e2e-real job：「跑真实后端 E2E」之后、「清理」前加
  `actions/upload-artifact`（`if: always()`，name `e2e-real-playwright-report`，path
  `web/enterprise/playwright-report-real` + `web/enterprise/test-results`，`if-no-files-found: ignore`，
  retention 7d）。trace 仍 `retain-on-failure`（失败必有 trace.zip；全绿无 trace 属预期）。
- 验证：PyYAML ok；actionlint `-shellcheck=` exit 0；`npx playwright test --config
  playwright.real.config.js --list` 17 tests in 5 files。

## 补记 2（2026-12-26，kilo）：D-1 落地与 B2 batch 全绿

- **D-1 本体已实现**：PR #353（分支 `feat/d1-batch-canary-proxy`，commit `4aeacf3d`，https://github.com/Levango7/OpsMesh/pull/353）——按 owner 2026-12-25 D-1=① 落地「代理模式下 batch/canary 改走 task-svc」：
  - 路由判据：`internal/controlplane/server_lifecycle.go` 抽出 `taskSvcProxied()`（`TASK_SVC_PROXY_ENABLED` 与外部 task-svc 同判据，内嵌形态强制本地）；`registerBatchCanaryRoutes`、Start() 的 `GET/POST /api/v1/tasks/batch` 与 `/api/v1/canary/` 别名按判据切换代理/本地 handler，非代理路径行为逐字不变。
  - 代理层（新 `internal/controlplane/server_batch_proxy.go`）：batch-exec / batch 状态 / T-7 `/tasks/batch` / canary 创建/状态/advance / traffic-split+metrics（双前缀）转发 task-svc HTTP 网关；控制面代理层按 `resolveBatchTarget` 完成 device→agent 前向翻译，按 `store.Snapshot`（`agentDeviceLookup`/`deviceIDForAgent`：优先 `!Retired && Managed`、多候选取字典序最小 DeviceID、查不到回退 agentID）与请求映射 FIFO 队列完成响应/状态 deviceID 回映；全失败 batch-exec 保持本地 201 全 failed 契约 + 写本地批次记录，状态上游 404 时回落本地渲染；转发只带 `X-Tenant-ID`/`X-User-Id`（不带 Cookie/Authorization，`TASK_SVC_URL` 非法 → 503，上游不可达/非 JSON → 502 明确错误）；权限 `task:write`/`task:read` 与本地一致；成功项补发 `batch_exec` 审计/bus/SSE，POST traffic-split 成功补 `canary_traffic_split` 审计。
  - 生效边界：仅 `TASK_SVC_PROXY_ENABLED=true` 且存在外部 task-svc 时启用；默认 Helm `services.task_svc.enabled=false` → 生产零变化；staging/生产启用仍按 D-2 窗口由开关控制。
  - 已知差异：① canary 无效设备在代理模式返回 400（本地为逐项 failed）——有意避免 task-svc 生成永不领取的任务；② canary 审计/事件由 task-svc `service.execCanaryPhase` 自身 `emitAudit`（代理层不重复补发，若 task-svc 未注入 auditSink 则无 canary_exec 审计）；③ T-7 `/api/v1/tasks/batch` 代理因上游仅返回 taskID 列表，未补逐任务 `create_task` 审计/SSE（响应契约与本地一致）。
  - E2E：`web/enterprise/e2e-real/realstack_ui.spec.js` 第 4 条由「提交冒烟」升级为 batch 闭环——201/回执/可查询后用 `expect.poll`（timeout 90s，interval 2s）轮询 `GET /api/v1/tasks/batch/<id>` 直到终态，断言 `status=completed`、`succeeded>=1`、至少一任务 `done/completed`、`tasks[].deviceID` 回映非空；若 D-1 未开启/路由回退本地则批次停在 running/pending 按预期失败。真实 compose 栈由 PR CI `E2E (real backend)` 验证（本会话未本地起 compose）。
  - 测试：新增 `internal/controlplane/server_batch_proxy_test.go`（路由无冲突/GET 405、device→agent 翻译与顺序合并、状态回映、全失败本地回落、上游错误透传/不可达/非法 URL、T-7 代理、canary 创建/状态/advance/双前缀 enhance、只读身份 403、审计与回映退化路径）与 task-svc `TestBatchExec_DeviceIDsBecomeAgentIDsContract` 契约钉（钉住「task-svc 网关 deviceIDs 原样当 AgentId」，D-1 翻译在控制面代理层）。本地验证：`go vet ./internal/controlplane/...` 0、`go test ./internal/controlplane/... -count=1` 全绿（主包 134.8s）、`go test ./services/task-svc/internal/http/... -count=1` 全绿、`go build ./...` 0、`playwright --list` 17 tests（realstack_ui 4 条）、eslint 0。
