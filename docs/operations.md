# OpsMesh 运维手册

> 版本：v0.1 · 编制日期：2026-08-17 · 适用基线：OpsMesh MVP（Helm Chart `deploy/helm/opsmesh`、systemd unit `deploy/systemd/`、docker-compose 一键体验环境）
>
> 本文档为 OpsMesh 平台运维工程师（SRE/Ops）提供从部署、配置、日常运维到故障处置、巡检 SOP、升级与性能调优的完整操作手册。所有命令假设 Helm release 名为 `opsmesh`、命名空间为 `opsmesh`、systemd 单元名为 `opsmesh-controlplane` / `opsmesh-agent`，按实际环境替换。
>
> 配套文档：
> - 部署细节见 [deployment-guide.md](./deployment-guide.md)
> - 灾难恢复与备份见 [dr-runbook.md](./dr-runbook.md)
> - 配置 flag 矩阵见 [flag-matrix.md](./flag-matrix.md)
> - 安全机制见 [security-mechanism.md](./security-mechanism.md)

---

## 第1章 部署指南

OpsMesh 控制面与 agent 共用同一份二进制 `opsmesh`，通过 `--mode=controlplane|agent` 切换角色。本章给出四种典型部署方式的落地步骤，按场景选择即可。

| 部署方式 | 适用场景 | 数据持久化 | 高可用 | 推荐环境 |
|---|---|---|---|---|
| Docker Compose | 本地开发/演示/快速体验 | mysql 容器卷 | 否 | dev/demo |
| Helm Chart | Kubernetes 集群生产部署 | MySQL StatefulSet + PV | 控制面多副本 + leader 选举 | prod/staging |
| systemd | 物理机/VM 裸金属 | 外部托管 MySQL/Redis | 由部署方保障 | prod（无 K8s） |
| 裸金属（手动二进制） | 边缘节点/受限环境 | 外部 MySQL/Redis | 单实例或外部 LB | edge/air-gap |

### 1.1 Docker Compose 部署

**生产形态（推荐，客户交付走这条）**：`deploy/docker/docker-compose.prod.yml` 由 `deploy/docker/scripts/deploy.sh`
驱动——自动生成 `.env`（随机强口令 / 加密密钥）、自签 TLS 证书、微服务独立库，控制面默认 HTTPS，
并内置部署前预检与部署后冒烟测试。

```bash
cd deploy/docker
bash scripts/deploy.sh init            # 首次：生成 .env + 自签证书（幂等，不覆盖已有 .env）
bash scripts/deploy.sh up              # 预检 → 构建 → 起栈 → 冒烟测试（默认子命令）
bash scripts/deploy.sh up -y           # 非交互（端口占用等确认自动同意；无人值守才用）
bash scripts/deploy.sh up --proxy -y   # 叠加 Nginx 终止 TLS（控制面转明文，仅内网监听）
bash scripts/deploy.sh smoke           # 只跑冒烟（需栈已在运行）
bash scripts/deploy.sh down            # 停止并移除容器（保留数据卷）
bash scripts/deploy.sh --help          # 全部子命令与参数
```

初始 admin 口令在 `deploy/docker/.env` 的 `ADMIN_PASSWORD`（首次登录强制改密，见 §3.4.0）；
部署完成后按 §1.5 用 `deploy/scripts/verify-runtime.sh` 复验。

**开发/演示形态**：仓库根目录 `docker-compose.yaml` 提供 controlplane + agent + mysql + redis 一键环境（明文 HTTP、零配置），适合开发/演示，**不要用于生产**。

#### 1.1.1 前置条件

- Docker 20.10+ 与 Docker Compose v2
- 端口 8080 / 9090 / 9091 未被占用
- 可观测性侧另需 9092（Prometheus）/ 9094（Alertmanager）/ 4317-4318（OTLP）/ 3100（Loki）/ 8888（collector 自身指标）
  - **Windows + Docker Desktop 的一条实测陷阱**：`netsh int ipv4 show excludedportrange protocol=tcp`
    列出的"系统保留段"里若含 4317/4318（本机实测落在 `4311-4410`），`netstat` 看是空闲、
    但绑定会报 `ports are not available: … WSAEACCES`。更阴的是**宿主机重启后**，
    原本已绑上的容器可能变成"Up + 健康检查通过 + 宿主端口其实没发布"——
    `deploy.sh` 的宿主侧端口预检看不见这种保留段，靠 `verify-runtime.sh` §1b
    （比对 `HostConfig.PortBindings` 与 `NetworkSettings.Ports`）才能抓到。
    处置：换宿主端口（如 `OTEL_GRPC_PORT=14317`，容器内仍是 4317，服务间调用不受影响）。
- 仓库根目录可写（构建镜像与挂载卷）

#### 1.1.2 启动与停止（开发/演示形态）

命令示例：Docker Compose 启停

```bash
# 启动（首次会构建镜像）
docker compose up -d

# 查看状态
docker compose ps

# 访问仪表盘：浏览器打开 http://localhost:8080

# 停止服务
docker compose down

# 停止并清理数据卷（彻底重置）
docker compose down -v
```

#### 1.1.3 自定义 JWT 密钥

默认 `OPSMESH_JWT_SECRET` 为空（dev 随机兜底）。若需固定密钥（如 CI 复用会话）：

```bash
export OPSMESH_JWT_SECRET=$(openssl rand -hex 32)
docker compose up -d
```

#### 1.1.4 服务拓扑

```
controlplane (HTTP 8080 / gRPC 9090 / metrics 9091) → mysql:3306 + redis:6379
agent → controlplane:8080
```

> **注意**：docker-compose.yaml 默认开启 `--demo`，保持 `admin/admin123` 可登录。生产部署严禁使用本方式，请改用 Helm + `values-production.yaml`。

### 1.2 Helm Chart 部署（Kubernetes）

仓库自带完整 Helm Chart（`deploy/helm/opsmesh/`），含 `Chart.yaml` / `values.yaml` / `values-production.yaml` / `templates/` 全套模板，可一键部署控制面 + agent DaemonSet + MySQL + Redis + 备份 CronJob。

#### 1.2.1 开发/体验部署

命令示例：Helm 一键部署开发环境

```bash
# 单副本 + memory store（零外部依赖）
helm install opsmesh ./deploy/helm/opsmesh -n opsmesh --create-namespace

# 查看
kubectl get all -n opsmesh
```

#### 1.2.2 生产部署

命令示例：Helm 生产部署

```bash
# 3 副本 + mysql 持久化 + TLS + require-auth
helm install opsmesh ./deploy/helm/opsmesh -n opsmesh --create-namespace \
  -f deploy/helm/opsmesh/values-production.yaml \
  --set controlplane.provisionSecret=$(openssl rand -hex 32) \
  --set controlplane.jwtSecret=$(openssl rand -hex 32)
```

#### 1.2.3 升级到生产配置

```bash
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  -f deploy/helm/opsmesh/values-production.yaml
```

> **注意**：`helm upgrade` 不轮换 `jwtSecret` / `provisionSecret`（通过 `lookup` 复用已存在 Secret）。换密钥须先 `kubectl delete secret <对应 Secret>` 再 upgrade。

#### 1.2.4 关键 values 差异

表：values.yaml 与 values-production.yaml 关键差异对照表

| 路径 | 开发默认 | 生产值 | 说明 |
|---|---|---|---|
| `controlplane.replicaCount` | 1 | **3** | HA 副本数 |
| `controlplane.store` | memory | **mysql** | 多副本必须 mysql |
| `controlplane.production` | false | **true** | 生产模式 |
| `controlplane.requireAuth` | false | **true** | 强制鉴权 |
| `controlplane.tls.enabled` | false | **true** | gRPC TLS/mTLS（证书同时可供 Web/REST） |
| `controlplane.cookieSecure` | false | **true** | Cookie Secure |
| `controlplane.resources.limits.cpu` | 500m | **2000m** | 资源放大 |
| `controlplane.resources.limits.memory` | 512Mi | **2Gi** | 资源放大 |
| `controlplane.affinity` | {} | **podAntiAffinity** | 跨节点分散 |
| `agent.workerConcurrency` | 4 | **8** | worker 池并发度 |
| `agent.taskTimeout` | 120s | **300s** | 单任务超时 |
| `mysql.persistence.size` | 10Gi | **100Gi** | 数据卷扩容 |
| `redis.persistence.size` | 5Gi | **20Gi** | 缓存卷扩容 |
| `observability.serviceMonitor.enabled` | false | **true** | Prometheus 采集 |
| `observability.prometheusRule.enabled` | false | **true** | 内置告警规则 |

### 1.3 systemd 部署（裸金属/VM）

适合物理机/VM 裸金属部署。仓库提供 `deploy/systemd/` 下的 service 文件与环境变量模板。

#### 1.3.1 文件清单

| 文件 | 说明 |
|---|---|
| `opsmesh-controlplane.service` | 控制面 systemd unit（含安全加固） |
| `opsmesh-controlplane.env` | 控制面环境变量模板（EnvironmentFile 加载） |
| `opsmesh-agent.service` | agent systemd unit（含安全加固） |

#### 1.3.2 安装步骤

命令示例：systemd 安装控制面

```bash
# 1) 创建专用用户与目录
useradd -r -s /usr/sbin/nologin opsmesh
install -d -m 0750 /etc/opsmesh /var/lib/opsmesh /var/log/opsmesh

# 2) 放置二进制
install -m 0755 opsmesh /usr/local/bin/opsmesh

# 3) 放置配置
install -m 0640 deploy/systemd/opsmesh-controlplane.env /etc/opsmesh/
install -m 0644 deploy/systemd/opsmesh-controlplane.service /etc/systemd/system/
install -m 0644 deploy/systemd/opsmesh-agent.service /etc/systemd/system/

# 4) 编辑环境变量（填入实际 MySQL/Redis/JWT 等）
vim /etc/opsmesh/opsmesh-controlplane.env

# 5) 启用并启动
systemctl daemon-reload
systemctl enable --now opsmesh-controlplane
```

#### 1.3.3 Agent 部署

命令示例：systemd 安装 agent

```bash
# 创建 agent 环境变量文件
cat > /etc/opsmesh/opsmesh-agent.env << 'EOF'
OPSMESH_CONTROL_ADDR=http://controlplane-host:8080
OPSMESH_SEGMENT=seg-a
OPSMESH_DATA_DIR=/var/lib/opsmesh
EOF

# 启用并启动
systemctl enable --now opsmesh-agent
```

#### 1.3.4 安全加固要点

systemd unit 已内置以下安全指令（无需手动配置）：

- `NoNewPrivileges=true`：禁止提权
- `ProtectSystem=strict`：`/usr`、`/boot`、`/etc` 只读
- `ProtectHome=true`：`/home`、`/root` 不可见
- `PrivateTmp=true` / `PrivateDevices=true`：私有 `/tmp` 与 `/dev`
- `ProtectKernelTunables=true` / `ProtectKernelModules=true`：禁止改内核参数/加载模块
- `RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX`：仅允许 IPv4/IPv6/Unix 套接字
- `SystemCallFilter=@system-service`：限制系统调用集合
- `CapabilityBoundingSet=` / `AmbientCapabilities=`：清空所有 Linux capabilities
- `User=opsmesh` / `Group=opsmesh`：非 root 运行

> **注意**：systemd 的 `EnvironmentFile` 不支持 `${VAR:-default}` 展开语法，所有变量须直接填值（与 docker-compose 不同）。

### 1.4 裸金属手动部署（无 systemd）

适用于边缘节点、air-gap 环境或临时验证。

命令示例：裸金属手动起控制面

```bash
# 1) 准备二进制与配置（环境变量或 flag）
export OPSMESH_STORE=mysql
export OPSMESH_MYSQL_DSN="user:pass@tcp(mysql:3306)/opsmesh?parseTime=true"
export OPSMESH_REDIS_ADDR=redis:6379
export OPSMESH_JWT_SECRET=$(openssl rand -hex 32)
export OPSMESH_PRODUCTION=true
export OPSMESH_TLS_CERT=/etc/opsmesh/tls/server.crt
export OPSMESH_TLS_KEY=/etc/opsmesh/tls/server.key

# 2) 前台启动（生产应配合 nohup/setsid/tmux 持久化）
./opsmesh --mode=controlplane --advertise-addr=http://0.0.0.0:8080

# 3) agent 端
./opsmesh --mode=agent \
  --control-addr=http://controlplane:8080 \
  --segment=edge-a \
  --data-dir=/var/lib/opsmesh
```

裸金属部署建议叠加 `systemd` 或 `supervisor` 做进程托管，避免裸进程意外退出后无人拉起。

### 1.5 部署后自检

**自动化（推荐）**：部署完成后直接跑随仓库交付的黑盒断言脚本（只读、不改动被测系统，退出码即结论）：

```bash
bash deploy/scripts/verify-runtime.sh        # 期望：断言汇总 PASS=N FAIL=0，退出码 0
bash deploy/scripts/validate-deploy-assets.sh # 静态门禁（版本源/服务矩阵/Helm/Compose/k8s 清单）
```

`verify-runtime.sh` 覆盖：宿主端口发布真实性（`internal` 网络静默丢弃回归）、控制面 TLS 与明文拒绝、
P0-1 鉴权链路（错误口令与预置弱口令拒绝 / 强制改密 / 改密前不签发可用 token）、微服务健康与 `/metrics`
暴露面、Prometheus 采集目标全 UP 与 0 firing 告警、多库隔离与建表落库。

**手工抽查**（生产形态默认 HTTPS；`<cp>` 为控制面地址）：

| 验证项 | 命令 | 期望 |
|---|---|---|
| 控制面健康 | `curl -k https://<cp>:8080/healthz` | `ok`（反代形态走 `http://<gateway>/healthz`） |
| 明文必须被拒 | `curl -s -o /dev/null -w '%{http_code}' http://<cp>:8080/healthz` | `000` 或 `400`（**不得为 2xx**） |
| gRPC 端口 | `nc -zv <cp> 9090` | succeeded |
| metrics 端口 | `curl http://<cp>:9091/metrics \| head -5` | Prometheus 文本；**该端口无鉴权，故经 `--metrics-allow-cidr` 准入**（生产模式未配置白名单时一律 403，仅内网/白名单可达） |
| 仪表盘 | 浏览器 `https://<cp>:8080` | 登录页 |
| Agent 在线 | 仪表盘设备页 / `opsmesh_agents_total` | ≥1 |
| MySQL 连接 | 控制面日志无 `dial tcp ...:3306` 错误 | 无错误 |
| MySQL 落库 | 各微服务库（`opsmesh_device` / `opsmesh_task` / `opsmesh_alert` / `opsmesh_config`）有表 | 建表存在（`*_STORE_TYPE=sql` 时服务启动即建表） |
| 备份 CronJob | `kubectl get cronjob -n opsmesh` | opsmesh-mysql-backup |

---

## 第2章 配置说明

OpsMesh 采用「flag 优先、环境变量兜底」的统一配置模型（`internal/config/config.go`）。同一份二进制通过 `--mode` 切换 controlplane / agent 角色，所有配置项均同时支持 flag 与 `OPSMESH_*` 环境变量。

### 2.1 配置加载优先级

```
显式 flag > 环境变量 OPSMESH_* > 代码默认值
```

- 显式传入的 flag 永远生效（不会被环境变量覆盖）
- 未显式传 flag 时，环境变量兜底
- 二者皆未设置则使用代码默认值

> **注意**：systemd `EnvironmentFile` 不支持 `${VAR:-default}` 展开，所有变量须直接填值。docker-compose 支持 `${VAR:-default}`。

### 2.2 模式与角色

表：模式与角色配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--mode` | `OPSMESH_MODE` | controlplane | 运行角色：controlplane \| agent |
| `--production` | `OPSMESH_PRODUCTION` | false | 生产模式：默认开启 require-auth、cookie-secure、grpc-require-signature，强校验 TLS/JWT/EncryptionKey |
| `--demo` | `OPSMESH_DEMO` | false | 演示模式：每个 agent 注册预置示例任务；强制关闭 grpc-require-signature；保持 public-register=true |
| `--replicas` | `OPSMESH_REPLICAS` | 1 | 控制面副本数（>1 须 `--store=mysql`） |

#### 2.2.1 demo vs production 模式对照

表：demo 与 production 模式行为对照表

| 行为 | demo 模式 | production 模式 |
|---|---|---|
| `require-auth` | 不强制 | **强制开启**（除非显式 false） |
| `cookie-secure` | false | **true**（除非显式 false） |
| `grpc-require-signature` | **强制关闭** | **默认开启**（除非显式 false） |
| `public-register` | **强制 true**（接口开放） | 默认 false（关闭公开注册） |
| `allow-public-register` | false（仍走审批） | false |
| TLS 校验 | 不强制 | **强制**（`--tls-cert` 与 `--tls-key` 均必填，否则启动失败） |
| Web/REST 协议 | 明文（无证书时） | `--http-tls=auto`（默认）：有证书即 **HTTPS**；显式 `off` 才明文（须由上游反代终止 TLS，启动时告警） |
| `jwt-secret` 校验 | 不强制 | **强制 ≥32 字节**，否则启动失败 |
| `encryption-key` 校验 | 不强制 | **强制非空**，否则启动失败 |
| `store=memory` | 允许 | 告警（多副本分裂） |
| admin 密码 | 固定 `admin/admin123` | 由 `OPSMESH_ADMIN_PASSWORD`（推荐）或 `--admin-password-file` 交付；两者都未配置时**拒绝启动** |
| 预置 operator/viewer | `operator123` / `viewer123` 可登录 | 启动时替换为随机不可知口令（账号保留，须删除重建） |

### 2.3 网络与端口

表：网络与端口配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--http-port` | `OPSMESH_HTTP_PORT` | 8080 | 控制面 HTTP(B/S) 端口 |
| `--grpc-port` | `OPSMESH_GRPC_PORT` | 9090 | gRPC 端口（agent 注册通道） |
| `--metrics-port` | `OPSMESH_METRICS_PORT` | 9091 | Prometheus metrics 端口 |
| `--advertise-addr` | `OPSMESH_ADVERTISE_ADDR` | `http://127.0.0.1:<http-port>` | 控制面对外可达地址（拼接 bootstrap 命令） |
| `--control-addr` | `OPSMESH_CONTROL_ADDR` | `http://127.0.0.1:8080` | agent 单控制面地址 |
| `--control-addrs` | `OPSMESH_CONTROL_ADDRS` | 空 | 多控制面地址（逗号分隔，HA failover） |
| `--controlplane-endpoints` | `OPSMESH_CONTROLPLANE_ENDPOINTS` | 空 | 服务发现入口（与 `--control-addrs` 同义，优先级更高） |
| `--lb-strategy` | `OPSMESH_LB_STRATEGY` | failover | 负载均衡策略：round-robin \| failover |
| `--discovery-backend` | `OPSMESH_DISCOVERY_BACKEND` | memory | 服务发现后端：memory \| static \| file \| etcd \| consul（etcd/consul 为 opt-in 可选后端，缺地址启动失败；非法值启动即拒） |
| `--discovery-file` | `OPSMESH_DISCOVERY_FILE` | 空 | file 后端 JSON 文件路径（`--discovery-backend=file` 必填） |
| `--discovery-etcd-endpoints` | `OPSMESH_DISCOVERY_ETCD_ENDPOINTS` | 空 | etcd v3 后端 endpoints（逗号分隔，如 `etcd:2379,etcd2:2379`；`--discovery-backend=etcd` 必填） |
| `--discovery-consul-addr` | `OPSMESH_DISCOVERY_CONSUL_ADDR` | 空 | Consul 后端地址（`host:port`，如 `consul:8500`；`--discovery-backend=consul` 必填） |
| `--discovery-consul-token` | `OPSMESH_DISCOVERY_CONSUL_TOKEN` | 空 | Consul ACL token（可选） |
| `--segment` | `OPSMESH_SEGMENT` | default | agent 所属网段（分桶键） |
| `--trust-proxy` | `OPSMESH_TRUST_PROXY` | false | 信任反向代理（取 X-Forwarded-For 首段为 clientIP） |

**服务发现后端（opt-in，2026-12-21 补齐）**：`memory`（默认）/ `static`（`--controlplane-endpoints`）/
`file`（JSON 文件）之外，新增 `etcd`（etcd v3：lease TTL 15s + KeepAlive）与 `consul`
（TTL check 15s + 后台续约）。两者均为可选后端，**默认部署不引入任何外部依赖**：

- 启用示例（agent 侧）：`--discovery-backend=etcd --discovery-etcd-endpoints=127.0.0.1:2379`
  或 `--discovery-backend=consul --discovery-consul-addr=127.0.0.1:8500`；
  本地联调可用可选 compose profile：`deploy/docker/docker-compose.discovery.yml`（需 `--profile discovery`）。
- 韧性语义：`List` 有界超时（1s）并在 RPC 失败时回退 last-known-good 快照；`Watch` 断线按
  指数退避+抖动（1s→30s）重连并在恢复后推全量快照；后端不可用不阻塞 agent 启动
  （启动 List 超时即回退 static addrs failover）。
- 空列表是合法结果（全部实例主动下线即清空），只有 RPC 失败/超时才会用 LKG 兜底。
- 切换/回滚：改 `--discovery-backend` 并重启 agent 即可；etcd/Consul 中的数据仅为注册信息，
  不承载业务数据，回滚无需迁移。

### 2.4 持久化与存储

表：持久化与存储配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--store` | `OPSMESH_STORE` | memory | 持久化后端：memory \| mysql |
| `--mysql-dsn` | `OPSMESH_MYSQL_DSN` | 空 | MySQL DSN（go-sql-driver/mysql 格式） |
| `--redis-addr` | `OPSMESH_REDIS_ADDR` | 空 | Redis 地址（缓存/会话/消息） |
| `--session-store` | `OPSMESH_SESSION_STORE` | 空 | 会话状态后端：空=进程内 \| `redis://host:port`（多副本 HA） |
| `--multi-schema` | `OPSMESH_MULTI_SCHEMA` | false | 多租户 schema 隔离（仅 mysql 生效） |
| `--schema-prefix` | `OPSMESH_SCHEMA_PREFIX` | `opsmesh_tenant_` | 多 schema 名前缀 |
| `--encryption-key` | `OPSMESH_ENCRYPTION_KEY` | 空 | kubeconfig AES-256-GCM 加密密钥（base64 编码 32 字节） |

### 2.5 安全与认证

表：安全与认证配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--require-auth` | `OPSMESH_REQUIRE_AUTH` | false | 强制鉴权（缺失 X-Tenant-ID 拒绝） |
| `--tls-cert` | `OPSMESH_TLS_CERT` | 空 | TLS 服务端证书路径（gRPC 与 Web/REST 共用） |
| `--tls-key` | `OPSMESH_TLS_KEY` | 空 | TLS 私钥路径 |
| `--http-tls` | `OPSMESH_HTTP_TLS` | auto | Web/REST 监听协议：auto=有证书即 HTTPS / on=强制 HTTPS / off=始终明文（上游反代终止 TLS）。**注意联动**：`--tls-cert/--tls-key` 是 gRPC 与 Web/REST **共用**的（见上），故「为 gRPC 配了证书」会顺带把 B/S 端口也变成 HTTPS——若此时仍有客户端/探针/反代按 `http://` 访问，会直接收到 Go 的 `400 Client sent an HTTP request to an HTTPS server`（实测：安全 E2E 栈即此现象）。上游反代终止 TLS 的部署应显式 `--http-tls=off` |
| `--client-ca` | `OPSMESH_CLIENT_CA` | 空 | mTLS 客户端 CA |
| `--tls-watch` | `OPSMESH_TLS_WATCH` | false | TLS 证书热重载（fsnotify） |
| `--jwt-secret` | `OPSMESH_JWT_SECRET` | 空 | 用户中心 JWT 签发密钥（HS256，≥32 字节） |
| `--jwt-public-key` | `OPSMESH_JWT_PUBLIC_KEY` | 空 | JWT 验签公钥（RS256，网关剥离 + 内核二次校验） |
| `--jwt-issuer` | `OPSMESH_JWT_ISSUER` | 空 | 预期 JWT issuer |
| `--provision-secret` | `OPSMESH_PROVISION_SECRET` | 空 | install token HMAC 密钥（多副本须一致） |
| `--grpc-require-signature` | `OPSMESH_GRPC_REQUIRE_SIGNATURE` | false | 强制 agent HMAC 签名 |
| `--grpc-signature-key` | `OPSMESH_GRPC_SIGNATURE_KEY` | 空 | gRPC 预共享 HMAC 密钥 |
| `--cookie-secure` | `OPSMESH_COOKIE_SECURE` | false | Cookie Secure 标志 |
| `--public-register` | `OPSMESH_PUBLIC_REGISTER` | true | 公开注册接口开关（新用户须审批） |
| `--allow-public-register` | `OPSMESH_ALLOW_PUBLIC_REGISTER` | false | 公开注册免审批 |
| `--metrics-allow-cidr` | `OPSMESH_METRICS_ALLOW_CIDR` | 空 | metrics CIDR 白名单。**生产模式（`--production`）下为空即 `/metrics` 一律 403**（fail-closed，8080 与 9091 同一准入）。**注意来源 IP 的真实性**（2026-09-25 实测）：Docker Desktop(WSL2) 端口转发把来源统一重写为网桥网关（`172.28.1.1`），故白名单必须含 `172.28.0.0/16` 才能让宿主/Prometheus 抓取；该形态下白名单**无法区分**局域网/公网来源，真实边界应靠「端口只发布到 `127.0.0.1`」+ 宿主防火墙。裸机/systemd（来源 IP 保留）与 K8s（Pod IP）下白名单才具备来源区分能力 |
| `--agent-shell-whitelist` | `OPSMESH_AGENT_SHELL_WHITELIST` | 空（未显式设置且 `--agent-shell-whitelist-default=true` 时自动填入出厂只读诊断命令集 `ls,cat,echo,date,whoami,hostname,pwd,free,df,uptime,top,ps,netstat,ss,ipconfig,systeminfo`） | agent shell 命令白名单。**P1-1 起按命令段校验**：`&&`/`||`/`|` 切段后**每段首词**都必须命中白名单，任一段不命中即整条拒绝；环境变量赋值前缀（`FOO=bar cmd`）fail-closed 拒绝；路径形式命令词仅当「标准 bin 目录内 basename 匹配」或「整条路径被显式列入」才放行。**升级注意**：旧版只校验首 token，`ls && rm -rf /` 这类「白名单命令 + 任意后续段」会整体放行（P1-1 修的正是该绕过）；升级后同样的命令会被拒，历史任务模板/脚本里带 `&& exit N`、`&& systemctl restart x` 等的命令需把**每个**后续命令词补进白名单，否则 agent 侧直接拒绝（回执 `exitCode=-1`，stderr 含 `not in shell whitelist (segment …)`）。白名单为空则完全不校验（向后兼容，不建议生产使用） |
| `--agent-file-root-whitelist` | `OPSMESH_AGENT_FILE_ROOT_WHITELIST` | 空 | agent 文件任务根目录白名单 |
| `--webhook-allow-private` | `OPSMESH_WEBHOOK_ALLOW_PRIVATE` | false | 允许内网 webhook（SSRF 防护） |
| `--provision-cidr-whitelist` | `OPSMESH_PROVISION_CIDR_WHITELIST` | 空 | autoProvision 扫描网段白名单 |
| `--device-fp-deadline` | `OPSMESH_DEVICE_FP_DEADLINE` | 空 | DeviceFP 强制非空截止时间（RFC3339） |
| `--audit-retention-days` | `OPSMESH_AUDIT_RETENTION_DAYS` | 180 | 审计日志保留天数（P1-3）。超龄行由 **leader** 周期搬入 `audit_log_archive` 后从在线表删除；`0`=永久保留。等保三级/ISO 27001 通常要求审计留存 ≥180 天，按合规要求调整。Docker 部署在 `.env` 的 `AUDIT_RETENTION_DAYS` 设置（compose 已接线）；K8s 部署在 `controlplane.env` 加 `OPSMESH_AUDIT_RETENTION_DAYS` |
| `--log-level` | `OPSMESH_LOG_LEVEL` | info | 进程日志级别：`debug`\|`info`\|`warn`\|`error`（大小写不敏感，空=info）。**非法值启动期直接失败**（不静默退回默认，否则「设了 debug 却没有 debug 日志」会变成一次现场排障）。Docker 在 `.env` 加 `LOG_LEVEL`；K8s 在 `controlplane.env`/`agent` 容器加 `OPSMESH_LOG_LEVEL`。调试完请改回 `info` 并重启（debug 日志量大且可能含敏感上下文） |
| `--debug-pprof` | `OPSMESH_DEBUG_PPROF` | false | 在 B/S 端口暴露 `/debug/pprof/*`（goroutine/heap/profile 等）。**两层门槛**：默认关闭；开启后仍受 `--metrics-allow-cidr` 准入（生产模式下该白名单为空即全拒，故必须先显式放开来源）。pprof 可读取进程内存与调用栈，仅应在排障期间开启，用完关闭并重启 |
| `--metrics-cache-ttl` | `OPSMESH_METRICS_CACHE_TTL` | 1s | `/metrics` 应用级计数的缓存窗口（P1-6）。0=关闭缓存、每次抓取实算。此前每次抓取对 store 做 4 次（8080）+1 次（9091 `SetAgents`）全量扫描；缓存只影响**计数新鲜度**，不影响告警/任务等真实数据读取 |

### 2.6 联邦配置

表：联邦配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--federation-peers` | `OPSMESH_FEDERATION_PEERS` | 空 | peer 控制面地址列表（逗号分隔） |
| `--federation-secret` | `OPSMESH_FEDERATION_SECRET` | 空 | 联邦共享 HMAC 密钥（所有 peer 须一致） |
| `--federation-port` | `OPSMESH_FEDERATION_PORT` | 0 | 联邦独立 mTLS 监听端口（>0 启用） |
| `--federation-tls-cert` | `OPSMESH_FEDERATION_TLS_CERT` | 空 | 联邦 mTLS 服务端证书 |
| `--federation-tls-key` | `OPSMESH_FEDERATION_TLS_KEY` | 空 | 联邦 mTLS 私钥 |
| `--federation-ca` | `OPSMESH_FEDERATION_CA` | 空 | 联邦 mTLS 对端 CA |

### 2.7 任务调度与运行时

表：任务调度与运行时配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--task-lease-sec` | `OPSMESH_TASK_LEASE_SEC` | 300 | 任务租约秒（超期重调度） |
| `--task-max-retries` | `OPSMESH_TASK_MAX_RETRIES` | 3 | 任务重试上限 |
| `--task-timeout` | `OPSMESH_TASK_TIMEOUT` | 120s | agent 单任务执行超时 |
| `--shutdown-timeout` | `OPSMESH_SHUTDOWN_TIMEOUT` | 15s | SIGTERM 优雅退出窗口 |
| `--leader-ttl-sec` | `OPSMESH_LEADER_TTL_SEC` | 15 | 选主租约秒 |
| `--leader-tick-sec` | `OPSMESH_LEADER_TICK_SEC` | 5 | 选主续租周期 |
| `--archive-age-min` | `OPSMESH_ARCHIVE_AGE_MIN` | 1440 | 离线归档阈值（分钟，<=0 关闭） |
| `--worker-concurrency` | `OPSMESH_WORKER_CONCURRENCY` | 4 | agent worker 池并发度 |
| `--max-procs` | `OPSMESH_MAX_PROCS` | 256 | agent RLIMIT_NPROC |
| `--max-files` | `OPSMESH_MAX_FILES` | 4096 | agent RLIMIT_NOFILE |
| `--max-memory-mb` | `OPSMESH_MAX_MEMORY_MB` | 0 | agent RLIMIT_AS（MB，0=不限） |
| `--data-dir` | `OPSMESH_DATA_DIR` | `./data` | agent 身份文件目录 |

### 2.8 监控告警与通知

表：监控告警与通知配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--alert-webhook-url` | `OPSMESH_ALERT_WEBHOOK_URL` | 空 | 告警 Webhook URL |
| `--alert-notifier-type` | `OPSMESH_ALERT_NOTIFIER_TYPE` | generic | 通知类型：generic/feishu/dingtalk |
| `--alert-email-host` | `OPSMESH_ALERT_EMAIL_HOST` | 空 | SMTP 主机 |
| `--alert-email-port` | `OPSMESH_ALERT_EMAIL_PORT` | 25 | SMTP 端口 |
| `--alert-email-user` | `OPSMESH_ALERT_EMAIL_USER` | 空 | SMTP 用户名 |
| `--alert-email-pass` | `OPSMESH_ALERT_EMAIL_PASS` | 空 | SMTP 密码 |
| `--alert-email-from` | `OPSMESH_ALERT_EMAIL_FROM` | 空 | 发件人 |
| `--alert-email-to` | `OPSMESH_ALERT_EMAIL_TO` | 空 | 收件人列表（逗号分隔） |
| `--notify-channels-config` | `OPSMESH_NOTIFY_CHANNELS_CONFIG` | 空 | 多渠道 JSON 配置文件路径 |
| `--notify-dedup-ttl-min` | `OPSMESH_NOTIFY_DEDUP_TTL_MIN` | 5 | 通知去重 TTL（分钟，0=关闭） |
| `--notify-retry-max-attempts` | `OPSMESH_NOTIFY_RETRY_MAX_ATTEMPTS` | 3 | 通知重试次数 |
| `--notify-retry-interval` | `OPSMESH_NOTIFY_RETRY_INTERVAL` | 5s | 通知重试基础间隔 |
| `--notify-retry-backoff` | `OPSMESH_NOTIFY_RETRY_BACKOFF` | 2.0 | 通知重试退避系数 |
| `--inhibit-rules-file` | `OPSMESH_INHIBIT_RULES_FILE` | 空 | 告警抑制规则 JSON 文件 |
| `--anomaly-detection` | `OPSMESH_ANOMALY_DETECTION` | false | 启用异常检测 |
| `--anomaly-window-size` | `OPSMESH_ANOMALY_WINDOW_SIZE` | 100 | 异常检测基线窗口 |
| `--anomaly-threshold` | `OPSMESH_ANOMALY_THRESHOLD` | 3.0 | 异常检测 Z-Score 阈值 |

### 2.9 日志、追踪与熔断

表：日志、追踪与熔断配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--log-backend` | `OPSMESH_LOG_BACKEND` | memory | 日志后端：memory \| sql \| loki \| es |
| `--log-store` | `OPSMESH_LOG_STORE` | memory | `--log-backend` 别名 |
| `--loki-endpoint` | `OPSMESH_LOKI_ENDPOINT` | 空 | Loki API endpoint |
| `--es-endpoint` | `OPSMESH_ES_ENDPOINT` | 空 | Elasticsearch endpoint |
| `--es-index` | `OPSMESH_ES_INDEX` | `opsmesh-logs` | ES 索引名 |
| `--log-push-enabled` | `OPSMESH_LOG_PUSH_ENABLED` | false | 启用 agent 日志采集推送 |
| `--log-push-files` | `OPSMESH_LOG_PUSH_FILES` | 空 | 日志采集文件列表（逗号分隔） |
| `--log-push-pattern` | `OPSMESH_LOG_PUSH_PATTERN` | 空 | 日志采集正则过滤 |
| `--log-push-endpoint` | `OPSMESH_LOG_PUSH_ENDPOINT` | 空 | 日志推送目标 |
| `--log-push-backend` | `OPSMESH_LOG_PUSH_BACKEND` | loki | 日志推送后端：loki \| es |
| `--otel-endpoint` | `OPSMESH_OTEL_ENDPOINT` | 空 | OTLP gRPC 导出地址 |
| `--otel-service-name` | `OPSMESH_OTEL_SERVICE_NAME` | 空 | OTel 服务名 |
| `--otel-stdout` | `OPSMESH_OTEL_STDOUT` | false | OTel 导出 stderr（调试） |
| `--cb-failure-threshold` | `OPSMESH_CB_FAILURE_THRESHOLD` | 5 | 熔断失败阈值（0=禁用） |
| `--cb-recovery-timeout` | `OPSMESH_CB_RECOVERY_TIMEOUT` | 30s | 熔断恢复等待 |
| `--cb-half-open-max-calls` | `OPSMESH_CB_HALF_OPEN_MAX_CALLS` | 1 | 半开状态最大探测调用数 |
| `--cb-rate-limit-per-sec` | `OPSMESH_CB_RATE_LIMIT_PER_SEC` | 0（生产 200） | API 限流阈值（req/s/IP）。**生产模式未显式设置时默认 200**；显式 0=关闭（启动打印告警）。跟踪的 IP 桶有上限（5 万，满了先清空闲桶、仍满则放行不建桶），内存有界 |

### 2.10 自动纳管与配额

表：自动纳管与配额配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--discover` | `OPSMESH_DISCOVER` | false | 开启真实网段发现 |
| `--segment-cidr` | `OPSMESH_SEGMENT_CIDR` | 空 | 待扫描网段（如 10.30.0.0/24） |
| `--auto-provision` | `OPSMESH_AUTO_PROVISION` | false | 自动纳管（需 `--provision-ssh-key`） |
| `--provision-ssh-user` | `OPSMESH_PROVISION_SSH_USER` | root | SSH 用户 |
| `--provision-ssh-key` | `OPSMESH_PROVISION_SSH_KEY` | 空 | SSH 私钥路径 |
| `--provision-ssh-key-pass` | `OPSMESH_PROVISION_SSH_KEY_PASS` | 空 | SSH 密钥密码 |
| `--provision-ssh-known-hosts` | `OPSMESH_PROVISION_SSH_KNOWN_HOSTS` | 空 | SSH KnownHosts 文件（生产必填） |
| `--install-token` | `OPSMESH_INSTALL_TOKEN` | 空 | agent bootstrap 一次性 token |
| `--quota-enabled` | `OPSMESH_QUOTA_ENABLED` | false | 启用租户资源配额检查 |
| `--quota-max-devices` | `OPSMESH_QUOTA_MAX_DEVICES` | 0 | 默认最大设备数（0=不限） |
| `--quota-max-tasks` | `OPSMESH_QUOTA_MAX_TASKS` | 0 | 默认最大任务数 |
| `--quota-max-alerts` | `OPSMESH_QUOTA_MAX_ALERTS` | 0 | 默认最大告警数 |

> **SSH 主机密钥校验（K8s 集群部署/节点远程执行，`internal/platform/ssh` 连接池，2026-12-22 默认加固）**：
> 环境变量 `OPSMESH_SSH_KNOWN_HOSTS` 未设置时——若 `~/.ssh/known_hosts` 存在则**自动启用严格校验**（防 MITM）；
> 不存在则退回不校验（`InsecureIgnoreHostKey`）并打一次 WARN（兼容既有部署）。
> `OPSMESH_SSH_KNOWN_HOSTS=<文件路径>` 指定 known_hosts 文件；`OPSMESH_SSH_KNOWN_HOSTS=insecure` 显式关闭校验（逃生门）。
> 预置主机键：`ssh-keyscan -p 22 <node-host> >> ~/.ssh/known_hosts`（非默认端口写成 `[host]:port`）。

### 2.11 事件总线与密钥外置

表：事件总线与密钥外置配置说明表

| Flag | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `--event-bus` | `OPSMESH_EVENT_BUS` | noop | 事件总线：noop \| log \| kafka |
| `--kafka-brokers` | `OPSMESH_KAFKA_BROKERS` | 空 | Kafka brokers |
| `--kafka-topic` | `OPSMESH_KAFKA_TOPIC` | 空 | Kafka topic |
| `--secret-provider` | `OPSMESH_SECRET_PROVIDER` | 空 | 密钥来源：env \| file \| vault \| chain:env,file |
| `--secret-file` | `OPSMESH_SECRET_FILE` | 空 | JSON 密钥文件路径 |
| `--vault-addr` | `OPSMESH_VAULT_ADDR` | 空 | Vault API 地址 |
| `--vault-token` | `OPSMESH_VAULT_TOKEN` | 空 | Vault 访问令牌 |
| `--vault-mount` | `OPSMESH_VAULT_MOUNT` | secret | Vault KV v2 挂载路径 |

### 2.12 启动校验（Validate）

`config.Validate()` 在启动期对以下情况 fail-fast（拒绝启动）：

- `--mode` 非 `controlplane` / `agent`
- 端口超出 1-65535
- `--store=mysql` 但 `--mysql-dsn` 为空
- `--store=memory` 且 `--replicas>1`（多副本分裂）
- `--discover=true` 但 `--segment-cidr` 缺失或非法
- **生产模式** `--production=true` 但 `--tls-cert` 为空（明文通信不满足等保三级）
- **生产模式** 配了 `--tls-cert` 但 `--tls-key` 为空（TLS 无法启用，gRPC/Web 会静默退回明文）
- `--http-tls=on` 但 `--tls-cert`/`--tls-key` 未配齐
- `--http-tls` 取值非 auto/on/off
- **生产模式** `--jwt-secret` 为空或长度 <32 字节
- **生产模式** `--encryption-key` 为空（kubeconfig 明文存储）
- `--log-backend=loki` 但 `--loki-endpoint` 为空
- `--log-backend=es` 但 `--es-endpoint` / `--es-index` 为空
- `--multi-schema=true` 但 `--store!=mysql`
- `--federation-peers` 非空但 `--federation-secret` 为空
- `--federation-port>0` 但联邦 TLS 证书缺失
- `--session-store` 非 `redis://host:port` 格式
- `--inhibit-rules-file` 文件不存在
- `--log-push-enabled=true` 但 files/endpoint 缺失或 backend 非法

---

## 第3章 日常运维

### 3.1 启停服务

#### 3.1.1 Docker Compose

命令示例：Docker Compose 启停

```bash
docker compose up -d            # 启动
docker compose stop             # 停止（保留容器）
docker compose down             # 停止并删除容器（保留卷）
docker compose down -v          # 停止并删除容器与卷
docker compose restart controlplane   # 重启单个服务
```

#### 3.1.2 Helm / Kubernetes

命令示例：K8s 启停

```bash
# 启动（已 install 则无需重复）
helm install opsmesh ./deploy/helm/opsmesh -n opsmesh

# 优雅缩容到 0（停止控制面，保留数据）
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=0

# 恢复
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=3

# 滚动重启
kubectl rollout restart deploy/opsmesh-controlplane -n opsmesh
kubectl rollout restart daemonset/opsmesh-agent -n opsmesh

# 卸载（保留 PVC 数据）
helm uninstall opsmesh -n opsmesh
```

#### 3.1.3 systemd

命令示例：systemd 启停

```bash
systemctl start opsmesh-controlplane
systemctl stop opsmesh-controlplane
systemctl restart opsmesh-controlplane
systemctl status opsmesh-controlplane

# agent 同理
systemctl start opsmesh-agent
systemctl status opsmesh-agent
```

#### 3.1.4 优雅退出

控制面收到 SIGTERM 后将在 `--shutdown-timeout`（默认 15s）窗口内完成：

1. 停止接收新请求
2. 等待在飞任务租约过期或被回收
3. 释放 leader 身份（若为 leader）
4. 关闭 MySQL/Redis 连接
5. 退出进程

> **注意**：K8s 滚动更新默认 `terminationGracePeriodSeconds=30s`，须保证 > `--shutdown-timeout`。

### 3.2 健康检查

#### 3.2.1 健康端点

| 端点 | 用途 | 期望响应 |
|---|---|---|
| `GET /healthz` | 存活/就绪探针 | `ok`（200） |
| `GET /metrics` | Prometheus 采集 | Prometheus 文本格式 |
| `GET /` | 仪表盘 | HTML |

#### 3.2.2 健康检查命令

命令示例：健康检查

```bash
# 控制面健康
curl -fsS http://<cp>:8080/healthz

# distroless 镜像无 curl，用内置 --health 子命令
docker exec opsmesh-cp /usr/local/bin/opsmesh --health

# K8s 探针状态
kubectl describe pod -n opsmesh -l app.kubernetes.io/component=controlplane | grep -A5 "Liveness\|Readiness"

# Agent 在线数
curl -s http://<cp>:9091/metrics | grep opsmesh_agents_total
```

### 3.3 日志查看

#### 3.3.1 实时日志

命令示例：实时日志查看

```bash
# Docker Compose
docker compose logs -f controlplane
docker compose logs -f agent

# K8s
kubectl logs -f -n opsmesh deploy/opsmesh-controlplane
kubectl logs -f -n opsmesh -l app.kubernetes.io/component=agent --tail=100

# systemd
journalctl -u opsmesh-controlplane -f
journalctl -u opsmesh-agent -f --since "10 min ago"
```

#### 3.3.2 历史日志检索

```bash
# K8s 历史 Pod 日志（需在 Pod 删除前抓取）
kubectl logs -n opsmesh --previous <pod-name>

# Loki / ES 后端检索（需 --log-backend=loki/es）
# Loki LogQL
logcli query --addr=http://loki:3100 '{service="opsmesh-controlplane"} |= "ERROR"'

# Elasticsearch KQL
curl -s http://es:9200/opsmesh-logs/_search?q=level:ERROR | jq .
```

### 3.4 用户与租户管理

#### 3.4.0 初始 admin 口令与找回

非 demo 模式下，内置 admin 的公开弱口令 `admin123` 会在**首次启动时被替换**，替换后的口令必须由部署通道交付给运维——控制面不会把它写进日志（防日志采集留存）。交付通道二选一：

| 通道 | 配置 | 适用 |
|---|---|---|
| 显式注入（推荐） | `OPSMESH_ADMIN_PASSWORD`（须≥8 位含大小写与数字）；Helm 用 `controlplane.adminPassword` | 生产：由 Secret 注入，不落明文 |
| 落盘读取 | `--admin-password-file=/path`（权限 0600，仅轮换时写入） | 不便用 Secret 的裸金属/VM 部署 |

**首次安装后取口令：**

```bash
# Helm：随机生成并写入 Secret（upgrade 复用，不轮换）
kubectl get secret <release>-secret -o jsonpath='{.data.admin-password}' | base64 -d; echo

# docker-compose（deploy/docker/scripts/deploy.sh 生成的 .env）
grep '^ADMIN_PASSWORD=' deploy/docker/.env

# systemd / 裸金属：见 /etc/opsmesh/opsmesh-controlplane.env 的 OPSMESH_ADMIN_PASSWORD
```

首次登录会强制改密（响应 `mustChangePassword=true`，改密前不签发正式 token）。

> **这个标记只打一次，不随重启复活**：启动时的预置账号 seed 只在"该账号的口令哈希**仍是预置弱口令**"时才补标记。
> 也就是说——全新装与"从旧版本升上来、admin 还在用 `admin123`"两种情况会被要求改密；
> 已经改过口令的账号在任何一次重启 / 升级 / pod 重建后**都不会**再被要求改第二次
> （0.9.2 之前的实现是无条件重设，导致每次重启都强制改密，见 `docs/commercial-readiness-review-2026-09-25.md` §19.8）。
> 与它同类的启动期改写还有 `--admin-password-force-reset`：那个是**故意**每次重启覆盖口令，用完必须改回 false。

**口令遗失后的找回：** 用 `--admin-password-force-reset=true` + 重新指定的 `--admin-password` 启动一次，即可覆盖库内口令；恢复后请把开关改回 false（否则每次重启都会把口令重置为该值，覆盖界面上的改密）。

```bash
# Helm 示例（恢复后记得 --set controlplane.adminPasswordForceReset=false）
helm upgrade <release> ./deploy/helm/opsmesh \
  --set controlplane.adminPasswordForceReset=true \
  --set controlplane.adminPassword="$(openssl rand -base64 24)"
```

**预置账号 operator/viewer：** 二者随源码公开弱口令（`operator123`/`viewer123`），非 demo 模式下启动时会被替换为随机不可知口令（账号保留但不可登录）。需要 operator/viewer 角色时，用 admin 登录后在「用户管理」中删除预置账号并重建（或另建新账号）。

#### 3.4.1 用户管理

通过控制面 REST API 或仪表盘「用户管理」页操作。所有请求须携带 `X-Tenant-ID` 头（开启 `--require-auth` 后强制）。

命令示例：用户管理 API

```bash
CP=http://controlplane:8080
TENANT=default
AUTH="Authorization: Bearer <admin-token>"

# 创建用户（管理员）
curl -X POST "$CP/api/v1/users" -H "$AUTH" -H "X-Tenant-ID: $TENANT" \
  -H "Content-Type: application/json" \
  -d '{"username":"alice","password":"<strong-pass>","roles":["operator"]}'

# 列出用户
curl "$CP/api/v1/users" -H "$AUTH" -H "X-Tenant-ID: $TENANT"

# 审批 pending 用户（公开注册场景）
curl -X POST "$CP/api/v1/users/alice/approve" -H "$AUTH" -H "X-Tenant-ID: $TENANT"

# 禁用用户
curl -X PATCH "$CP/api/v1/users/alice" -H "$AUTH" -H "X-Tenant-ID: $TENANT" \
  -H "Content-Type: application/json" -d '{"status":"disabled"}'
```

#### 3.4.2 租户管理

- 多租户 schema 隔离：开启 `--multi-schema=true --schema-prefix=opsmesh_tenant_`，每租户路由到独立 MySQL schema `opsmesh_tenant_<tenant-id>`
- 创建租户：通过 `POST /api/v1/tenants` 创建，首次访问自动建表（幂等）
- 跨租户查询：须走联邦或上层聚合，单库不跨 schema

命令示例：租户管理 API

```bash
# 创建租户
curl -X POST "$CP/api/v1/tenants" -H "$AUTH" -H "Content-Type: application/json" \
  -d '{"tenant_id":"t1","name":"业务线A"}'

# 查询租户列表
curl "$CP/api/v1/tenants" -H "$AUTH"
```

#### 3.4.3 配额调整

开启 `--quota-enabled=true` 后，设备/任务/告警创建前会校验是否超额。

命令示例：配额调整

```bash
# 设置租户配额
curl -X PUT "$CP/api/v1/tenants/t1/quota" -H "$AUTH" -H "X-Tenant-ID: t1" \
  -H "Content-Type: application/json" \
  -d '{"max_devices":200,"max_tasks":1000,"max_alerts":100}'

# 查询当前用量
curl "$CP/api/v1/tenants/t1/quota" -H "$AUTH" -H "X-Tenant-ID: t1"
```

### 3.5 设备纳管

#### 3.5.1 自动纳管（推荐）

通过 `--discover --segment-cidr=10.30.0.0/24 --auto-provision --provision-ssh-key=/path/to/key` 开启：

1. 控制面扫描 `--segment-cidr` 网段存活主机
2. 自动登记候选设备
3. 通过 SSH 推送 bootstrap 命令安装 agent
4. agent 注册回控制面，完成纳管闭环

命令示例：手动触发纳管

```bash
# 触发网段扫描
curl -X POST "$CP/api/v1/provision/scan" -H "$AUTH" -H "X-Tenant-ID: $TENANT" \
  -H "Content-Type: application/json" \
  -d '{"cidr":"10.30.0.0/24","segment":"seg-a"}'

# 查询候选设备
curl "$CP/api/v1/devices?status=candidate" -H "$AUTH" -H "X-Tenant-ID: $TENANT"
```

#### 3.5.2 手动纳管（bootstrap）

命令示例：手动 bootstrap 安装 agent

```bash
# 从控制面获取 bootstrap 脚本（含一次性 install token）
curl -fsS http://<cp>:8080/install.sh | bash

# 或直接下载 agent 二进制
curl -fsS http://<cp>:8080/bin/opsmesh-agent -o /usr/local/bin/opsmesh-agent
chmod +x /usr/local/bin/opsmesh-agent

# 启动 agent
opsmesh-agent --mode=agent \
  --control-addr=http://<cp>:8080 \
  --segment=seg-a \
  --install-token=<token>
```

#### 3.5.3 设备退役

```bash
# 手动退役
curl -X DELETE "$CP/api/v1/devices/<device-id>" -H "$AUTH" -H "X-Tenant-ID: $TENANT"

# 自动归档：agent 最后心跳早于 --archive-age-min 的设备自动 retired
# 默认 1440 分钟（24 小时），<=0 关闭自动归档
```

### 3.6 Agent 升级

#### 3.6.1 K8s DaemonSet 滚动升级

```bash
# 修改 agent image tag 后
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set agent.image.tag=<new-tag> \
  -f deploy/helm/opsmesh/values-production.yaml

# 或直接 rollout
kubectl set image daemonset/opsmesh-agent \
  agent=ghcr.io/levango7/opsmesh-agent:<new-tag> -n opsmesh

# 观察滚动状态
kubectl rollout status daemonset/opsmesh-agent -n opsmesh
```

#### 3.6.2 裸金属 agent 升级

命令示例：裸金属 agent 升级

```bash
# 1) 拉取新二进制
curl -fsS http://<cp>:8080/bin/opsmesh-agent -o /usr/local/bin/opsmesh-agent.new
chmod +x /usr/local/bin/opsmesh-agent.new

# 2) 原子替换
mv /usr/local/bin/opsmesh-agent.new /usr/local/bin/opsmesh-agent

# 3) 重启 agent
systemctl restart opsmesh-agent
```

#### 3.6.3 批量操作

通过控制面下发任务到一组 agent：

命令示例：批量下发任务

```bash
# 批量下发 shell 任务到指定 segment
curl -X POST "$CP/api/v1/tasks" -H "$AUTH" -H "X-Tenant-ID: $TENANT" \
  -H "Content-Type: application/json" \
  -d '{
    "type":"shell",
    "command":"uname -a",
    "target":{"segment":"seg-a"},
    "timeout":60
  }'

# 查询任务结果
curl "$CP/api/v1/tasks/<task-id>/result" -H "$AUTH" -H "X-Tenant-ID: $TENANT"
```

---

## 第4章 监控告警

### 4.1 Prometheus Metrics

控制面在 `--metrics-port`（默认 9091）暴露 `/metrics`。**Web 端口（8080）的 `/metrics` 与 9091 输出同一份内容**
（2026-09-26 起共用同一渲染路径，见 `internal/controlplane/metrics_endpoint.go` 的 `writeMetricsBody`；
8080 那份仍受 `--metrics-allow-cidr` 准入约束）。抓取一律指向 9091。

表：关键 Prometheus 指标说明表

| 指标 | 类型 | 说明 |
|---|---|---|
| `opsmesh_agents_total` | gauge | 已注册 agent 数（快照） |
| `opsmesh_tasks_total{status}` | counter | 按状态累加的任务事件数（done/failed/…）。**是累计值不是当前存量**；当前待执行量看 `opsmesh_task_queue_depth` |
| `opsmesh_task_queue_depth` | gauge | 待执行队列深度 |
| `opsmesh_devices_total` | gauge | 已纳管设备总数 |
| `opsmesh_device_status{status}` | gauge | 设备数按连接状态细分（`online`/`offline`；`discovered`/`provisioning` 不计入任一侧，故两值之和可能小于 devices_total）。DeviceOffline 告警的口径 |
| `opsmesh_alerts_active` | gauge | 活跃告警数 |
| `opsmesh_tickets_open` | gauge | 未关闭工单数 |
| `opsmesh_http_requests_total{method,path,status}` | counter | HTTP 请求数（路径已归一，基数上限见下） |
| `opsmesh_http_request_duration_seconds_bucket` | histogram | HTTP 请求耗时的桶（`histogram_quantile` 要用这个名字） |
| `opsmesh_http_request_duration_seconds_sum` / `opsmesh_http_request_duration_seconds_count` | counter | 耗时总和与观测次数（算平均耗时用这两个） |
| `opsmesh_http_metrics_series` | gauge | 当前 HTTP 指标时序数（基数上限 2000，达到后新路径折叠为 `path=":other"`） |
| `opsmesh_http_metrics_series_dropped_total` | counter | 因基数超限被折叠的请求数（持续增长=端点正被扫描） |
| `opsmesh_audit_chain_supported` | gauge | 审计链校验是否被后端支持（P1-3；SQL 后端=1、内存后端=0，非 leader 副本恒 0）。**注意**：从旧版本升级上来、带"链建立之前写入的遗留行"的 SQL 库仍然是 1——遗留行数由 `/api/v1/audit/verify` 的 `legacyRows` 单独报告，不影响本指标（实测见报告 §19.8）。两个链指标在**启动后最多 60s** 才是真值（leader 维护循环每分钟一次），开机首分钟看到 0 属正常，出厂告警的 `for: 5m` 正是为此 |
| `opsmesh_audit_chain_ok` | gauge | 最近一次链校验结论（1=自洽，0=发现不一致/尚未校验） |
| `opsmesh_audit_chain_checked_rows` | gauge | 最近一次校验覆盖的行数 |
| `opsmesh_audit_chain_checks_total` | counter | 链自检执行次数（leader 周期执行；长期不增长=维护循环停摆） |
| `opsmesh_agent_signature_verifications_total{alg,result}` | counter | agent 验签次数（P1-2；`result="rejected"` 持续增长=密钥错或被伪造） |
| `opsmesh_agent_signing_key_source_total{source}` | counter | 验签所用密钥来源（`per_agent`/`fleet`；fleet 增长=仍在用全舰队共享密钥） |
| `process_cpu_seconds_total` | counter | 本进程累计 CPU 秒（user+system）。**只在 Linux 输出**（读 `/proc/self/stat`）；其它平台该序列**不出现**——刻意不输假的 0 |
| `process_resident_memory_bytes` | gauge | 进程驻留内存**近似值**（用 heap_inuse 近似，不是真 RSS） |
| `process_virtual_memory_bytes` | gauge | 进程虚拟内存近似值（用 MemStats.Sys 近似） |
| `process_start_time_seconds` / `process_pid` | gauge | 进程基础读数 |
| `go_goroutines` / `go_memstats_*` / `go_gc_duration_seconds_*` | gauge/summary | Go 运行时指标 |

> **两套命名并存（接监控前必读）**：控制面（`internal/metrics`）导出上表这些 `opsmesh_` 前缀名；
> 微服务（`pkg/metrics`）导出**无前缀**的
> `http_requests_total` 等。**覆盖情况（2026-09-29 复核）**：现存 12 个服务全部已注册 `/metrics`
> ——device / task / alert / auth / autoscaler / config / gpu / incident / log / portal /
> runbook / aio；`tf-provider` 是插件无 HTTP 面。（bot / deploy / plugin / workflow / grafana-bridge
> 五服务已于 2026-09-29 删除，其中 grafana-bridge 原为唯一刻意不暴露者。）
> 抓取侧：**出厂 compose 栈里的 12 个微服务全部有 `prometheus.yml` 抓取任务**（2026-10-02 补齐
> incident/runbook/autoscaler——三域在 v0.10.0 已进栈，但抓取配置落后了两个版本，结果是这三个服务
> 的指标从不进入 Prometheus，任何引用它们的告警恒为 no data）。K8s 路径走 chart 的 ServiceMonitor
> （`values.services.<name>.metrics: true`，且需 `services.<name>.enabled=true`）。
> 两类 job 都被抓取，所以按概念写的规则与面板必须同时覆盖两种名字——
> 出厂规则与总览面板已用 `{__name__=~"opsmesh_http_requests_total|http_requests_total"}` 表达并集。
> 彻底统一命名属破坏性变更（客户已有面板/告警按现名写死），已记入商用就绪报告 §23 待办。

> **本表受测试约束**：`internal/controlplane/metrics_contract_test.go` 的
> `TestDocumentedMetricsAreExported` 会解析本表第一列的指标名，逐个要求在真实渲染的 `/metrics`
> 里可见。写这条门禁的当口它就抓到了事：此前表里列有 `opsmesh_alerts_total{severity}`、
> `opsmesh_grpc_request_total`、`opsmesh_leader_elections_total` 三条**代码里从未实现**的指标，
> 而照着文档接告警的人只会拿到永久空序列——文档一侧此前没有任何机制能发现这件事。

#### 4.1.1 微服务侧业务序列（`pkg/metrics`，无 `opsmesh_` 前缀）

12 个微服务的 `/metrics` 注册在**各自 HTTP 端口**（没有独立 metrics 端口），由 `pkg/metrics` 渲染。
两套家族名按语义分工，**接告警前先认清选哪个**：

- `business_metrics_total{name="…", …}` — **counter**（`AddBusinessMetric`，进程启动以来累计）→ 用 `rate()/increase()`
- `business_metrics{name="…", …}` — **gauge**（`SetBusinessMetric`，当前值）→ 直接比较大小

给 counter 配 `increase()` 却选中 gauge 家族**不会报错**，只会得到一条恒为 no data 的规则，
所以出厂规则与面板里出现的每个 `name` 值都由 `internal/controlplane/metrics_contract_msvc_test.go`
对账到 `services/**` 里真实的 `Add/SetBusinessMetric` 调用，并核对**所属服务是否在抓取面内**。

| 指标 | 类型 | 产出服务 | 说明 |
|---|---|---|---|
| `business_metrics_total{name="task_claims"}` | counter | task-svc | agent 领取任务成功次数 |
| `business_metrics_total{name="task_claim_failures"}` | counter | task-svc | 领取失败次数（占比进告警口径） |
| `business_metrics_total{name="task_reports"}` | counter | task-svc | 结果回报成功次数 |
| `business_metrics_total{name="task_report_failures"}` | counter | task-svc | 回报落库失败次数（失败=控制面看到的任务状态是陈旧的） |
| `business_metrics_total{name="task_scheduled_fired"}` | counter | task-svc | 定时任务到点派发次数（调度循环每轮就地计数） |
| `business_metrics_total{name="task_scheduled_fire_failures"}` | counter | task-svc | 派发写 `last_fired_at` 失败次数——失败即"本分钟到底触发过没有"失去事实来源 |
| `business_metrics_total{name="task_reclaimed"}` | counter | task-svc | 超期 running 任务回收次数 |
| `business_metrics_total{name="task_reclaim_failures"}` | counter | task-svc | 回收失败次数——失败即任务永久显示"执行中" |
| `business_metrics_total{name="task_dead_lettered", tenant_id}` | counter | task-svc | **进入死信**的次数：重试耗尽后任务永久不再下发。只在状态翻转那一刻计数（同一任务重复回报不会累加）|
| `business_metrics{name="gpu_queue_depth"}` | gauge | gpu-svc | 调度队列 pending 深度（读 `/api/v1/gpu/schedule/queue` 时更新）。注意 `deploy/k8s/hpa/gpu-svc-hpa.yaml` **没有**用它做 HPA 目标：按该指标扩容还需 prometheus-adapter 配映射，此前那份 HPA 引用的指标名根本无人产出，属假自动扩缩容 |
| `business_metrics_total{name="alert_external_notify_failures", action}` | counter | alert-svc | 告警 ack/resolve **已落库但外部通道未送达**（`action=ack\|resolve`）。这是 critical 级信号：接口返回成功、运维以为 on-call 被呼叫。两条序列在 PagerDuty 启用时**启动即登记为 0**——不是摆设：`increase()` 取的是窗口内样本之差，序列若到第一次失败才创建，第一个样本就已经是 1，没有 0 可比 ⇒ 增量算成 0 ⇒ 出厂规则漏掉第一次失败（2026-10-04 实测：resolve 单次失败 increase=0） |
| `business_metrics_total{name="alert_notifications", tenant_id}` / `business_metrics_total{name="alert_notification_failures", tenant_id}` | counter | alert-svc | 规则事件 → 通知器的成功/失败（经熔断器；失败占比高说明下游通道故障） |
| `business_metrics_total{name="log_memory_dropped"}` | counter | log-svc | 内存后端环形缓冲被淘汰的条数。`LOG_SVC_BACKEND` 默认 `loki`，且后端初始化失败是 `Fatalf` 不静默回落 ⇒ **该序列增长本身就说明实例在用内存后端** |
| `business_metrics_total{name="device_heartbeats"}` / `business_metrics_total{name="device_heartbeat_failures"}` | counter | device-svc | 设备心跳成功/失败（失败常见成因：设备未纳管 → `ErrDeviceNotFound`） |
| `business_metrics_total{name="agent_heartbeats"}` / `business_metrics_total{name="agent_heartbeat_failures"}` | counter | device-svc | agent 心跳成功/失败 |
| `business_metrics_total{name="auto_provision_loop_success"}` / `business_metrics_total{name="auto_provision_loop_failures"}` | counter | device-svc | 自动纳管循环（D3）成功/失败轮次，带 `cidr` 标签；失败侧另有 `backoff` 标签显示当前退避间隔。**仅 `--auto-provision` 开启时产生** |
| `business_metrics{name="device_total"}` / `business_metrics{name="device_online"}` / `business_metrics{name="device_offline"}` | gauge | device-svc | device-svc 自己的设备计数，与控制面 `opsmesh_devices_total`/`opsmesh_device_status` 并存，缓存时点不同会短暂不一致 |
| `business_metrics{name="provision_success_rate"}` | gauge | device-svc | 最近一次纳管的成功率 |
| `business_metrics{name="autoscaler_decision_history_entries"}` | gauge | autoscaler-svc | 决策历史缓冲占用；上限 500（`maxDecisionHistory`），到达即从头丢弃最旧记录 |
| `service_info{service}` | gauge | 全部 12 个 | 恒为 1，标签是 `metrics.Init()` 传入的服务名——用来区分同名序列的来源 |
| `http_requests_total{method,path,status}` | counter | 全部 12 个 | HTTP 请求数（路径已归一） |
| `http_request_duration_seconds_bucket` / `http_request_duration_seconds_sum` / `http_request_duration_seconds_count` | histogram | 全部 12 个 | 耗时分布（`histogram_quantile` 用 `_bucket`） |
| `active_connections` | gauge | 全部 12 个 | 处理中的请求数（由 `HTTPMiddleware` ±1 维护） |
| `http_metrics_series` / `business_metrics_series` | gauge | 全部 12 个 | 当前已分配的时序数（上限各 2000） |
| `http_metrics_series_dropped_total` / `business_metrics_series_dropped_total` | counter | 全部 12 个 | 因超限被折叠到 `:other` 的写入数。**持续增长=有调用方在打未注册路由**，此时按路径/按标签的面板已失去分辨率 |

> 这些名字不写进 §4.1 那张表：`TestDocumentedMetricsAreExported` 只解析控制面 §4.1 一节，
> 而控制面的 exposition 里没有微服务家族。本节由同目录的
> `TestDocumentedMicroserviceMetricsAreScraped` 约束：每个 `name` 值必须真的被某个服务产出，
> 且该服务在 `deploy/monitoring/prometheus.yml` 里有抓取任务。

### 4.2 ServiceMonitor 配置

Helm Chart 内置 `deploy/helm/opsmesh/templates/servicemonitor.yaml`，开启方式：

```yaml
observability:
  serviceMonitor:
    enabled: true
    interval: 30s
    scrapeTimeout: 10s
```

或通过 `podAnnotations` 兼容非 Prometheus Operator 集群：

```yaml
podAnnotations:
  prometheus.io/scrape: "true"
  prometheus.io/port: "9091"
```

### 4.3 内置告警规则

出厂规则有**两份装载副本**，覆盖两条交付路径：

| 路径 | 文件 | 加载方式 |
|---|---|---|
| Docker Compose | `deploy/monitoring/prometheus-alerts.yml` | 挂进容器 `/etc/prometheus/alerts.yml`，由 `prometheus.yml` 的 `rule_files` 加载 |
| Kubernetes | `deploy/helm/opsmesh/templates/prometheusrule.yaml` | `observability.prometheusRule.enabled=true` 时渲染成 `PrometheusRule` CR，由 Prometheus Operator 加载 |

```yaml
observability:
  prometheusRule:
    enabled: true
```

两份副本各有一批**路径独有**的规则（compose 侧的 `MySQLDown`/`RedisDown` 依赖 blackbox exporter
的 `job` 名，K8s 侧的 `OpsMeshAgentsOffline` 依赖 DaemonSet 部署形态），这部分不对称是刻意的。
但 **`opsmesh_microservice_business_alerts` 这一组必须逐条一致**（10 条）：由
`TestBusinessRuleMirrorBetweenComposeAndChart` 比对 alert 名 / `expr` / `for` / `severity`，
漏一侧或改了一侧的语义都会判红——K8s 客户不该"看起来配了告警、实际少几条"。

控制面规则（`opsmesh_*`）：

| 告警名 | 表达式 | 触发条件 | 严重级别 |
|---|---|---|---|
| `OpsMeshAgentsOffline`（仅 chart） | `opsmesh_agents_total < 1` | 在线 agent 数 <1 持续 5m | critical |
| `OpsMeshTaskFailureRateHigh`（仅 chart） | `rate(opsmesh_tasks_total{status="failed"}[5m]) / rate(opsmesh_tasks_total[5m]) > 0.3` | 任务失败率 >30% 持续 5m | warning |
| `OpsMeshTaskQueueBacklog`（仅 chart） | `opsmesh_task_queue_depth > 100` | 队列深度 >100 持续 5m | warning |
| `OpsMeshAuditChainBroken` | `opsmesh_audit_chain_supported == 1 and opsmesh_audit_chain_ok == 0` | 审计哈希链校验不通过（疑似篡改/删行） | critical |
| `OpsMeshAuditChainCheckStale` | `increase(opsmesh_audit_chain_checks_total[15m]) == 0` | 链自检 15m 未执行（leader 维护循环停摆） | warning |
| `OpsMeshAgentSignatureRejected` | `rate(opsmesh_agent_signature_verifications_total{result="rejected"}[5m]) > 0` | agent 验签持续被拒 | critical |
| `OpsMeshAgentSignatureLegacyAlg` | `rate(opsmesh_agent_signature_verifications_total{alg="v1",result="ok"}[10m]) > 0` | 仍有 agent 用 v1 签名（不覆盖载荷） | warning |
| `OpsMeshAgentFleetKeyInUse` | `rate(opsmesh_agent_signing_key_source_total{source="fleet"}[10m]) > 0` | 仍依赖全舰队预共享密钥 | warning |

微服务业务规则（`opsmesh_microservice_business_alerts`，2026-10-02 接入；序列口径见 §4.1.1）：

| 告警名 | 选中的业务序列 | 触发条件 | 严重级别 |
|---|---|---|---|
| `OpsMeshTaskScheduledFireFailed` | `name="task_scheduled_fire_failures"` | 10m 内出现派发落库失败，持续 5m | warning |
| `OpsMeshTaskReclaimFailed` | `name="task_reclaim_failures"` | 10m 内出现回收落库失败，持续 5m | warning |
| `OpsMeshTaskClaimFailureRate` | `task_claim_failures` / `task_claims` | 10m 领取失败占比 >20%，持续 10m | warning |
| `OpsMeshTaskReportFailureRate` | `task_report_failures` / `task_reports` | 10m 回报失败占比 >20%，持续 10m | warning |
| `OpsMeshTaskDeadLettered` | `name="task_dead_lettered"` | 15m 内出现重试耗尽进死信的任务，持续 5m | warning |
| `OpsMeshAlertExternalNotifyFailed` | `name="alert_external_notify_failures"`（按 `action` 分） | 10m 内出现"已落库但外部通知失败"，持续 5m | critical |
| `OpsMeshAlertNotifyFailureRate` | `alert_notification_failures` / `alert_notifications`（按 `tenant_id`） | 10m 推送失败占比 >20%，持续 10m | warning |
| `OpsMeshLogMemoryBackendDropping` | `name="log_memory_dropped"` | 10m 内内存后端淘汰过日志，持续 5m | warning |
| `OpsMeshAutoscalerDecisionHistorySaturated` | `name="autoscaler_decision_history_entries"` | 决策历史 ≥500（等于代码常量 `maxDecisionHistory`，两者由测试对账）持续 10m | warning |
| `OpsMeshMetricsCardinalityFolding` | `{__name__=~"http_metrics_series_dropped_total\|opsmesh_http_metrics_series_dropped_total"}` | 30m 内有路径写入被折叠到 `:other`，持续 5m | warning |
| `OpsMeshBusinessMetricCardinalityFolding` | `business_metrics_series_dropped_total` | 30m 内有业务指标写入被折叠到 `:other`，持续 5m | warning |

> **这两条为什么是拆开的而不是并集**（2026-10-02 真机实测）：`increase()` 的结果会丢掉 `__name__`，
> 而 `http_metrics_series_dropped_total` 与 `business_metrics_series_dropped_total` **在每个微服务上同时存在**，
> 合进一个 `{__name__=~"a|b"}` 会让结果向量出现两个标签集完全相同的序列，Prometheus 直接报
> `vector cannot contain metrics with the same labelset` —— 规则 `health=err`、**永不触发**，
> 而 YAML、语法、名字对账三道静态检查都看不出问题。上面 HTTP 侧那条的并集是安全的：
> 控制面只出 `opsmesh_` 前缀名、微服务只出无前缀名，两个名字不会落在同一个 instance 上。
> 这类失败只能由真实 Prometheus 评估过一次才暴露，因此 `verify-runtime.sh` §7c 会检查
> `/api/v1/rules` 里**没有任何规则处于 health≠ok 或有 lastError**。

> **出厂栈里没有 Alertmanager**（`prometheus.yml` 的 `alerting:` 段是注释状态，compose 服务清单里也
> 没有 alertmanager）。因此上面这些规则只产生**告警状态**（Prometheus UI 与 `/api/v1/rules` 可见），
> 不会自动送到任何渠道。要真正收告警，二选一：接客户已有的 Alertmanager（取消 `alerting:` 段注释并
> 填地址），或让外部告警器按 Prometheus 的 rules API 取数。把这条写清楚是因为"配了告警规则"
> 与"出事有人会打电话"不是同一件事，交付时不该让客户按后一种理解验收。

### 4.4 自定义告警规则

命令示例：自定义 PrometheusRule

```yaml:opsmesh-custom-rules.yaml
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: opsmesh-custom
  namespace: opsmesh
spec:
  groups:
    - name: opsmesh.custom
      rules:
        - alert: OpsMeshHighLatency
          expr: histogram_quantile(0.95, rate(opsmesh_http_request_duration_seconds_bucket[5m])) > 1
          for: 10m
          labels:
            severity: warning
            component: controlplane
          annotations:
            summary: "OpsMesh P95 延迟超过 1s"
            description: "控制面 P95 HTTP 延迟 {{ $value }}s 已持续 10m"
        - alert: OpsMeshMySQLBackupStale
          expr: time() - max(kube_job_status_completion_time{job_name=~"opsmesh-mysql-backup.*",condition="Complete"}) > 93600
          for: 5m
          labels:
            severity: p1
          annotations:
            summary: "OpsMesh MySQL 备份已超过 26 小时未成功"
```

```bash
kubectl apply -f opsmesh-custom-rules.yaml -n opsmesh
```

### 4.5 Alertmanager 与外发通道

出厂 compose 栈**默认起 Alertmanager**（服务 `alertmanager`，镜像 `prom/alertmanager:v0.27.0`，
宿主端口 `ALERTMANAGER_PORT` 默认 127.0.0.1:9094），且 `prometheus.yml` 的 `alerting:` 段是**生效的**
（指向 `alertmanager:9093`）。

这一条 2026-10-02 之前不成立：当时 `alerting:` 段是注释状态、栈里也没有 alertmanager 容器，
于是 30+ 条出厂规则**照常评估、照常 firing，却没有任何人收到**。
交付口径上"有告警状态"与"有人被叫醒"是两件事，所以送达链路的三跳现在有门禁：

| 跳 | 谁检查 | 检查什么 |
|---|---|---|
| 规则评估不报错 | `verify-runtime.sh` §7c | `/api/v1/rules` 里没有任何规则 `health≠ok` 或有 `lastError` |
| 告警离开 Prometheus | `verify-runtime.sh` §7d + 门禁 §15 | Prometheus 的 `activeAlertmanagers` 非空；compose 有 alertmanager 服务；`alerting:` 段未被注释 |
| 真的发到外部渠道 | `verify-runtime.sh` §7d | Alertmanager 已加载的配置里含 `webhook_configs` 收件段，否则明确 WARN |
| 外发**发得出去**（不是只配了） | `verify-runtime.sh` §7e | AM 自己的 `alertmanager_notifications_total{integration="webhook"}` > 0，且**请求级**与**通知级**两个失败计数都为 0 |
| 存储层没有静默丢数据 | `verify-runtime.sh` §8b | 容器日志近 10 分钟无 `[store] … 失败`，且 `opsmesh_store_write_failures_total` 与之一致（两者矛盾即红） |
| 吞错正在发生就**有人被通知** | 出厂规则 `StoreSwallowedErrors`（compose + chart 两份装载点，**同名**） | `increase(opsmesh_store_write_failures_total[10m]) > 0` 持续 5m，severity=warning |

> `StoreSwallowedErrors` 为什么用 `increase()` 而不是 `> 0` 的绝对值：这条计数是
> **自进程启动累计**，写绝对值会让任何"曾经抖过一次"的长期实例永久 firing。窗口取 10m
> 配 `for: 5m`——单次瞬时失败不会被刷成告警，而成规模丢数据不会像 30m 窗口那样拖半小时。
> 名字在两条装载路径上刻意保持一致（不套 chart 那组的 `OpsMesh` 前缀）：`alertname` 是值班侧
> 静默规则、抑制规则与 runbook 检索的键，两个名字等于两条告警。

> §7e 为什么要读 AM 的指标而不是读配置：对端 DNS 解析不了 / 连不上 / 超时这类**传输层失败**
> 只体现在 `alertmanager_notification_requests_failed_total`，而按 HTTP 状态归类的
> `alertmanager_notifications_failed_total` 会一直是 0（本机实测：收件端停掉后
> 请求级 12 次失败、通知级 0）。只看后者就是"配了 = 收到了"的假绿。
>
> 端到端投递的活证据（2026-10-02，一次性 HTTP 收件端接进 `opsmesh-monitoring`）：
> 停 `aio-svc` → 规则 `for: 1m` 后 firing → 90 秒内收件端收到 `POST /alert`
> （`User-Agent: Alertmanager/0.27.0`、`Authorization: Bearer <token>` 原样送达、
> `version=4`、`receiver=default`）→ 服务恢复后收到 `status=resolved`（`send_resolved` 生效）。

#### 4.5.1 配置怎么来（为什么不放一份写死的配置）

Alertmanager 的配置**不读环境变量**。所以出厂链路是：

- 模板：`deploy/monitoring/alertmanager.yml.template`（含占位 `__ALERT_WEBHOOK_RECEIVER__`）
- 渲染：`deploy/docker/scripts/deploy.sh` 的 `render_alertmanager_config()` 在 `up` 里执行，读 `.env` 的
  `ALERT_WEBHOOK_URL` / `ALERT_WEBHOOK_BEARER`，生成 `deploy/docker/generated/alertmanager.yml`
  （权限 0600，且 `deploy/docker/generated/` 已进 `.gitignore`——里面可能有 bearer token）
- 挂载：compose 用 `${ALERTMANAGER_CONFIG:-./generated/alertmanager.yml}` 挂进去，操作者可改指自己的文件

**没配 `ALERT_WEBHOOK_URL` 时不静默**：deploy.sh 大声 WARN

```
[WARN] 未设置 ALERT_WEBHOOK_URL ——告警只进 Alertmanager、不外发。
[WARN]   在 .../.env 里填 ALERT_WEBHOOK_URL（以及可选 ALERT_WEBHOOK_BEARER）后重跑 up 即可启用。
```

渲染完 deploy.sh 还会解析一遍生成的 YAML（路由引用的 receiver 必须存在、占位必须被替换、
字段名必须在 AM 认得的集合里），校验失败即中止部署；`bearer` 为空时**整段省略**，
不给收件端发一个空的 `Bearer` 头。

> **字段名坑（2026-10-02 实测）**：外发段的 bearer 必须写成
> `http_config.authorization.{type,credentials}`，**不能**写 `http_headers` / `headers` / `timeout`。
> 后三者 YAML 完全合法，但 `prom/alertmanager:v0.27.0` 逐个报
> `field X not found in type config.plain` 并**崩溃重启循环**——也就是"填了外发地址"的客户
> 会摊上一个起不来的告警组件。这三个键的可用性是用同一镜像里的 `amtool check-config`
> 逐键实测出来的（`max_alerts` 可用、`timeout` 不可用），门禁见
> `validate-deploy-assets.sh` §15 第 ⑥ 项（含变异样本）。

Kubernetes 路径不重复造轮子：生产集群一般已有 kube-prometheus-stack 的 Alertmanager，
把 PrometheusRule CR（`observability.prometheusRule.enabled=true`）与集群既有 Alertmanager
对接即可，chart 不再单独起一套。

### 4.6 通知渠道配置

#### 4.6.0 三条外发通道分别是谁在发、配在哪（先看这张表）

产品里有**三条互相独立**的外发路径。它们的**告警来源不同**，所以不是同一处配置的三个别名；
只配其中一条，另外两类事件不会发出去。

| 通道 | 告警来源 | 配置入口 | 出厂默认 | 载荷形状 |
|---|---|---|---|---|
| **Alertmanager** | Prometheus 出厂规则（监控面：服务 DOWN、错误率、基数折叠、存储吞错…） | `.env` 的 `ALERT_WEBHOOK_URL` / `ALERT_WEBHOOK_BEARER`，由 `deploy.sh` 渲染进 `generated/alertmanager.yml` | 起 AM 容器、**不外发**（未配 URL 时大声 WARN） | Alertmanager 标准 webhook（`version=4`、`alerts[].labels/annotations/status`） |
| **控制面 `notifyLoop`（M7）** | 数据库里 firing 的**业务告警**（设备/任务/巡检产生并落库的那些） | `.env` 的 `CONTROLPLANE_ALERT_WEBHOOK_URL`（compose 已透传为 `OPSMESH_ALERT_WEBHOOK_URL`）；收件端在内网时需 `ALERT_WEBHOOK_ALLOW_PRIVATE=true` | **关闭**（键留空即不启动） | OpsMesh 自定义 JSON（单个对象、camelCase，按 URL 域名自动识别 Slack / 企业微信形态） |
| **alert-svc 的 PagerDuty** | 告警的 **ack / resolve 事件**（值班动作回写外部系统） | `PAGERDUTY_ENABLED` / `PAGERDUTY_ROUTING_KEY` / `PAGERDUTY_API_URL`（compose 里有） | `PAGERDUTY_ENABLED=false` | PagerDuty Events V2 |

两条真机实测记录（2026-10-03，一次性 HTTP 收件端，非读码推断）：

- **开关关着时这条通道确实不启动，而且说得出原因**：`CONTROLPLANE_ALERT_WEBHOOK_URL=http://alert-sink:9919/m7`
  且 `ALERT_WEBHOOK_ALLOW_PRIVATE=false` ⇒ 控制面日志
  `告警 Webhook URL 校验失败，不启动 notifyLoop`，字段里带 `webhookAllowPrivate:false`、
  具体 error 与"怎么放行"的 hint；收件端一条都没收到。`deploy.sh` 在部署阶段就先行 WARN
  （`check_alert_channel_shape`：主机名像 Docker 服务名/私网而开关没开时直接说明后果）。
- **开关打开后真的发出去了**：同一 URL + `ALERT_WEBHOOK_ALLOW_PRIVATE=true` ⇒
  `notifyLoop 已启动（M7 业务告警外发通道生效）` → 10 秒内 `告警推送成功 alertID=… severity=critical`
  → 收件端收到 `POST /m7`（`User-Agent: Go-http-client/1.1`）。捕获到的载荷形状：
  `alertID / tenantID / deviceID / agentID / severity / message / metric / status / createdAt /
  acknowledgedBy / silencedUntil / comment / updatedAt`（**单对象、camelCase、无 `labels`/`annotations`/`version`**）
  —— 这就是它与 Alertmanager `/api/v2/alerts`（要求 `[{labels,annotations,startsAt,endsAt}]` 数组）
  **不兼容**的实证，也是"合并成单一总线"需要一层转换的原因。

要点：

- **想"值班群收到监控告警"配第 1 条即可**；想"业务告警也进群"必须再配第 2 条，
  两者不会互相代劳。第 2 条的 URL 与第 1 条**填成同一个地址是可以的**（IM 群机器人一般按
  文本渲染，不校验形状），但要清楚你会同时收到两类内容、去重逻辑各不相同。
- **PagerDuty 这条腿的入口是 gRPC，默认无身份鉴权（可选 `ALERT_SVC_GRPC_TOKEN`，见下）**（2026-10-03 实测后补齐）。`ack`/`resolve`
  在服务侧**没有 REST 路由**，也没有 grpc-gateway 与
  reflection；HTTP 面只挂了 escalation/oncall 四条路由——`escalation/policies` 与
  `oncall/schedules` 接受 **GET 与 POST**（POST 201 创建），`escalation/active` 与
  `oncall/current` 只接受 GET（2026-10-30 按 `escalation_http.go` 的方法矩阵更正，此前本行
  写成「四个 GET」）。同租户存在多条排班时，`oncall/current` 的取值是确定的：按排班 ID
  升序遍历，取首个命中活动条目的排班（`GetOnCallForTenant`）。2026-12-31 起 alert-svc HTTP 面 `/api/` 已挂 `tenant.RequireTenant`（Finding A #391）：`escalation/policies` 与 `oncall/schedules` 需有效租户身份，创建落已验签租户、列表按租户过滤（此前「能连到该端口即可匿名创建策略/排班」已不成立）；出厂 compose 只把它发布到 `127.0.0.1`，跨机暴露前仍建议在反代侧加认证/限制。
  因此 `PAGERDUTY_ENABLED=true` 唯一的触发方式是调用 alert-svc 的 gRPC
  `AcknowledgeAlert` / `ResolveAlert`。出厂 compose 现在把该端口发布到
  `127.0.0.1:${ALERT_SVC_GRPC_PORT:-50053}`（此前只在容器网络内可达，全仓也没有任何组件
  dial 它 ⇒ 对 Docker 部署形态而言是个"配了也没人调用得到"的死开关）。
  安全口径要读清楚：这条 gRPC 面默认只有 trace + ratelimit 拦截器，**没有租户校验也没有鉴权**（设 token 后仅有共享密钥鉴权，仍无租户绑定——持有 token 即可跨租户 ack/resolve），
  所以刻意只绑 loopback；要从别的机器调用请在前面自行加认证或在反代侧限制。
  **2026-10-08 起多了一个服务端自己的选项**：设 `ALERT_SVC_GRPC_TOKEN` 后，该面要求
  `authorization: Bearer <token>`（常数时间比较；缺头/多头/值不符统一 `Unauthenticated`，gRPC health 豁免）。
  代码默认空值 = 行为与旧版逐字相同，但 **`PAGERDUTY_ENABLED=true` 而 token 为空会直接拒绝启动**——
  那条腿的 ack/resolve 只有这个入口，不能匿名改告警状态再外发值班。鉴权挂在拦截器链尾，
  所以限流对未认证尝试依然生效。**Finding B 方案 A（2027-01 起，生产模板必填）**：
  出厂 compose 的 `.env` 必须设置 `ALERT_SVC_GRPC_TOKEN`（`deploy.sh init` 自动生成；
  既有部署升级需补 `ALERT_SVC_GRPC_TOKEN=$(openssl rand -hex 32)`，`deploy.sh` 校验会列出缺失项）；
  Helm 启用 `services.alert_svc.enabled=true` 时必须设置 `alertGrpcAuth.existingSecret`
  （键默认 `ALERT_SVC_GRPC_TOKEN`），否则模板渲染失败。自定义/裸机部署的代码默认仍是空（方案 B 默认 fail-closed 未做）。
  另外这条链只在 `ALERT_STORE_TYPE=sql`（出厂默认）时对**已存在的告警 ID** 生效——
  `ResolveAlert` 找不到 ID 会直接返回 not-found，外发不会触发。
- 第 2 条有个容易踩的坑，本轮已修：`notifyLoop` 过去调用的是**不读开关**的旧 SSRF 校验，
  于是"收件端在内网"（钉钉/飞书内网网关、集群内自建服务）会被**静默拒启动**，
  容器照样 healthy。现在它走 `ValidateWebhookURL(..., --webhook-allow-private)`，
  启动成功会打印一行 `notifyLoop 已启动…`，失败时 error 里带 `webhookAllowPrivate` 当前值与放行办法。
- **`--webhook-allow-private=true` 的边界（2026-10-03 的契约变更，值得单独一条）**：
  开关放行的是**私网与环回**；链路本地 / 云元数据（`169.254.0.0/16`，含
  `169.254.169.254`）、`0.0.0.0/8`、IPv6 `fe80::/10` 与 `::` **任何取值都拒绝**。
  旧实现是"开关一开就跳过全部 IP 校验（连 DNS 都不做）"，与它自己的文档注释矛盾，
  也把 SSRF 最值钱的那一段一起放行了；此前还有一条测试明确断言过"true 放行元数据"，
  所以这是**改契约**而非修 bug——若你的部署真的需要把外发地址指向那一段，请说，我们另开开关。
  开关打开时域名仍会解析后判定（否则"内网域名解析到元数据"这种形态就被绕过了），
  代价是**解析不出来的主机名会被拒绝**（fail-closed）。
- 第 2 条与第 3 条的失败可见性不同：AM 的发送结果读它自己的
  `alertmanager_notifications_total` / `..._requests_failed_total`（见 §4.5 表）；
  alert-svc 的外发失败读业务序列 `business_metrics_total{name="alert_external_notify_failures"}`，
  出厂规则 `OpsMeshAlertExternalNotifyFailed` 已引用它。控制面这条通道失败只打日志
  （推送失败会**撤销去重标记**并在下一轮重试，所以偶发失败不会永久丢通知）。
- "合并成单一总线"（业务告警也先投 AM `/api/v2/alerts`、由 AM 统一路由）在形状上不兼容：
  控制面发的是自家 JSON，AM 要的是 `[{labels,annotations,startsAt,endsAt}]`，
  且 notifyLoop 自带的聚合/抑制/按指纹去重语义需要一并搬进 AM 的 `group_by`/`inhibit_rules`
  才不丢能力。因此现阶段**刻意保持两条**，本节负责把边界说清；真要合并请单开一轮。

#### 4.6.0.1 控制面侧渠道口径（TD-92 收口，2026-10-12）

控制面自己的业务告警外发，**渠道来自三类启动期/库内配置**，`notifyLoop`（M7）是唯一发送点：

| 配置入口 | 送入哪条路径 | 载荷形状 | 覆盖范围 |
|---|---|---|---|
| `--alert-webhook-url` / `--alert-notifier-type` / `--alert-email-*`（单通道） | `notify.Channels.Push` | alert 形状（单对象 camelCase，见上方实测） | 所有 firing 业务告警（全租户） |
| `--notify-channels-config`（多渠道 JSON，§4.6.2） | `notify.Notifier` 的 channels | message 形状（渠道各自既定格式） | 所有 firing 业务告警 + 自动化「发送通知」动作 |
| **UI「通知渠道」页**（`notify-channels` 表） | `deliverAlert` 内按告警构造渠道 | message 形状（渠道各自既定格式） | 所有 firing 业务告警，**租户隔离 + 按规则选渠道** |

三条要说清的边界（都是 2026-10-12 审计后如实记录，不再是暗功能）：

- **UI 渠道参与自动外发的语义**（TD-92 第二批）：enabled 且**租户与告警相同**的渠道才收
  （A 租户的 webhook 收不到 B 租户的告警；空租户归一为 default）；规则显式配了
  `notifyChannels`（渠道 ID 列表）时只送列表内的渠道，没配 = 送该租户全部 enabled 渠道；
  渠道在 UI 里改完**下一条告警即生效**（无需重启，与启动期配置的差异所在）。
- **两种载荷形状刻意不同**：单通道旗帜路径是 alert 形状（真机实测口径，未动），文件多渠道
  与 UI 渠道是 message 形状（各渠道既定格式）。同一条告警多条路都配了会各收一份——那是
  配置选择，不是重复投递缺陷。
- **自动化规则的「发送通知」动作需要 `--notify-channels-config`**：未配置文件渠道时该动作
  **明确失败**（执行记录里可见错误），不再像 TD-92 收口前那样静默"成功"。
- UI 渠道的 webhook URL 在**保存时**过 SSRF 校验（`--webhook-allow-private` 控制私网放行），
  投递时与其它路径共用同一条出网策略；构造失败的渠道（坏 JSON/类型不支持/`${key}` 解析失败）
  本轮跳过并记 error，不影响其余渠道。
- **明文凭据告警现在有两次**（TD-88 全链路）：写入期（建/改渠道时点名 channelID+字段）与
  启动期（扫 `notify-channels` 表存量，count+sample）；发送路径不再重复刷屏。
- **去重/重试三旋钮已接线**（2026-10-12）：`--notify-dedup-ttl-min`（默认 5）控制
  Notifier 去重 TTL、`--notify-retry-max-attempts`（默认 3，含首次）/
  `--notify-retry-interval`（默认 5s）/`--notify-retry-backoff`（默认 2.0）控制重试；
  **0=关闭**（去重关/单次发送）。默认值与接线前硬编码行为逐字一致。

#### 4.6.1 单渠道（环境变量）

命令示例：配置飞书告警

```bash
export OPSMESH_ALERT_WEBHOOK_URL="https://open.feishu.cn/open-apis/bot/v2/hook/xxx"
export OPSMESH_ALERT_NOTIFIER_TYPE="feishu"
```

通知类型自动识别：URL 含 `slack.com` 走 Slack Block Kit；含 `qyapi.weixin.qq.com` 走企业微信 markdown。

#### 4.6.2 多渠道（JSON 配置文件）

```json:notify-channels.json
{
  "channels": [
    {"type": "dingtalk", "webhook_url": "https://oapi.dingtalk.com/robot/send?access_token=xxx", "secret": "SECxxx"},
    {"type": "feishu", "webhook_url": "https://open.feishu.cn/open-apis/bot/v2/hook/xxx", "secret": "xxx"},
    {"type": "wechat", "webhook_url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx"},
    {"type": "slack", "webhook_url": "https://hooks.slack.com/services/xxx", "channel": "#ops"},
    {"type": "email", "smtp_host": "smtp.example.com", "smtp_port": 25, "username": "u", "password": "p", "from": "ops@example.com", "to": ["ops1@example.com", "ops2@example.com"]}
  ]
}
```

```bash
./opsmesh --mode=controlplane --notify-channels-config=/etc/opsmesh/notify-channels.json
```

#### 4.6.3 告警抑制

```json:inhibit-rules.json
[
  {
    "source_match": {"alertname": "OpsMeshAgentsOffline"},
    "target_match": {"component": "agent"},
    "equal": ["tenant"]
  }
]
```

```bash
./opsmesh --mode=controlplane --inhibit-rules-file=/etc/opsmesh/inhibit-rules.json
```

### 4.7 OpenTelemetry 链路追踪

```bash
export OPSMESH_OTEL_ENDPOINT="otel-collector:4317"
export OPSMESH_OTEL_SERVICE_NAME="opsmesh-controlplane"
```

启用后控制面 HTTP + agent gRPC 自动埋点，trace_id 贯穿 agent → 控制面 → store。

端点两种写法都接受（`internal/otelx` 规范化后才交给 gRPC 拨号）：

| 写法 | 解析结果 | 出处 |
|---|---|---|
| `otel-collector:4317`（无 scheme） | 明文；仅端口 443 走 TLS | 控制面/agent 的 `--otel-endpoint` 旗标 |
| `http://otel-collector:4317` | 明文（由 scheme 决定，不看端口） | 微服务侧 `OTEL_EXPORTER_OTLP_ENDPOINT`，OTel 规范的写法；出厂 compose 里 12 个服务都是这一形态 |
| `https://collector:4317` | TLS | 外部 collector |
| 只给 host 无端口 | 补 OTel 默认端口 `:4317` | 手写的简短配置 |
| 带 path（`.../v1/traces`） | path 剥掉，gRPC 只认 host:port | OTLP/HTTP 的习惯串到了 gRPC 端点 |

⚠️ 这张表背后的缺陷是 2026-10-04 现场抓的：带 scheme 的值原先被**原样**交给
`otlptracegrpc.WithEndpoint`，gRPC 把它当目标地址而不是 URL，报
`address http://otel-collector:4317:443: too many colons in address` ⇒ 出厂栈里
12 个微服务的链路追踪一条都没到过 collector（实测 alert-svc 4 分钟 15 条导出失败日志），
而服务健康检查、RPC、指标全部正常。修复后同一实例的导出失败日志为 0，
且 300 次 alert-svc RPC 期间 collector 的 `otelcol_receiver_accepted_spans` 增加 296
（静默 60s 只涨 8）——"修好了"与"确实有数据过去"分别有独立观测量。
门禁两处：`internal/otelx` 的端点解析表驱动测试，以及直接读 `docker-compose.prod.yml`
字面量的耦合测试 `TestFactoryComposeEndpointIsDialable`（改交付值而解析跟不上会立刻判红）。

链路追踪的**查询侧**：collector 的 traces pipeline 除 `logging` exporter 外
还接 **Jaeger**（`deploy/monitoring/otel-config.yaml` 的 `jaeger` exporter，
gRPC 推数到 compose 的 `jaeger` 服务；TD-75 入栈）。打开
`http://127.0.0.1:16686`（`JAEGER_UI_PORT` 可改）即可按服务、操作、标签
检索调用链图——"能排障"从"collector 日志里的 span 计数"升级为可回溯的
完整链路。采样策略：错误与慢请求（>1s）100% 保留，默认策略 100% 保留
（此前为 10%，是"无查询后端"时代的节流参数；流量上来后把
`tail_sampling.policies.default.sampling_percentage` 调低即可，错误/慢请求
样本不受影响）。Jaeger 存储为内置内存（与 loki/prometheus 同为单容器
自托管形态），需要持久化检索历史时换 external storage 配置。
验证口径：启用后 Jaeger UI 的服务列表应出现各 `service.name`
（控制面 `opsmesh-controlplane`、各微服务名），且一次业务调用在
"Search" 里能展开完整 span 树。

---

## 第5章 日志管理

### 5.1 日志级别

OpsMesh 使用 Go `slog` 结构化日志，默认级别 `INFO`。生产建议保持 `INFO`，排查时可临时调到 `DEBUG`：

```bash
# 命令行
./opsmesh --mode=controlplane --log-level=debug ...
./opsmesh --mode=agent      --log-level=debug ...
# 或环境变量（等价）
export OPSMESH_LOG_LEVEL=debug
# Docker：.env 加 LOG_LEVEL=debug；K8s：controlplane.env / agent 容器加 OPSMESH_LOG_LEVEL=debug
```

> **变更（P1-6，2026-09-26）**：此前本文档写的是「当前版本未暴露 `--log-level` flag，
> 需改源码重建」——该限制已消除。现在级别由 `--log-level` / `OPSMESH_LOG_LEVEL` 控制，
> 且**非法值会在启动期直接失败**（不静默退回 `info`）。
>
> 当前已埋的 DEBUG 输出点：agent 任务生命周期（`任务开始执行` / `任务执行结束`，含
> taskID、类型、退出码、耗时、输出字节数）。**命令内容与 stdout/stderr 刻意不入日志**——
> 任务体常含口令与主机路径，进日志即被采集器二次扩散。控制面侧暂无 DEBUG 调用点。
>
> 生效后 `GET /api/v1/admin/config` 的 `runtime.logLevel` 会如实报告**当前生效级别**
> （而非请求值），可用于确认现场是否真的开到了 debug。
>
> **免重启改级别**：`POST /api/v1/admin/loglevel` `{"level":"debug"}`（权限
> `diagnostics:execute`，operator 亦可）。排障常是「复现 → 开 debug → 拿到就关」，
> 而重启本身会改变被观察的状态（连接、leader 租约、Prometheus 计数器归零）。
>
> **微服务侧**：12 个服务在 `main()` 首行调用 `pkg/log.Init(<服务名>)`，**接管标准库
> `log` 的默认输出**——于是各服务既有的 ~250 处 `log.Printf` 无需改写即为 JSON
> （带 `service` 与 `via:"stdlib-log"` 字段），级别同样读 `OPSMESH_LOG_LEVEL`。
> 经此通道的行一律如实记 `INFO`：stdlib 的 `Printf` 不携带级别信息，按文本前缀猜级别
> 等于制造不实陈述。真正需要判别的那一类已显式化——**47 处 `log.Fatal*` 已改为
> `lgr.Fatalf/lgr.Fatal`，输出 `level=ERROR` + `fatal=true`**（退出码仍为 1）。
> 剩余 `Printf` 的逐点升级（`Infof/Warnf/Errorf/Debugf` 已在 `pkg/log` 备好）为增量项。

### 5.2 日志后端选择

表：日志后端对照表

| 后端 | flag 值 | 适用规模 | 说明 |
|---|---|---|---|
| memory | `--log-backend=memory` | 小规模/demo | 环形缓冲，重启丢失 |
| sql | `--log-backend=sql` | 中规模 | 写入 MySQL，与业务库共用 |
| loki | `--log-backend=loki` | 大规模 | Grafana Loki，需 `--loki-endpoint` |
| es | `--log-backend=es` | 大规模 | Elasticsearch，需 `--es-endpoint` + `--es-index` |

### 5.3 日志轮转

#### 5.3.1 systemd journald

systemd 部署日志走 journald，自动轮转。配置 `/etc/systemd/journald.conf`：

```ini
SystemMaxUse=2G
SystemKeepFree=1G
MaxRetentionSec=30day
```

#### 5.3.2 K8s 容器日志

K8s 容器日志由 kubelet 管理，配置节点 `/etc/kubernetes/kubelet-config.yaml`：

```yaml
logRotation: true
maxLogSize: "100Mi"
```

#### 5.3.3 文件日志轮转（logrotate）

若 agent 通过 `--log-push-files` 采集应用日志，需配合 logrotate：

```text:/etc/logrotate.d/opsmesh
/var/log/opsmesh/*.log {
    daily
    rotate 14
    compress
    delaycompress
    missingok
    notifempty
    copytruncate
}
```

### 5.4 日志检索

#### 5.4.1 Loki 检索

命令示例：Loki LogQL 检索

```bash
# 查询最近 1 小时 ERROR 日志
logcli query --addr=http://loki:3100 \
  '{service="opsmesh-controlplane"} |= "ERROR" | json | level="error"' \
  --since=1h

# 查询特定租户
logcli query --addr=http://loki:3100 \
  '{service="opsmesh-controlplane",tenant="t1"}' --since=24h
```

#### 5.4.2 Elasticsearch 检索

命令示例：ES KQL 检索

```bash
# 查询 ERROR 日志
curl -s "http://es:9200/opsmesh-logs/_search?q=level:error&size=100" | jq '.hits.hits[]._source'

# 聚合查询：按 level 统计
curl -s "http://es:9200/opsmesh-logs/_search" -H "Content-Type: application/json" -d '{
  "size": 0,
  "aggs": {"by_level": {"terms": {"field": "level.keyword"}}}
}' | jq '.aggregations'
```

### 5.5 日志归档

#### 5.5.1 Agent 日志采集推送

开启 `--log-push-enabled=true`，agent 端尾随日志文件批量推送到 Loki/ES：

```bash
./opsmesh --mode=agent \
  --log-push-enabled \
  --log-push-files=/var/log/syslog,/var/log/app.log \
  --log-push-pattern='^ERROR|^WARN' \
  --log-push-endpoint=http://loki:3100/loki/api/v1/push \
  --log-push-backend=loki
```

#### 5.5.2 长期归档

Loki/ES 后端配置保留策略：

- Loki：`retention_period: 30d`（配置文件）
- ES：ILM 策略，30 天后转 warm，90 天后 delete

---

## 第6章 数据库运维

### 6.1 备份

#### 6.1.1 自动备份（CronJob）

Helm Chart 内置 `deploy/helm/opsmesh/templates/mysql-backup-cronjob.yaml`，启用条件：`mysql.enabled=true && controlplane.store=mysql && mysql.backup.enabled=true`。

```yaml:values.yaml
mysql:
  backup:
    enabled: true
    schedule: "0 2 * * *"        # 每天 02:00
    retentionDays: 7             # 本地保留 7 天
    historyLimit: 7
    failedHistoryLimit: 3
    backoffLimit: 2
    activeDeadlineSeconds: 1800  # 单次最多 30 分钟
    storageSize: 20Gi
    storageClass: ""
    resources:
      requests: { cpu: 100m, memory: 128Mi }
      limits:   { cpu: 500m, memory: 512Mi }
```

执行流程：

1. CronJob 触发，Pod 挂载 `opsmesh-mysql-backup` PVC 到 `/backup`
2. `mysqldump --single-transaction`（InnoDB MVCC 一致性快照，不锁表）管道 `gzip` 写 `/backup/opsmesh-<UTC时间戳>.sql.gz`
3. `gzip -t` 完整性自检，失败即删档并 `exit 1`
4. `find /backup -mtime +7 -delete` 清理超龄文件

#### 6.1.2 手动触发备份

命令示例：手动触发备份

```bash
kubectl create job --from=cronjob/opsmesh-mysql-backup \
  -n opsmesh manual-backup-$(date +%s)

# 查看备份文件
kubectl exec -n opsmesh job/manual-backup-<ts> -- ls -lt /backup
```

#### 6.1.3 异地副本

集群内 PVC 与 MySQL 同集群，单集群全损场景下两者一起丢失。生产必须叠加异地副本：

- **方案 A（推荐）**：CronJob 末尾追加 `rclone copy` 推到对象存储（S3/OBS），生命周期 30 天
- **方案 B**：Velero 整集群备份到对象存储，每日 1 次
- **加密**：对象存储启用 SSE-S3 / OBS KMS；客户端加密在 gzip 后叠加 `openssl enc -aes-256-cbc`

### 6.2 恢复

详见 [dr-runbook.md 第3章 恢复步骤](./dr-runbook.md#第3章-恢复步骤)。核心流程：

命令示例：MySQL 全量恢复

```bash
# 1) 取最新备份
LATEST=$(kubectl exec -n opsmesh job/opsmesh-mysql-backup-<ts> -- ls -1t /backup | head -1)

# 2) 缩容控制面，停止写入
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=0

# 3) 等待 MySQL Pod Ready
kubectl wait pod -n opsmesh -l app.kubernetes.io/component=mysql \
  --for=condition=Ready --timeout=120s

# 4) 灌库
kubectl exec -n opsmesh -c mysql opsmesh-mysql-0 -- sh -c '
  gunzip -c /backup/'"${LATEST}"' | mysql -uroot -p"$MYSQL_ROOT_PASSWORD"
'

# 5) 校验关键表
kubectl exec -n opsmesh -c mysql opsmesh-mysql-0 -- mysql -uroot -p"$MYSQL_ROOT_PASSWORD" \
  -e "USE opsmesh; SELECT COUNT(*) AS agents FROM agents; SELECT COUNT(*) AS tasks FROM tasks;"

# 6) 扩容控制面
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=3
```

### 6.3 迁移

#### 6.3.1 Schema 迁移（自动，启动期）

OpsMesh 的 schema 由控制面/微服务启动期自动迁移，**无需手工执行建表**。执行入口是
`internal/store/sqlstore/sql.go` 的 `runMigrations()`（每个 `*SQLStore` 构造时运行；多租户模式下
每个租户 schema 各跑一次）。

机制（P0-5 加固后）：

| 环节 | 行为 | 失败后果 |
|---|---|---|
| 并发串行化 | 迁移前取 MySQL 咨询锁 `GET_LOCK('opsmesh_mig_<库名>', 60)`，锁按库隔离（多租户各库互不阻塞） | 等锁 60s 超时报错；不并发执行 DDL |
| 版本记录 | `schema_migrations(version, applied_at, checksum)`，checksum = 迁移文件 sha256 | — |
| 防篡改 | 已应用迁移的 checksum 与当前二进制内嵌文件不一致 | **拒绝启动**（fatal，不重试） |
| 版本门禁 | 库中已应用版本 **高于** 本二进制已知最高版本（二进制回滚到旧版） | **拒绝启动**（fatal，不重试） |
| 断点续跑 | 迁移逐条执行且可重放：进程在迁移中途退出后，下次启动重放同一文件，「对象已存在」类错误经 `information_schema` 二次核实后放行 | 自愈；无法核实的错误照常报错 |
| 启动失败 | `seedRBAC` 失败、迁移失败 | **拒绝启动**（不以不完整 schema 提供服务；MySQL 未就绪时按 3s × 20 次重试窗口等待） |

> **注意**：MySQL 的 DDL 会隐式提交，「一个迁移文件一个事务、失败整体回滚」对 DDL 不成立。
> 因此安全边界是**可重放**而非可回滚——这也是不能手工改已发布迁移文件的原因（改了就 checksum 不匹配）。

变更 schema 的正确流程：新增 `internal/store/migrations/NNN_描述.sql`（版本号递增，
文件用 `--go:embed` 自动收录，不要在既有文件里追加语句）→ 重新构建二进制 → 滚动发布。
多副本滚动升级无需人工干预，锁 + 幂等保证只有一份迁移真正执行。

**升级顺序**：先升二进制再让新二进制迁移 schema（新二进制兼容旧 schema）；
**禁止**先手工把库改新、再跑旧二进制（会被版本门禁拒绝启动，这是有意的保护）。

#### 6.3.2 回滚脚本（手工执行）

`internal/store/migrations/` 中每个正向迁移 `NNN_x.sql` 都配有对应 `NNN_x.down.sql`。
回滚脚本**不会自动执行**（`runMigrations` 显式跳过 `.down.sql`），必须人工按需执行。

| 迁移 | 内容 | 回滚脚本 |
|---|---|---|
| 001_initial | 20 张核心表（agents/devices/tasks/users/roles/...） | `001_initial.down.sql`（**破坏性**，逐表 DROP） |
| 002 | tasks.claim_epoch | `002_add_claim_epoch.down.sql` |
| 003 | 4 张历史遗留表（与 001 重叠） | `003_legacy_tables.down.sql`（**占位说明**，表归属 001，不重复 DROP） |
| 004 | audit_log.trace_id + idx_audit_trace | `004_add_audit_trace_id.down.sql` |
| 005 | 告警治理表 + alert_rules.created_by | `005_m2_alert_governance.down.sql` |
| 006 | quota_configs | `006_quota_configs.down.sql` |
| 007 | secrets | `007_p03_secrets.down.sql`（**含密钥数据，删前务必备份**） |
| 008 | configs / config_history | `008_p03_configs.down.sql` |
| 009 | services | `009_p03_services.down.sql` |
| 010 | tickets / slos | `010_p1_slo_ticket.down.sql` |
| 011 | traffic_policies / pipeline_* / argocd_apps | `011_p2_argocd_pipeline_traffic.down.sql` |
| 012 | compliance_reports / backup_records | `012_p3_backup_compliance.down.sql` |
| 013 | network_* / automation_* | `013_p4_automation_network.down.sql` |
| 014 | scripts / script_executions / webhooks / webhook_deliveries | `014_p5_script_webhook.down.sql` |
| 015 | tenants / api_keys / plugins / billing_* | `015_p6_tenant_apikey_plugin_billing.down.sql` |
| 016 | pipeline_templates.agent_id | `016_g2_pipeline_agentid.down.sql` |
| 017 | devices.arch/os/hostname、agents.secret | `017_g3_devices_hostname_os_arch.down.sql` |
| 018 | users.tenant_id | `018_users_tenant_id.down.sql` |

回滚一个版本的完整步骤（以回滚到 017 为例）：

```bash
# 1) 停控制面（以及所有连同一库的微服务），避免旧二进制读写新 schema
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=0

# 2) 手工执行对应 down 脚本（先看它头部注释里的破坏性警告）
mysql -h $MYSQL_HOST -u$MYSQL_USER -p$MYSQL_PASSWORD $MYSQL_DATABASE \
  < internal/store/migrations/018_users_tenant_id.down.sql

# 3) 删除版本记录（迁移记录必须与 schema 一致，否则下次启动会因 checksum/版本门禁拒绝启动）
mysql -h $MYSQL_HOST -u$MYSQL_USER -p$MYSQL_PASSWORD $MYSQL_DATABASE \
  -e "DELETE FROM schema_migrations WHERE version=18;"

# 4) 部署回退后的二进制（必须 ≤ 已回滚到的 schema 版本），扩回副本数
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=3
```

多版本回滚按**版本倒序**逐个执行（先 018、再 017…）；`001_initial.down.sql` 会把库清空，
仅在「整套环境下线」时使用，且**不会**删除 `schema_migrations` 表本身。

#### 6.3.3 MySQL 实例迁移

命令示例：MySQL 实例迁移

```bash
# 1) 旧实例导出
mysqldump -h old-mysql -uroot -p --single-transaction --all-databases | gzip > dump.sql.gz

# 2) 新实例导入
gunzip -c dump.sql.gz | mysql -h new-mysql -uroot -p

# 3) 更新控制面 DSN
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set mysql.image=mysql:8 \
  -f deploy/helm/opsmesh/values-production.yaml

# 4) 切换后观察控制面日志确认连接正常
kubectl logs -n opsmesh deploy/opsmesh-controlplane --tail=50 | grep -i mysql
```

### 6.4 慢查询排查

#### 6.4.1 开启慢查询日志

```sql
SET GLOBAL slow_query_log = 'ON';
SET GLOBAL long_query_time = 2;
SET GLOBAL slow_query_log_file = '/var/log/mysql/slow.log';
```

#### 6.4.2 排查命令

命令示例：慢查询排查

```bash
# 实时慢查询
kubectl exec -n opsmesh opsmesh-mysql-0 -- tail -f /var/lib/mysql/slow.log

# 用 pt-query-digest 分析
kubectl exec -n opsmesh opsmesh-mysql-0 -- cat /var/lib/mysql/slow.log | pt-query-digest

# 查看当前活跃连接
kubectl exec -n opsmesh opsmesh-mysql-0 -- \
  mysql -uroot -p -e "SHOW PROCESSLIST;"
```

### 6.5 容量监控

表：MySQL 容量监控项

| 监控项 | 方法 | 告警阈值 |
|---|---|---|
| 数据卷已用 | `kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes` | >80% warning，>90% critical |
| 表空间 | `SELECT table_schema, SUM(data_length+index_length)/1024/1024 AS mb FROM information_schema.tables GROUP BY table_schema` | 较上周增长 >20% |
| 连接数 | `SHOW GLOBAL STATUS LIKE 'Threads_connected'` | >80% max_connections |
| InnoDB 缓冲池命中率 | `Innodb_buffer_pool_read_requests - Innodb_buffer_pool_reads` / `Innodb_buffer_pool_read_requests` | <95% |
| 慢查询数 | `SHOW GLOBAL STATUS LIKE 'Slow_queries'` | 每分钟 >10 |

### 6.6 分库分表

#### 6.6.1 多租户 schema 隔离

开启 `--multi-schema=true --schema-prefix=opsmesh_tenant_`，每租户独立 schema：

```
opsmesh_tenant_t1  ← 租户 t1 数据
opsmesh_tenant_t2  ← 租户 t2 数据
opsmesh_tenant_t3  ← 租户 t3 数据
```

首次访问某租户 schema 时自动建表（幂等）。跨租户查询须走联邦或上层聚合。

#### 6.6.2 大表归档

对 `tasks` / `task_results` / `audit_logs` 等增长型表，建议按时间分区或定期归档：

```sql
-- 归档 90 天前任务到历史表
CREATE TABLE tasks_archive LIKE tasks;
INSERT INTO tasks_archive
  SELECT * FROM tasks WHERE created_at < DATE_SUB(NOW(), INTERVAL 90 DAY);
DELETE FROM tasks WHERE created_at < DATE_SUB(NOW(), INTERVAL 90 DAY);
```

---

## 第7章 扩缩容

### 7.1 控制面水平扩展

#### 7.1.1 手动扩缩容

命令示例：控制面扩缩容

```bash
# K8s
kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=5

# Helm
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set controlplane.replicaCount=5 \
  -f deploy/helm/opsmesh/values-production.yaml
```

> **注意**：`replicas>1` 必须用 `--store=mysql`，否则 memory store 多副本数据分裂（启动期 Validate 拒绝）。

#### 7.1.2 HPA 自动扩缩容

```yaml
controlplane:
  autoscaling:
    enabled: true
    minReplicas: 2
    maxReplicas: 10
    targetCPUUtilizationPercentage: 80
    # targetMemoryUtilizationPercentage: 80  # 可选
```

#### 7.1.3 扩容前检查

- [ ] MySQL 连接池上限足够（新副本会增加连接数）
- [ ] Redis 连接数上限足够
- [ ] 节点资源充足（CPU/内存）
- [ ] Pod 反亲和配置正确（避免调度到同节点）
- [ ] `PodDisruptionBudget` 已配置（minAvailable=1）

### 7.2 Agent 扩容

#### 7.2.1 K8s DaemonSet

DaemonSet 自动在新节点调度 agent，无需手动操作。新增节点：

```bash
# 加入节点后自动调度
kubectl get pods -n opsmesh -l app.kubernetes.io/component=agent -o wide
```

#### 7.2.2 裸金属 agent 扩容

命令示例：裸金属 agent 扩容

```bash
# 在新机器上执行 bootstrap
curl -fsS http://<cp>:8080/install.sh | bash

# 或手动安装
curl -fsS http://<cp>:8080/bin/opsmesh-agent -o /usr/local/bin/opsmesh-agent
chmod +x /usr/local/bin/opsmesh-agent
opsmesh-agent --mode=agent --control-addr=http://<cp>:8080 --segment=seg-a
```

#### 7.2.3 调整 worker 并发度

```bash
# K8s
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set agent.workerConcurrency=16 \
  -f deploy/helm/opsmesh/values-production.yaml

# 裸金属：修改环境变量后重启
export OPSMESH_WORKER_CONCURRENCY=16
systemctl restart opsmesh-agent
```

### 7.3 数据库扩容

#### 7.3.1 MySQL 扩容

```bash
# 扩容 PVC（需 StorageClass 支持 ExpandInUsePersistentVolumes）
kubectl patch pvc data-opsmesh-mysql-0 -n opsmesh \
  -p '{"spec":{"resources":{"requests":{"storage":"200Gi"}}}}'

# 观察扩容状态
kubectl get pvc -n opsmesh -l app.kubernetes.io/component=mysql
```

#### 7.3.2 MySQL 资源扩容

```bash
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set mysql.resources.limits.cpu=4000m \
  --set mysql.resources.limits.memory=8Gi \
  -f deploy/helm/opsmesh/values-production.yaml
```

#### 7.3.3 MySQL 主从复制（规划中）

MVP 基线为单副本 StatefulSet。如需更高可用，引入主从复制：

- 主：读写
- 从：只读（控制面读流量分流）
- binlog 流式备份，RPO 从 24h 降至秒级

### 7.4 Redis 扩容

```bash
# 扩容 PVC
kubectl patch pvc data-opsmesh-redis-0 -n opsmesh \
  -p '{"spec":{"resources":{"requests":{"storage":"50Gi"}}}}'

# 资源扩容
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set redis.resources.limits.cpu=2000m \
  --set redis.resources.limits.memory=2Gi \
  -f deploy/helm/opsmesh/values-production.yaml
```

多副本 HA 须配置 `--session-store=redis://host:port`，否则登出/限流/改密令牌不跨副本共享。

---

## 第8章 故障排查

### 8.1 常见故障速查

表：常见故障速查表

| 现象 | 可能原因 | 诊断步骤 | 处置 |
|---|---|---|---|
| 控制面启动失败 `store=memory 不支持多副本` | `replicas>1` 但 `store=memory` | 查启动日志 | 改 `--store=mysql` |
| 控制面启动失败 `生产模式必须配置 TLS` | `--production=true` 但 `--tls-cert` 为空 | 查启动日志 | 配置 TLS 证书或关闭 `--production` |
| 控制面启动失败 `jwt-secret 长度不足` | JWT 密钥 <32 字节 | 查启动日志 | `openssl rand -hex 32` 重新生成 |
| Agent 注册失败 `connection refused` | 控制面不可达 | `nc -zv <cp> 8080` | 检查控制面状态/网络/防火墙 |
| Agent 注册失败 `signature verification failed` | `--grpc-require-signature=true` 但 agent 未配置签名密钥 | 查 agent 日志 | 配置 `--grpc-signature-key` 一致密钥 |
| 任务持续 `pending` | 无 agent 在线或 worker 池满 | 查 `opsmesh_agents_total` / `opsmesh_task_queue_depth` | 扩容 agent 或调大 `--worker-concurrency` |
| 任务 `failed` 重试达上限 | agent 执行失败 | 查任务结果日志 | 修复命令/环境后重投 |
| 用户登录 401 | JWT 密钥不一致（多副本） | 查各副本 `OPSMESH_JWT_SECRET` | 统一密钥后重启 |
| 用户登录后立即掉线 | `--cookie-secure=true` 但走 HTTP | 查请求协议 | 改走 HTTPS（控制面配 `--tls-cert/--tls-key`，`--http-tls=auto/on`）或确认上游反代已终止 TLS |
| 浏览器访问 `http://<cp>:8080` 报 `Client sent an HTTP request to an HTTPS server` | 控制面已按 `--http-tls=auto` 以 HTTPS 提供 Web/REST | 查启动日志 `scheme=https` | 改用 `https://` 访问；或确需明文则设 `--http-tls=off`（须有上游终止 TLS） |
| 启用 HTTPS 后健康检查/探针失败 | 探针为旧版固定 `http://`（`--health` 已自适应两种协议） | 查探针命令 | 用 `opsmesh --health`（自动适配），或把探针 scheme 改为 HTTPS |
| MySQL 连接耗尽 | 连接池太小或慢查询堆积 | `SHOW PROCESSLIST` | 调大连接池/优化慢查询 |
| 备份 Job 失败 | MySQL 不可达或 PVC 满 | `kubectl logs job/<name>` | 修 MySQL/扩 PVC |

### 8.2 诊断步骤通用流程

图：故障诊断通用流程图

```
故障现象
   │
   ▼
┌─────────────────────────┐
│ 1. 控制面健康？           │ ── 否 ──→ 查控制面 Pod/进程/日志
│    curl /healthz         │
└─────────────────────────┘
   │ 是
   ▼
┌─────────────────────────┐
│ 2. MySQL 可连？           │ ── 否 ──→ 查 MySQL Pod/DSN/网络
│    控制面日志无 dial 错误  │
└─────────────────────────┘
   │ 是
   ▼
┌─────────────────────────┐
│ 3. Redis 可连？           │ ── 否 ──→ 查 Redis Pod/地址/网络
│    控制面日志无 dial 错误  │
└─────────────────────────┘
   │ 是
   ▼
┌─────────────────────────┐
│ 4. Agent 在线？           │ ── 否 ──→ 查 agent Pod/日志/网络
│    opsmesh_agents_total  │
└─────────────────────────┘
   │ 是
   ▼
┌─────────────────────────┐
│ 5. 任务正常调度？         │ ── 否 ──→ 查队列/worker/租约
│    opsmesh_task_queue_depth │
└─────────────────────────┘
   │ 是
   ▼
┌─────────────────────────┐
│ 6. 业务侧问题             │ ──→ 查具体 API/任务/告警
└─────────────────────────┘
```

### 8.3 控制面故障

#### 8.3.1 主副本故障

控制面多副本 + leader 选举（`leaderTTLSec=15`），主副本故障自动切换：

命令示例：控制面主副本故障处置

```bash
# 1) 确认 leader 已切换
kubectl logs -n opsmesh deploy/opsmesh-controlplane --tail=50 | grep -iE "leader|elect"

# 2) 确认副本数符合预期
kubectl get deploy opsmesh-controlplane -n opsmesh -o jsonpath='{.status.readyReplicas}'

# 3) 若未自动切，强制重启故障 Pod
kubectl delete pod -n opsmesh <faulty-controlplane-pod>
```

预期 RTO ≤ 15s（leader TTL）。详见 [dr-runbook.md 第5.1节](./dr-runbook.md#51-控制面主副本故障)。

#### 8.3.2 全副本故障

控制面无状态，K8s 自动重调度：

```bash
kubectl rollout restart deploy/opsmesh-controlplane -n opsmesh
kubectl rollout status deploy/opsmesh-controlplane -n opsmesh
```

预期 RTO ≤ 2min。详见 [dr-runbook.md 第5.1节](./dr-runbook.md#51-控制面主副本故障)。

### 8.4 MySQL 故障

详见 [dr-runbook.md 第5.2节](./dr-runbook.md#52-mysql-单点故障)。按 PVC 是否存活分流：

```bash
# 1) 诊断 PVC 状态
kubectl get pvc -n opsmesh -l app.kubernetes.io/component=mysql
kubectl get pvc opsmesh-mysql-backup -n opsmesh

# 2a) PVC data 还在：直接重启 StatefulSet
kubectl rollout restart statefulset opsmesh-mysql -n opsmesh

# 2b) PVC data 丢失：走全量恢复流程（见第6.2节）
```

### 8.5 Agent 失联

单台 agent 失联不影响平台和其他 agent。详见 [dr-runbook.md 第5.3节](./dr-runbook.md#53-agent-失联)。

```bash
# 查失联 agent
kubectl get pods -n opsmesh -l app.kubernetes.io/component=agent --field-selector status.phase!=Running

# 节点级故障：K8s 重调度 DaemonSet 自动恢复
# 节点存活但 agent 异常：kubectl delete pod <agent-pod> 触发重建
```

失联期间该节点任务置 `failed`（租约超期回收），可在 agent 恢复后手动重投。

### 8.6 全中心灾难

详见 [dr-runbook.md 第5.4节](./dr-runbook.md#54-全中心灾难切换到灾备中心)。预期 RTO ≤ 4h。

### 8.7 恢复后验证

表：恢复后验证项

| 验证项 | 命令 | 期望 |
|---|---|---|
| 控制面健康 | `curl http://<cp>:8080/healthz` | `ok` |
| gRPC 端口 | `nc -zv <cp> 9090` | succeeded |
| MySQL 连接 | 控制面日志无 `dial tcp ...:3306` 错误 | 无错误 |
| Agent 在线数 | 仪表盘设备页 / `opsmesh_agents_total` | 与故障前一致 |
| 任务可下发 | 下发 `echo ok` 测试任务 | 成功执行 |
| 审计留痕 | 查审计表最近恢复后记录 | 恢复操作有记录 |

---

## 第9章 安全运维

### 9.1 证书续期

#### 9.1.1 查看证书有效期

命令示例：查看证书有效期

```bash
# gRPC TLS 证书
openssl x509 -in /etc/opsmesh/tls/server.crt -noout -dates

# K8s Secret 证书
kubectl get secret opsmesh-tls -n opsmesh -o jsonpath='{.data.tls\.crt}' \
  | base64 -d | openssl x509 -noout -dates
```

#### 9.1.2 自动续期（cert-manager）

```yaml:tls-secret.yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: opsmesh-tls
  namespace: opsmesh
spec:
  secretName: opsmesh-tls
  duration: 2160h        # 90 天
  renewBefore: 360h      # 提前 15 天续期
  issuerRef:
    name: letsencrypt-prod
    kind: ClusterIssuer
  dnsNames:
    - opsmesh.example.com
```

#### 9.1.3 手动续期

命令示例：手动续期证书

```bash
# 1) 生成新证书（Let's Encrypt / 企业 PKI）
certbot certonly --standalone -d opsmesh.example.com

# 2) 更新 K8s Secret
kubectl create secret tls opsmesh-tls \
  --cert=/etc/letsencrypt/live/opsmesh.example.com/fullchain.pem \
  --key=/etc/letsencrypt/live/opsmesh.example.com/privkey.pem \
  -n opsmesh --dry-run=client -o yaml | kubectl apply -f -

# 3) 触发控制面重启（若未启用 --tls-watch）
kubectl rollout restart deploy/opsmesh-controlplane -n opsmesh
```

#### 9.1.4 TLS 证书热重载

启用 `--tls-watch=true` 后，fsnotify 监听证书文件变更，自动重载无需重启：

```bash
./opsmesh --mode=controlplane \
  --tls-cert=/etc/opsmesh/tls/server.crt \
  --tls-key=/etc/opsmesh/tls/server.key \
  --tls-watch
```

### 9.2 密钥轮换

#### 9.2.1 JWT 密钥轮换

> **注意**：轮换 JWT 密钥会导致所有已签发 token 失效，用户须重新登录。

命令示例：JWT 密钥轮换

```bash
# K8s：删除旧 Secret 后 helm upgrade 重新生成
kubectl delete secret opsmesh-secret -n opsmesh
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set controlplane.jwtSecret=$(openssl rand -hex 32) \
  -f deploy/helm/opsmesh/values-production.yaml

# systemd：修改环境变量后重启
NEW_SECRET=$(openssl rand -hex 32)
sed -i "s/^OPSMESH_JWT_SECRET=.*/OPSMESH_JWT_SECRET=${NEW_SECRET}/" /etc/opsmesh/opsmesh-controlplane.env
systemctl restart opsmesh-controlplane
```

#### 9.2.2 provision-secret 轮换

```bash
kubectl delete secret opsmesh-secret -n opsmesh
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set controlplane.provisionSecret=$(openssl rand -hex 32) \
  -f deploy/helm/opsmesh/values-production.yaml
```

#### 9.2.3 kubeconfig 加密密钥轮换

> **注意**：轮换 `--encryption-key` 前须重新加密所有 kubeconfig，否则旧数据无法解密。

```bash
NEW_KEY=$(openssl rand 32 | base64)
# 1) 用旧密钥解密所有 kubeconfig
# 2) 用新密钥重新加密
# 3) 更新配置并重启
export OPSMESH_ENCRYPTION_KEY=${NEW_KEY}
systemctl restart opsmesh-controlplane
```

#### 9.2.4 agent 签名密钥（per-agent）轮换与迁移

P1-2 起每台 agent 应持有**独立**的 HMAC 签名密钥（`agents.secret`），控制面验签时
**per-agent 优先、`--grpc-signature-key` 兜底**。预共享密钥是全舰队共用凭据（单机泄漏即全舰队可冒充），
仅作为过渡兜底保留。

**从预共享迁移到 per-agent（推荐，无需停机）**：

```bash
# 1) agent 侧去掉 --grpc-signature-key（它是最高优先级，留着就永远不会启用 per-agent 密钥）
#    同时确保控制面保留 --grpc-signature-key ——迁移期作为兜底，避免老 agent 掉线
# 2) 控制面为设备签发一次性 install token（15 分钟有效）
TOKEN=$(curl -s -X POST https://<cp>:8080/api/v1/devices/<deviceID>/provision \
  -H "Authorization: Bearer <admin-jwt>" | jq -r .installToken)
# 3) 写入 agent 数据目录并重启（install.token 文件优先于 --install-token 参数）
printf '%s' "$TOKEN" > <data-dir>/install.token && chmod 600 <data-dir>/install.token
systemctl restart opsmesh-agent
# 4) 校验：注册日志应出现 keySource=register-response，且 agent.key 被写入（0600）
journalctl -u opsmesh-agent -n 20 | grep '注册成功'
ls -l <data-dir>/agent.key
```

**轮换现有 per-agent 密钥**：同上述第 2~3 步（重新 provision 签发新 token → 重启 agent）。
agent 收到新密钥后会**覆盖** `<data-dir>/agent.key`，旧密钥即刻失效（无需在库内手工改 secret）。

**收敛判定与告警**：迁移完成后
`opsmesh_agent_signing_key_source_total{source="fleet"}` 应停止增长；若 30 分钟内仍有 fleet 计数，
触发 `OpsMeshAgentFleetKeyInUse`（见 §11.4）。全部收敛后即可移除控制面的 `--grpc-signature-key`。

> 注意：**不要删除** agent 侧的 `<data-dir>/install.token`。install token 是一次性的，重启后 agent 会重放
> 已消费的 token；控制面据此识别「已知 agent 重注册」并沿用库内租户（不下发新密钥），
> agent 继续使用本地 `agent.key`。删除该文件会让「重启后重注册」退化为无令牌路径
> （旧版本控制面会因此拒绝）。

### 9.3 安全审计

#### 9.3.1 审计日志

OpsMesh 控制面记录所有关键操作到审计表（用户/租户/操作/时间/IP）。查询：

命令示例：审计日志查询

```bash
# 查询最近 24 小时审计记录
curl "$CP/api/v1/audit?since=24h" -H "$AUTH" -H "X-Tenant-ID: $TENANT"

# 按用户查询
curl "$CP/api/v1/audit?user=alice&limit=100" -H "$AUTH" -H "X-Tenant-ID: $TENANT"
```

#### 9.3.2 审计项

- 用户登录/登出/失败登录
- 用户创建/修改/禁用/审批
- 租户创建/配额调整
- 设备纳管/退役
- 任务下发/取消
- 配置变更
- API 调用（含 4xx/5xx）

#### 9.3.3 合规审计

定期导出审计日志归档（导出为 **JSON 数组**，非 CSV——便于外部工具直接消费与二次校验）：

```bash
# 导出最近 30 天审计日志（返回 JSON 数组）
curl "$CP/api/v1/audit/export?since=720h" \
  -H "$AUTH" -H "X-Tenant-ID: $TENANT" \
  -o audit-$(date +%Y%m%d).json
```

#### 9.3.4 审计链完整性校验（P1-3 防篡改）

审计行写入时串联成 SHA-256 哈希链（`entry_hash = sha256(prev_hash ‖ 各字段长度前缀拼接)`），任何对历史行的改写/删除都能被定位。校验方式：

```bash
# 校验最近 1000 行（默认 1000，上限 10000）；200=自洽，409=发现不一致，501=后端不支持
curl -i "$CP/api/v1/audit/verify?limit=1000" \
  -H "$AUTH" -H "X-Tenant-ID: $TENANT"
```

判读与处置：

| 响应 | 含义 | 处置 |
|---|---|---|
| `200` + `ok=true` | 窗口内逐行自洽，链头与在线最新链式行一致 | 正常。注意租户视角看不到其他租户行内容，`tailCovered=false` 表示窗口未覆盖链尾（属正常，非失败） |
| `409` + `ok=false` | 发现不一致，`firstBadID`/`reason` 指出首个坏行 | 立即保全证据（`mysqldump` 导出 `audit_log` + binlog）、核查 DBA 操作与数据库账号权限，按安全事件流程上报 |
| `501` | 后端不支持（内存存储 / 老库未应用迁移 019） | 查 `SELECT MAX(version) FROM schema_migrations` 是否为 19；生产必须用 SQL 后端 |
| `500` | 探测本身失败（DB 故障） | 查控制面日志 `audit.verifyChain` 的原始错误 |

自动化：leader 每 60s 归档 + 自检一次，结果写入 `opsmesh_audit_chain_ok` / `_supported` / `_checked_rows` / `_checks_total`（见 §4.1）。**务必启用告警规则 `OpsMeshAuditChainBroken`**（`opsmesh_audit_chain_supported == 1 and opsmesh_audit_chain_ok == 0`）与 `OpsMeshAuditChainCheckStale`（15 分钟内自检次数不增长），否则「链断了没人知道」。

保留与归档：超过 `AUDIT_RETENTION_DAYS`（默认 180 天）的行由 leader 搬入 `audit_log_archive`（保留同样的 `prev_hash`/`entry_hash` 列），并从在线表删除；`audit_archive_meta` 记录归档边界哈希，跨归档边界仍可校验链接连续性。人工核查：

```sql
-- 链头（在线链尾）与归档边界
SELECT * FROM audit_chain_head;
SELECT * FROM audit_archive_meta;
-- 未纳入链的历史行（迁移 019 之前写入）
SELECT COUNT(*) FROM audit_log WHERE entry_hash IS NULL OR entry_hash='';
```

> 诚实边界：链为无密钥 SHA-256 链，可发现局部篡改/删除，**无法**对抗「全链重写」。对抗全链重写需把链头定期锚定到外部不可变存储（WORM/S3 对象锁）。详见 [security-mechanism.md §7.7](./security-mechanism.md)。

### 9.4 渗透测试

#### 9.4.1 测试前检查

- [ ] 测试环境与生产隔离
- [ ] 已获书面授权
- [ ] 备份已完成
- [ ] 监控告警已配置（异常登录/批量请求）

#### 9.4.2 测试重点项

- 鉴权绕过（缺失 `X-Tenant-ID` 头）
- 越权访问（跨租户数据访问）
- SSRF（webhook URL 内网访问）
- 命令注入（agent shell 任务）
- 路径遍历（agent 文件任务）
- JWT 伪造/篡改
- SQL 注入
- XSS（仪表盘输入）

#### 9.4.3 测试后处置

- 修复发现的所有漏洞
- 复测验证修复有效
- 更新安全文档
- 归档测试报告

### 9.5 双因素认证（2FA/TOTP，opt-in）

> 落地：2026-12（B1 P0，等保 B1 准入项）。实现权在 **auth-svc**（`services/auth-svc/internal/http/gateway_totp.go` + `pkg/totp`，RFC 6238，stdlib-only）；控制面只做透传/代理与审计（`internal/controlplane/auth_totp.go`）。

**适用面（重要）**：TOTP 只作用于 **auth-svc 轨**的用户（`AUTH_SVC_HTTP_ENABLED=true` 的用户中心，含切流名册用户）。控制面**本地轨**用户不提供 TOTP（本地 `store.User` 无 totp 字段，登录路径零改动）——双轨语义如实，勿对本地用户宣传已支持 2FA。

#### 9.5.1 启用方式（用户自助）

1. 登录后（持有会话）调用 `POST /api/v1/auth/2fa/enroll` → 返回一次性 `otpauthUri`（扫码）与 `secret`（手动录入）。密钥落入 pending 位，**此时未启用**。
2. 认证器出码后 `POST /api/v1/auth/2fa/activate {code}` → 验码通过才置 `totp_enabled=1`。
3. 此后登录：口令正确时不再直接发会话，而是 `403 + {2faRequired:true, challengeToken}`（挑战 TTL 120s、单次有效），凭认证器当前码 `POST /api/v1/auth/2fa/verify {challengeToken, code}` 换会话（响应形状与登录成功一致：双 HttpOnly Cookie + user 体）。

#### 9.5.2 端点清单（auth-svc 实现；控制面同名路径为转发代理）

| 方法 | 路径 | 权限 | 说明 |
|---|---|---|---|
| POST | `/api/v1/auth/2fa/enroll` | 登录态（self） | 生成密钥落 pending，返回一次性 otpauth URI；已启用时 409 |
| POST | `/api/v1/auth/2fa/activate` | 登录态（self） | 提交一个有效码才激活 |
| POST | `/api/v1/auth/2fa/disable` | 登录态（self：password+code）或 `user:write`（管理员，body `{userID}`） | 自拆需双因子完整；管理员为救援通道，动作写审计 |
| POST | `/api/v1/auth/2fa/verify` | 一次性挑战 token | 挑战 + TOTP 码换会话；错码计入账号锁定计数 |

控制面侧行为：名册用户的 login 响应（含 403 挑战）字节级透传；`/api/v1/auth/2fa/verify` 恒转发签发侧；enroll/activate/disable 按名册转发并在 2xx 后补 `user_2fa_enroll/activate/disable` 审计事件。未配置 `AUTH_SVC_URL` + `AUTH_SVC_PROXY_ENABLED=true` 时这些端点如实返回 501（不伪造结果）。

#### 9.5.3 安全注意

- 密钥（base32, 160-bit CSPRNG）只在 enroll 响应出现一次，此后任何接口不回传；`store.User` 上带 `json:"-"`，响应白名单永不透出。
- 挑战 token 存储侧只存 SHA-256 哈希；**单次有效**（消费即删）且先消费后验码——错一次即作废，在线爆破面被压到"每次密码验证一发"，verify 错码还会计入 loginGuard 账号失败计数（触锁同登录失败）。
- 算法参数：SHA1 / 30s 步长 / 6 位 / ±1 步窗口（RFC 6238 §5.1 默认，与主流认证器出厂一致）；比较走 `crypto/subtle` 恒定时间路径。
- 认证器丢失：管理员凭 `user:write` 调 `/2fa/disable {userID}` 解锁（审计留痕）；该通道是设计内的救援出口，请配合用户身份核验流程使用。
- 前端：登录页已接 2FA 输码分支（`web/enterprise/src/views/LoginView.vue` + `web/enterprise/src/stores/auth.js`）；设置页的 enroll/activate/disable UI 为待接项（API 已在 `web/enterprise/src/api/auth.js` 备好）。

---

## 第10章 巡检 SOP

### 10.1 日常巡检（每日）

表：日常巡检项

| 巡检项 | 命令 | 期望 | 异常处置 |
|---|---|---|---|
| 控制面健康 | `curl http://<cp>:8080/healthz` | `ok` | 查日志/重启 |
| 控制面副本数 | `kubectl get deploy opsmesh-controlplane -n opsmesh` | readyReplicas=期望 | 查 Pod 状态 |
| Agent 在线数 | `curl http://<cp>:9091/metrics \| grep opsmesh_agents_total` | 与期望一致 | 查 agent Pod/网络 |
| MySQL 健康 | `kubectl exec opsmesh-mysql-0 -- mysqladmin ping` | alive | 查 MySQL 状态 |
| 备份 Job 成功 | `kubectl get jobs -n opsmesh -l app.kubernetes.io/component=mysql-backup` | 最近 25h 内有成功 | 手动触发/排查 |
| 任务队列深度 | `curl http://<cp>:9091/metrics \| grep opsmesh_task_queue_depth` | <100 | 扩容 agent/查阻塞 |
| 任务失败率 | `rate(opsmesh_tasks_total{status="failed"}[5m]) / rate(opsmesh_tasks_total[5m])` | <30% | 查任务日志 |
| 告警通知 | 查告警渠道 | 无未确认 critical 告警 | 处置告警 |

### 10.2 周巡检

表：周巡检项

| 巡检项 | 命令 | 期望 | 异常处置 |
|---|---|---|---|
| 备份 PVC 容量 | `kubectl get pvc opsmesh-mysql-backup -n opsmesh` | 已用 <80% | 扩容/清理 |
| MySQL 数据卷容量 | `kubectl get pvc -n opsmesh -l app.kubernetes.io/component=mysql` | 已用 <80% | 扩容 |
| MySQL 慢查询 | 查 slow.log | 无新增高频慢查询 | 优化索引/SQL |
| Redis 内存 | `redis-cli INFO memory` | used_memory <80% maxmemory | 扩容/清理 |
| 控制面资源使用 | `kubectl top pod -n opsmesh -l app.kubernetes.io/component=controlplane` | CPU/内存 <80% | 扩容/调优 |
| 证书有效期 | `openssl x509 -in server.crt -noout -dates` | 剩余 >30 天 | 续期 |
| 审计日志归档 | 导出本周审计 | 成功 | 排查 |
| 告警规则评估 | Prometheus UI | 无规则异常 | 修复规则 |

### 10.3 月巡检

表：月巡检项

| 巡检项 | 方法 | 期望 | 异常处置 |
|---|---|---|---|
| 备份可恢复性演练 | 见 [dr-runbook.md 第6.2节](./dr-runbook.md#62-演练步骤) | 灌库成功，行数一致 | 排查备份/恢复流程 |
| MySQL 容量趋势 | 对比本月与上月 | 增长 <20% | 归档/扩容 |
| 用户/租户清单 | 导出用户/租户列表 | 无异常账号 | 清理 |
| 配额使用率 | 查各租户配额 | 无超额/接近上限 | 调整配额 |
| 安全配置审计 | 对照生产检查清单 | 全部符合 | 修复 |
| 日志归档 | 归档本月日志 | 成功 | 排查 |
| 漏洞扫描 | CVE 扫描镜像/依赖 | 无高危 | 升级 |
| 性能基线 | 记录本月 P95/P99 延迟 | 与上月持平或下降 | 调优 |

### 10.4 年度审计

表：年度审计项

| 审计项 | 方法 | 期望 |
|---|---|---|
| 全中心切换演练 | 见 [dr-runbook.md 第5.4节](./dr-runbook.md#54-全中心灾难切换到灾备中心) | RTO ≤4h，数据一致 |
| 渗透测试 | 第三方安全团队 | 无高危漏洞 |
| 合规审计 | 等保三级/ISO 27001 | 全项符合 |
| 灾备预案评审 | 评审 dr-runbook | 流程可行 |
| 容量规划评审 | 预测下一年容量 | 资源充足 |
| 安全培训 | 全员安全意识培训 | 完成 |
| 密钥全量轮换 | JWT/provision/encryption 全轮换 | 完成 |
| 证书全量续期 | TLS/联邦证书全续期 | 完成 |

---

### 10.5 支持端点（版本 / 配置转储 / 诊断包）

P1-6 补齐的远程排障面。目的：客户现场无需 SSH + 读源码即可回答「跑的是哪个构建、
生效配置是什么、现在健康吗」。

| 端点 | 鉴权 | 内容 | 说明 |
|---|---|---|---|
| `GET /version` | 无（与 `/healthz` 同级） | 版本、提交、构建时间、Go 版本、OS/ARCH、uptime、VCS 元信息 | 只含构建事实，不含配置/租户/主机信息 |
| `GET /api/v1/admin/config` | `diagnostics:dump` | **脱敏后**的生效配置（按 runtime/store/auth/tls/secrets/discovery/agent/observability/limits 分组） | 敏感项只出 `*Configured: true\|false`；URL 类字段剥除 userinfo 与查询串 |
| `POST /api/v1/admin/loglevel` | `diagnostics:execute` | 运行期改日志级别：`{"level":"debug"}` | 免重启——重启会改变被观察状态（连接/leader/计数器归零）。权限与 config 刻意分离：现场运维可提级别，但看不到配置转储。非法值 → 400 且**不改动当前级别** |
| `GET /api/v1/admin/diagnostics` | `diagnostics:dump` | zip：`README.txt` `version.json` `config.json` `health.json` `metrics.txt` `goroutines.txt` | goroutine 用聚合形态（debug=1）并截断到 512KB，防大集群把包撑爆 |

**权限说明（重要）**：`diagnostics:dump` 刻意**不以 `:read` 结尾**。角色权限派生规则会把
所有 `*:read` 自动授予 `viewer`，若命名为 `diagnostics:read`，只读用户就能拉走配置转储。
当前该权限仅 `admin` 持有。

**脱敏是白名单式的**：实现只列明确允许的配置项，敏感字段一律不落值。因此给 `Config`
新增字段时，它**默认不会出现在转储里**（失效方向是"看不到"而非"泄漏"）。
回归断言：`internal/controlplane/support_endpoints_test.go` 用哨兵值 + 全字符串搜索，
任一枚哨兵出现在响应中即测试失败。

**版本注入的可验证性**：`/version` 的 `version` 字段来自构建期 `-ldflags -X`。
注意 `-X` 的包路径**必须是模块路径** `github.com/Levango7/OpsMesh/internal/version`；
写成 `opsmesh/internal/version` 时链接器**静默忽略**（构建成功、产物照跑、版本恒为默认值）。
`deploy/scripts/verify-runtime.sh` 第 15 节对此有黑盒断言（比对 `.env` 的 `OPSMESH_VERSION`）。

**日志级别实操**：

```bash
# 现场打开 agent 调试日志（任务生命周期两条 DEBUG：开始执行 / 执行结束）
docker compose -f deploy/docker/docker-compose.prod.yml up -d --no-build   --scale opsmesh-agent=0        # agent 通常装在被管主机上，见下

# 被管主机上的 agent
OPSMESH_LOG_LEVEL=debug ./opsmesh --mode=agent --control-addr=https://cp:8080 ...
# 排障结束后务必改回 info：DEBUG 日志量级显著上升
```

## 第11章 升级指南

### 11.1 版本升级步骤

#### 11.1.1 升级前准备

- [ ] 阅读目标版本 `CHANGELOG.md`，确认无 breaking change
- [ ] 在测试环境完整升级一次，验证业务正常
- [ ] 备份 MySQL（见第6.1节）
- [ ] 备份 Helm values：`helm get values opsmesh -n opsmesh > opsmesh-values-backup.yaml`
- [ ] 通知业务方升级窗口
- [ ] 确认回滚方案（见第11.2节）

#### 11.1.2 K8s 升级

命令示例：K8s 升级 OpsMesh

```bash
# 1) 更新镜像 tag
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set controlplane.image.tag=<new-version> \
  --set agent.image.tag=<new-version> \
  -f deploy/helm/opsmesh/values-production.yaml

# 2) 观察滚动状态
kubectl rollout status deploy/opsmesh-controlplane -n opsmesh
kubectl rollout status daemonset/opsmesh-agent -n opsmesh

# 3) 验证
curl http://<cp>:8080/healthz
kubectl get pods -n opsmesh
```

#### 11.1.3 systemd 升级

命令示例：systemd 升级

```bash
# 1) 备份旧二进制
cp /usr/local/bin/opsmesh /usr/local/bin/opsmesh.bak

# 2) 替换新二进制
install -m 0755 opsmesh-new /usr/local/bin/opsmesh

# 3) 重启
systemctl restart opsmesh-controlplane
systemctl status opsmesh-controlplane

# 4) 验证
curl http://localhost:8080/healthz
```

#### 11.1.4 Docker Compose 升级

```bash
cd deploy/docker
# 1) 拉取/构建新镜像（--no-build 表示复用本地已构建镜像）
./scripts/deploy.sh up -y
# 2) 冒烟 + 断言（含审计链、迁移版本、租户隔离等 86 项）
bash ../scripts/verify-runtime.sh
```

两个易踩的坑（脚本已处理，手工升级时需注意）：

- **告警规则必须热加载**：`alerts.yml` 以 bind mount 注入，容器未重建时 Prometheus **不会**自动重读文件，
  升级后新告警规则静默不生效。`deploy.sh up` 会在 Prometheus 就绪后自动 `POST /-/reload`；
  手工升级时需自行执行：
  `docker compose exec -T prometheus wget -qO- --post-data='' http://127.0.0.1:9090/-/reload`
  （依赖 `--web.enable-lifecycle`，已在本仓库 compose 中开启）。
- **控制面 command 是整体替换语义**：`docker-compose.prod-proxy.yml` overlay 需与 `docker-compose.prod.yml`
  保持参数一致，新增启动参数时两处都要改（`validate-deploy-assets.sh` 有对齐门禁）。

### 11.2 回滚
#### 11.2.1 K8s 回滚

命令示例：K8s 回滚

```bash
# 1) 回滚 Helm release
helm rollback opsmesh <previous-revision> -n opsmesh

# 2) 或回退镜像 tag
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set controlplane.image.tag=<old-version> \
  --set agent.image.tag=<old-version> \
  -f deploy/helm/opsmesh/values-production.yaml

# 3) 若涉及数据库 schema 变更，须从备份恢复（见第6.2节）
```

#### 11.2.2 systemd 回滚

```bash
# 1) 恢复旧二进制
cp /usr/local/bin/opsmesh.bak /usr/local/bin/opsmesh

# 2) 重启
systemctl restart opsmesh-controlplane
```

#### 11.2.3 数据库回滚

若升级涉及 schema 变更且无法向后兼容，须从升级前备份恢复：

```bash
# 见第6.2节 MySQL 全量恢复流程
```

### 11.3 兼容性检查

#### 11.3.1 版本兼容矩阵

升级前查阅 `CHANGELOG.md` 确认：

- 控制面与 agent 版本兼容性（通常控制面 >= agent 版本）
- API 版本兼容性（`/api/v1/` 是否有 breaking change）
- 配置 flag 兼容性（是否有 flag 被移除/重命名）
- 数据库 schema 兼容性（是否需要迁移）

#### 11.3.2 灰度升级

大规模集群建议灰度升级：

```bash
# 1) 先升级一个 agent 副本（修改 DaemonSet 的 nodeSelector 限定到测试节点）
kubectl patch daemonset opsmesh-agent -n opsmesh --type=json \
  -p='[{"op":"add","path":"/spec/template/spec/nodeSelector","value":{"opsmesh-test":"true"}}]'

# 2) 观察测试 agent 工作正常

# 3) 全量升级
helm upgrade opsmesh ./deploy/helm/opsmesh -n opsmesh \
  --set agent.image.tag=<new-version> \
  -f deploy/helm/opsmesh/values-production.yaml
```

### 11.4 agent 签名 v1→v2 的升级顺序（P1-2，**顺序不可颠倒**）

自 P1-2 起，agent→控制面的 gRPC HMAC 签名从「只签时间戳+身份」升级为「**覆盖请求载荷**」：

```
v1（旧）：HMAC-SHA256(secret, timestamp + identity)
v2（新）：HMAC-SHA256(secret, "v2\n" + timestamp + "\n" + identity + "\n" + payloadDigest)
payloadDigest = hex(sha256(protojson(payload)))
```

新控制面**同时接受** v1 与 v2（收到 v1 会打有界 WARN 并计入 `opsmesh_agent_signature_verifications_total{alg="v1"}`），
旧控制面**只认** v1。因此升级/回滚方向被唯一确定：

| 动作 | 顺序 | 原因 |
|---|---|---|
| **升级** | **先控制面，后 agent** | 新控制面兼容 v1，旧 agent 不受影响；若反过来先升 agent，新 agent 只发 v2，旧控制面全部拒绝 → 全舰队失联 |
| **回滚** | **先 agent，后控制面** | 新 agent 兼容不了旧控制面的 v1-only 校验；先把 agent 退回 v1，再退控制面 |

判定混合窗口是否结束（是否还有 agent 未升级）：

```bash
# v1/ok 归零 → 全部 agent 已发出过 v2 签名（v1 有 15 分钟内的签名流量，短窗口 rate 即可）
docker compose exec -T prometheus wget -qO- 'http://127.0.0.1:9090/api/v1/query?query=opsmesh_agent_signature_verifications_total' \
  | grep -o '"alg":"v1","result":"ok","value":\[[^]]*\]' || echo "v1 已归零"
```

配套告警（`deploy/monitoring/prometheus-alerts.yml`，随 `deploy.sh up` 热加载）：

| 告警名 | 表达式 | 含义 |
|---|---|---|
| `OpsMeshAgentSignatureRejected` | `rate(opsmesh_agent_signature_verifications_total{result="rejected"}[5m]) > 0` / `for: 10m` | 有 agent 签名被拒（密钥不一致/伪造/时钟漂移） |
| `OpsMeshAgentSignatureLegacyAlg` | `rate(...{alg="v1",result="ok"}[10m]) > 0` / `for: 30m` | 混合窗口未收敛：仍有 agent 在用 v1 签名 |
| `OpsMeshAgentFleetKeyInUse` | `rate(opsmesh_agent_signing_key_source_total{source="fleet"}[10m]) > 0` / `for: 30m` | 仍在用舰队级预共享密钥验签（per-agent 密钥未生效） |

**密钥来源与轮换**：见 §9.2.4。**环境变量隔离**：本版本起任务子进程只继承白名单环境变量
（`PATH`/`HOME`/`USER`/`SHELL`/`TZ`/`TMPDIR` + Windows 系统变量 + `LC_*`），
agent 自身的 `OPSMESH_GRPC_SIGNATURE_KEY` 等不再泄露给任务脚本；**若既有作业脚本依赖某个自定义环境变量，
须在脚本内显式 `export`**，否则升级后该变量为空。

---

## 第12章 性能调优

### 12.1 Go runtime 调优

#### 12.1.1 GOMAXPROCS

Go runtime 默认 `GOMAXPROCS=runtime.NumCPU()`，容器环境下由 cgroup CPU quota 决定。一般无需手动调整。

如需显式设置：

```bash
export GOMAXPROCS=4
```

#### 12.1.2 GC 调优

```bash
# 减少 GC 频率（吞吐优先，内存换吞吐）
export GOGC=200    # 默认 100，调大减少 GC 频率

# 或关闭 GC（仅短生命周期进程）
export GOGC=off
```

#### 12.1.3 内存限制

K8s 容器内存 limit 会自动设置 Go runtime memory limit（Go 1.19+）。控制面建议：

```yaml
controlplane:
  resources:
    requests:
      memory: 512Mi
    limits:
      memory: 2Gi    # 建议 limits = 4 * requests
```

### 12.2 数据库调优

#### 12.2.1 连接池

控制面通过 `--mysql-dsn` 配置连接池，DSN 参数：

```text
opsmesh:pass@tcp(mysql:3306)/opsmesh?parseTime=true&maxOpenConns=100&maxIdleConns=20&connMaxLifetime=5m
```

| 参数 | 建议 | 说明 |
|---|---|---|
| `maxOpenConns` | 50-200 | 最大连接数，按副本数 × 副本数核算 |
| `maxIdleConns` | 10-50 | 空闲连接数 |
| `connMaxLifetime` | 5m | 连接最大生命周期 |

#### 12.2.2 InnoDB 调优

```ini
# /etc/mysql/conf.d/opsmesh.cnf
[mysqld]
innodb_buffer_pool_size = 2G        # 物理内存 50-70%
innodb_log_file_size = 256M
innodb_flush_log_at_trx_commit = 1
innodb_flush_method = O_DIRECT
innodb_io_capacity = 2000           # SSD
innodb_io_capacity_max = 4000
query_cache_size = 0                # MySQL 8 已移除 query cache
max_connections = 500
thread_cache_size = 50
table_open_cache = 4000
```

#### 12.2.3 索引优化

定期分析慢查询日志，对高频查询建索引：

```sql
-- 查询缺失索引的表
SELECT * FROM sys.schema_missing_indexes;

-- 查询冗余索引
SELECT * FROM sys.schema_redundant_indexes;
```

### 12.3 Redis 调优

#### 12.3.1 内存配置

```ini
# /etc/redis/redis.conf
maxmemory 1gb
maxmemory-policy allkeys-lru    # LRU 淘汰
```

#### 12.3.2 持久化

```ini
# RDB 快照（默认）
save 900 1
save 300 10
save 60 10000

# AOF（更可靠，性能略降）
appendonly yes
appendfsync everysec
```

#### 12.3.3 连接池

控制面 Redis 连接池通过 `go-redis` 内部管理，默认 10 倍 CPU 数。如需调优：

> **注意**：当前版本未暴露 Redis 连接池参数 flag，由代码默认值控制。如需调优需修改源码。

### 12.4 控制面调优

#### 12.4.1 任务调度参数

表：任务调度调优参数

| 参数 | 默认 | 调优建议 | 说明 |
|---|---|---|---|
| `--task-lease-sec` | 300 | 长任务调大（600+） | 租约过短导致误重调度 |
| `--task-max-retries` | 3 | 按业务容错调整 | 过大浪费资源 |
| `--leader-ttl-sec` | 15 | 网络抖动环境调大（30） | TTL 过短误切主 |
| `--leader-tick-sec` | 5 | ttl 的 1/3 | 续租频率 |
| `--archive-age-min` | 1440 | 按设备管理策略调整 | 自动归档阈值 |

#### 12.4.2 限流与熔断

```bash
# 控制面 API 限流（req/s/IP）。生产模式未显式设置时默认 200（代码侧兜底），此处为显式调优示例：
--cb-rate-limit-per-sec=200
# 显式关闭（仅当已有网关/WAF 层限流时使用；启动会打印告警）
--cb-rate-limit-per-sec=0

# 熔断阈值
--cb-failure-threshold=5
--cb-recovery-timeout=30s
--cb-half-open-max-calls=1
```

限流按 `clientIP`（见 §安全机制：`--trust-proxy`）计数，健康探针 `/healthz`、`/readyz` 不限流。
控制面位于 LB/网关之后时源 IP 会汇聚为同一地址，需按真实客户端限流请同时开 `--trust-proxy=true`
（要求网关重写 `X-Forwarded-For`），或把阈值调高/设为 0。

> 为什么会有默认阈值：无任何限流时，单个来源（脚本、被攻陷 agent、扫描器）可无限放大控制面
> CPU/DB 压力。限流器自身内存亦有界（IP 桶上限 5 万，达上限先清空闲桶、仍满则放行不建桶）。

### 12.5 Agent 调优

#### 12.5.1 worker 池

```bash
# 按 CPU 核数调整（建议 = CPU 核数 × 2）
--worker-concurrency=16
```

#### 12.5.2 资源限额

```bash
# 按机器规格调整
--max-procs=512          # 最大进程数
--max-files=8192         # 最大文件描述符
--max-memory-mb=2048     # 最大内存
```

#### 12.5.3 任务超时

```bash
# 按任务类型调整
--task-timeout=300s      # 长任务调大
```

### 12.6 前端调优

#### 12.6.1 Nginx 静态资源缓存

```nginx
server {
    listen 80;
    root /path/to/web/enterprise/dist;

    # 静态资源长缓存（Vite 构建产物含 hash）
    location /assets/ {
        expires 1y;
        add_header Cache-Control "public, max-age=31536000, immutable";
    }

    # index.html 不缓存
    location = /index.html {
        add_header Cache-Control "no-cache";
    }

    # SPA 路由回退
    location / {
        try_files $uri $uri/ /index.html;
    }

    # API 反代
    location /api/v1/ {
        proxy_pass http://controlplane:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;

        # 启用 keepalive
        proxy_http_version 1.1;
        proxy_set_header Connection "";

        # 缓冲区
        proxy_buffering on;
        proxy_buffer_size 16k;
        proxy_buffers 8 16k;
    }

    # 启用 gzip
    gzip on;
    gzip_types text/plain text/css application/json application/javascript;
    gzip_min_length 1024;
}
```

#### 12.6.2 HTTP/2

```nginx
listen 443 ssl http2;
ssl_protocols TLSv1.2 TLSv1.3;
ssl_ciphers HIGH:!aNULL:!MD5;
```

#### 12.6.3 HSTS

```nginx
add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
```

---

## 附录

### 附录 A 命令速查

表：常用运维命令速查表

| 用途 | 命令 |
|---|---|
| 控制面健康 | `curl http://<cp>:8080/healthz` |
| Agent 在线数 | `curl http://<cp>:9091/metrics \| grep opsmesh_agents_total` |
| 任务队列深度 | `curl http://<cp>:9091/metrics \| grep opsmesh_task_queue_depth` |
| 查最近备份 Job | `kubectl get jobs -n opsmesh -l app.kubernetes.io/component=mysql-backup \| tail -5` |
| 手动触发备份 | `kubectl create job --from=cronjob/opsmesh-mysql-backup -n opsmesh manual-backup-$(date +%s)` |
| 缩容控制面 | `kubectl scale deploy opsmesh-controlplane -n opsmesh --replicas=0` |
| 滚动重启控制面 | `kubectl rollout restart deploy/opsmesh-controlplane -n opsmesh` |
| 滚动重启 agent | `kubectl rollout restart daemonset/opsmesh-agent -n opsmesh` |
| 查控制面日志 | `kubectl logs -f -n opsmesh deploy/opsmesh-controlplane` |
| 查 agent 日志 | `kubectl logs -f -n opsmesh -l app.kubernetes.io/component=agent --tail=100` |
| 查证书有效期 | `openssl x509 -in server.crt -noout -dates` |
| 生成 JWT 密钥 | `openssl rand -hex 32` |
| 生成加密密钥 | `openssl rand 32 \| base64` |

### 附录 B 联系人与升级路径

```
P3（备份 Job 单次失败 / 单个 agent 离线）
  └─ SRE 自行处理，记录台账

P2（连续失败 / 备份体积异常 / 任务失败率高）
  └─ SRE → 通知 OpsMesh Owner，1h 内响应

P1（备份超 26h 未成功 / MySQL 不可用 / 控制面全副本故障）
  └─ 立即通知 Owner + DBA，启动恢复流程，30min 内响应

S1（全中心灾难）
  └─ 启动全中心切换，Owner 决策，4h 内恢复
```

> 联系人信息维护在团队通讯录（本文档不内嵌，避免过期）。

### 附录 C 相关文档

| 文档 | 说明 |
|---|---|
| [deployment-guide.md](./deployment-guide.md) | 部署指南（docker/systemd/helm/operator） |
| [dr-runbook.md](./dr-runbook.md) | 灾难恢复 Runbook（备份/恢复/RTO-RPO/故障切换） |
| [flag-matrix.md](./flag-matrix.md) | 配置 flag 矩阵 |
| [security-mechanism.md](./security-mechanism.md) | 安全机制说明 |
| [api-reference.md](./api-reference.md) | API 参考 |
| [architecture.md](./architecture.md) | 架构设计 |
| [database-design.md](./database-design.md) | 数据库设计 |
| [README.md](../README.md) | 项目总览 |

### 附录 D 变更记录

| 版本 | 日期 | 变更 | 作者 |
|---|---|---|---|
| v0.1 | 2026-08-17 | 初版：覆盖部署/配置/运维/监控/日志/数据库/扩缩容/故障排查/安全/巡检/升级/调优 12 章 | OpsMesh Team |