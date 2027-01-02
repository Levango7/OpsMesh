# task-svc gRPC 服务认证（运维说明）

独立 task-svc 的 gRPC 数据面在配置 `TASK_SVC_GRPC_AUTH_SECRET` 后要求 HS256 服务 token（除 gRPC 健康探针外，缺/错 token 一律拒绝）。**当前实现未配置密钥时默认开放**：不挂鉴权拦截器且 `SetSkipTenantScope(true)`（`services/task-svc/cmd/task-svc/main.go:191-203`，为兼容旧部署保留）；是否翻转为默认 fail-closed 见 `docs/finding-b-grpc-auth-decision-2027-01-02.md`（待 owner 裁决）。

## 你需要准备什么

不必从别处获取密钥：在受信任机器上**生成一次**，保存到部署环境 Secret。

```bash
# 1) 生成随机密钥（32 字节 hex）
go run ./cmd/opsmesh-task-token -mode secret
# 2) 在 shell 中设置生成值（不要写进 git / values 明文）
export TASK_SVC_GRPC_AUTH_SECRET='<上一步输出>'
# 3) 为两个调用方各自签发权限不同的 token（同一租户用同一密钥）
go run ./cmd/opsmesh-task-token -preset controlplane -tenant default
go run ./cmd/opsmesh-task-token -preset agent -tenant default -service-id '<agent-id>'
```

- `controlplane` preset 权限：`task:read,task:write,task:approve,task:leader`
- `agent` preset 权限：`task:agent`（只能领取/回报自己的任务）
- 默认 24h 过期，可用 `-ttl` 调整。密钥须与 `JWT_SECRET` 不同。
- 每个环境使用不同密钥；密钥和 token 通过 Kubernetes Secret 注入，不提交到仓库。

## 需要的环境变量

| 组件 | 变量 | 来源 |
|---|---|---|
| task-svc | `TASK_SVC_GRPC_AUTH_SECRET` | 上述密钥 |
| 控制面 | `TASK_SVC_GRPC_TOKEN` | 上一步 controlplane token |
| Agent | `TASK_SVC_GRPC_TOKEN` | 上一步 agent token |

在集群里创建一个包含三个键的 Secret（值来自上面的命令输出，勿提交 git）：

```bash
kubectl -n <namespace> create secret generic opsmesh-task-grpc \
  --from-literal=TASK_SVC_GRPC_AUTH_SECRET='<secret>' \
  --from-literal=TASK_SVC_GRPC_TOKEN_CONTROLPLANE='<controlplane token>' \
  --from-literal=TASK_SVC_GRPC_TOKEN_AGENT='<agent token>'
```

然后在私有 values 中设置：

```yaml
taskGrpcAuth:
  existingSecret: opsmesh-task-grpc
```

模板会把 `TASK_SVC_GRPC_AUTH_SECRET` 注入 task-svc，把
`TASK_SVC_GRPC_TOKEN` 分别从 controlplane/agent 对应的键注入两个调用方。
**启用 `services.task_svc.enabled=true` 时 `existingSecret` 必填**：留空会让模板渲染直接失败
（fail-fast，Finding B 方案 A——避免 task-svc gRPC 以无鉴权 + skipTenantScope 默认态上线）；
未启用 task_svc 的默认部署零变化。`services.task_svc.env` 仍只支持字面值，不要把密钥填进那里。

compose 生产栈（`deploy/docker/docker-compose.prod.yml`）同样强制 `TASK_SVC_GRPC_AUTH_SECRET`
非空：`deploy.sh init` 会自动生成随机值写入 `.env`；既有部署升级需在 `.env` 补
`TASK_SVC_GRPC_AUTH_SECRET=$(openssl rand -hex 32)`（不得与 `JWT_SECRET` 相同）。
如需直接调用 compose 内 task-svc gRPC（`task-svc:50052`），用上面命令以该密钥签发 token。

## 本地/测试

单测直接使用 `pkg/auth.GenerateServiceToken` 现场签发短效 token，不需要任何真实密钥。本地手动验证时可使用上面的命令生成专用开发密钥，验证完删除。
