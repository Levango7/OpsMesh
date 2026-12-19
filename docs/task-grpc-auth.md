# task-svc gRPC 服务认证（运维说明）

独立 task-svc 的 gRPC 数据面要求 HS256 服务 token。未配置密钥时除 gRPC 健康探针外全部拒绝（fail-closed）。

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

控制面与 Agent 的 Helm values 已支持 `extraEnv` 追加任意 Secret 引用。例如在私有 values 中：

```yaml
controlplane:
  extraEnv:
    - name: TASK_SVC_GRPC_TOKEN
      valueFrom:
        secretKeyRef: { name: opsmesh-task-grpc, key: controlplane-token }
agent:
  extraEnv:
    - name: TASK_SVC_GRPC_TOKEN
      valueFrom:
        secretKeyRef: { name: opsmesh-task-grpc, key: agent-token }
```

task-svc 的通用 `services.task_svc.env` 只支持字面值，**尚未**接入 Secret 引用；在模板补齐前不要把密钥填进明文 values。

## 本地/测试

单测直接使用 `pkg/auth.GenerateServiceToken` 现场签发短效 token，不需要任何真实密钥。本地手动验证时可使用上面的命令生成专用开发密钥，验证完删除。
