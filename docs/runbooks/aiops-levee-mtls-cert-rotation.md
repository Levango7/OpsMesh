# OpsMesh → LEVEE mTLS 客户端证书签发与轮换 Runbook

适用范围：OpsMesh 向 LEVEE 投递高危 AI 提案时的 **mTLS 客户端身份**（`OPS-AUTH-P0-01`）：
首次签发、部署接线、轮换、回滚与排查。计划正本见
[`docs/plans/ai-change-p0-p1-2026-11.md`](../plans/ai-change-p0-p1-2026-11.md) §4.1。

> 当前状态：**证书签发、分发与吊销仍是人工步骤**（本 runbook 不把人工步骤当作自动化）。
> 客户端证书/CA 的**文件内容**可在开启轮询重载后热加载；**路径/开关变更**仍需重启 OpsMesh；
> 部署验收仍需按实际环境补齐。

## 1. 身份模型与配置项

- LEVEE 以 `--http-client-ca <ca-bundle.pem>` 校验 OpsMesh 的客户端证书，并从证书的 URI SAN
  推导租户：`spiffe://<trust-domain>/tenant/<tenant-id>/service/opsmesh`。
  - URI SAN 必须**恰好一个**且形态合法；缺失/多个/非法 claim 一律 403；
  - `X-Tenant-ID` 仅做一致性校验（必须与证书 claim 推导出的租户一致）；
  - 证书模式下 OpsMesh **不发送** `Authorization` 头；静态 `service:opsmesh` 令牌只是实验室替代。
- OpsMesh 侧（flag 与 env 等价）：

| 配置 | flag | env | 说明 |
| --- | --- | --- | --- |
| LEVEE 基地址 | `--aiops-levee-endpoint` | `OPSMESH_AIOPS_LEVEE_ENDPOINT` | 生产模式配了证书或令牌时必须 `https://` |
| 客户端证书 | `--aiops-levee-tls-cert` | `OPSMESH_AIOPS_LEVEE_TLS_CERT` | 证书路径；必须与 key 成对提供 |
| 客户端私钥 | `--aiops-levee-tls-key` | `OPSMESH_AIOPS_LEVEE_TLS_KEY` | 权限 0600 |
| 服务端 CA | `--aiops-levee-tls-ca` | `OPSMESH_AIOPS_LEVEE_TLS_CA` | 校验 LEVEE 服务端证书；空=系统根 |
| 重载轮询 | `--aiops-levee-tls-reload-interval` | `OPSMESH_AIOPS_LEVEE_TLS_RELOAD_INTERVAL` | 秒；`0`=关闭；仅 TLS 模式生效 |

- 身份校验与重载规则（`internal/aiops/levee_client_reload.go`）：
  - 启动时证书过期、证书/私钥不匹配、CA 文件无效都会**直接启动失败**，不会静默退化成无认证或仅令牌投递；
  - 重载成功时**原子替换** transport（在途请求沿用旧 transport，下一个请求用新身份）；
  - 重载失败（新文件损坏/已过期/不可读）只记 warning 日志并**保留旧身份继续服务**；
  - 客户端证书剩余有效期不足 30 天时启动/重载会打 warning 日志；
  - 配置了客户端证书时 `/metrics` 暴露：
    `opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds`（客户端证书 `NotAfter` 的 Unix 时间戳，0=未配置）。

## 2. 首次签发（人工）

约定：`<trust-domain>`、`<tenant-id>` 以 LEVEE 部署为准；CA 私钥只留在离线签发环境。
下列命令用 EC P-256 举例，RSA 密钥同样可用。

```bash
# 1) 生成客户端私钥（权限 0600）
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out opsmesh-client.key
chmod 600 opsmesh-client.key

# 2) 生成 CSR（CN 仅作标识，租户来自 URI SAN）
openssl req -new -key opsmesh-client.key -subj "/CN=opsmesh-client" -out opsmesh-client.csr

# 3) 用交付 CA 签发，SAN 必须恰好一个 spiffe URI
cat > opsmesh-client.ext <<'EOF'
basicConstraints = CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = clientAuth
subjectAltName = URI:spiffe://<trust-domain>/tenant/<tenant-id>/service/opsmesh
EOF
openssl x509 -req -in opsmesh-client.csr -days 90 \
  -CA levee-client-ca.pem -CAkey levee-client-ca.key -CAcreateserial \
  -extfile opsmesh-client.ext -out opsmesh-client.crt

# 4) 本地自检：SAN 与有效期
openssl x509 -in opsmesh-client.crt -noout -subject -dates -ext subjectAltName
openssl verify -CAfile levee-client-ca.pem opsmesh-client.crt
```

部署到 OpsMesh 主机（示例目录 `/etc/opsmesh/levee-mtls/`）：

- 文件：`client.crt`、`client.key`（0600）、`ca.pem`（校验 LEVEE 服务端证书的 CA 链）；
- 先写临时文件再 `mv` 原子替换到最终路径，避免轮询读到半写文件；
- 配置上表 env/flag；**首次接线需重启 OpsMesh**；
- LEVEE 以 `--http-client-ca /path/to/levee-client-ca.pem` 启动（或按其部署方式加载同一 CA）；
- 若希望后续免重启轮换，务必设置 `OPSMESH_AIOPS_LEVEE_TLS_RELOAD_INTERVAL=<秒>`（例如 30）。

## 3. 验证

1. **握手自检**（在 OpsMesh 主机，不经过业务接口）：

   ```bash
   openssl s_client -connect <levee-host>:<port> \
     -cert /etc/opsmesh/levee-mtls/client.crt \
     -key  /etc/opsmesh/levee-mtls/client.key \
     -CAfile /etc/opsmesh/levee-mtls/ca.pem \
     -verify_return_error </dev/null
   ```

   期望：服务端证书校验通过、双向握手完成；若 LEVEE 返回 403 则对照下节排查 SAN/租户。

2. **过期时间指标**：

   ```bash
   curl -s http://<opsmesh-host>:<metrics-port>/metrics \
     | grep '^opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds '
   ```

   数值应等于 `openssl x509 -in client.crt -noout -enddate` 的 `NotAfter`（Unix 秒）。
   0 表示未加载客户端证书。

3. **日志**：证书剩余 >30 天时不应出现
   `aiops: LEVEE client certificate expires within 30 days`；
   轮换后不应出现 `aiops: LEVEE client certificate reload failed; keeping the previous identity`。

4. **端到端**：提交一条会路由到 LEVEE 的提案（或跑现有故障矩阵演练），确认：
   - 提案投递成功、LEVEE 侧 acceptance 为 `awaiting_approval`（不是 401/403）；
   - LEVEE 审计/回执里的租户等于 `<tenant-id>`；
   - OpsMesh 侧 outbox 状态为 `delivered` 且有 `change_id`。

## 4. 客户端证书轮换（推荐免重启）

前置：OpsMesh 启动时已设置 `--aiops-levee-tls-reload-interval > 0`（否则只能按第 6 节方式重启）。

1. **签发新证书**：按第 2 节用同一 CA（或已列入 LEVEE `--http-client-ca` bundle 的新 CA）签发，
   SAN 保持 `spiffe://<trust-domain>/tenant/<tenant-id>/service/opsmesh`，建议同时换新私钥。
2. **校验新文件**（在 OpsMesh 主机临时目录）：

   ```bash
   openssl x509 -in new.crt -noout -dates -ext subjectAltName
   # 公钥必须成对
   diff <(openssl x509 -in new.crt -pubkey -noout | openssl pkey -pubin -outform DER | sha256sum) \
        <(openssl pkey -in new.key -pubout -outform DER | sha256sum)
   ```

3. **原子替换**：把 `new.crt`/`new.key` 写入同目录临时文件后 `mv` 覆盖 `client.crt`/`client.key`
   （文件名不变；路径变更仍需重启）。
4. **等待重载**：至少等待 2 个轮询周期，然后按第 3 节核对：
   - `opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds` 变为新证书的 `NotAfter`；
   - 日志无 reload failed warning；
   - 端到端投递一次成功。
5. **失败处理**：若新文件损坏/过期/不成对，重载会失败但**旧证书继续服务**（日志有 warning）。
   修正文件后等下一个周期即可；若旧证书也即将过期，按第 6 节重启并保留可用证书。
6. **旧证书退场**：确认全部实例已切到新证书后，旧证书可不再使用；吊销/清理按 CA 运维流程执行。

回滚：把上一份仍有效的证书/私钥原子写回原路径并等待重载（或重启 OpsMesh 指向旧文件）。
回滚前先确认旧证书未过期。

## 5. CA 轮换

两个信任方向不同，需分开处理；轮换期间保留**重叠信任**（old + new 同时在 bundle 中）。

- **LEVEE 服务端证书的 CA 轮换**（OpsMesh 的 `OPSMESH_AIOPS_LEVEE_TLS_CA` 信任 LEVEE 服务端）：
  1. 先把旧+新 CA 合并写入 OpsMesh 读取的 `ca.pem`；
  2. 把 LEVEE 服务端证书换成新 CA 签发并重启/重载 LEVEE；
  3. OpsMesh 侧：开启 reload 时轮询会原子替换 transport（文件写好后等待 2 个周期），
     否则需重启；确认 `/metrics` 与投递正常；
  4. 移除 bundle 中的旧 CA，再等一个重载周期/重启。
- **客户端 CA 轮换**（LEVEE 的 `--http-client-ca` 信任 OpsMesh 客户端证书）：
  1. LEVEE 的 `--http-client-ca` 指向含旧+新 CA 的 bundle（按其部署方式重载/重启 LEVEE，OpsMesh 本仓库不控制该进程的重载能力）；
  2. 用新 CA 按第 4 节签发并轮换 OpsMesh 客户端证书（旧证书仍被旧 CA 信任，可平滑过渡）；
  3. 所有 OpsMesh 实例切完后，LEVEE 的 bundle 去掉旧 CA 并重载/重启；
  4. 确认投递正常后再按流程销毁旧 CA 私钥。

## 6. 未开启重载时的轮换与重启

未设置 `--aiops-levee-tls-reload-interval`（或值为 0）时，替换证书/CA 文件不会被读取：

1. 签发并校验新文件（同第 4 节步骤 1–2）；
2. 原子替换文件（或改为新路径并更新 env/flag）；
3. 滚动重启 OpsMesh；
4. 按第 3 节验证指标、日志与一次真实投递；
5. 保留上一份文件直到确认新身份工作正常，便于快速回滚。

## 7. 故障排查

| 现象 | 含义 / 处理 |
| --- | --- |
| 启动报 `levee mTLS: certificate and key must both be supplied` | 只配了 cert 或 key；成对配置或都清空 |
| 启动报 `levee mTLS: client certificate expired at ...` | 证书已过期；重新签发后再启动 |
| 启动报 `levee mTLS: CA file "..." contains no certificates` | CA 文件不是有效 PEM；重新导出 |
| 启动报 `levee mTLS: load client key pair` / `parse client certificate` | 证书与私钥不匹配或文件损坏；核对公钥对 |
| LEVEE 返回 403 | 核对 URI SAN 是否恰好一个、trust-domain/tenant-id 是否与 LEVEE 配置一致、`X-Tenant-ID` 是否一致 |
| 重载后指标没变、日志有 `reload failed; keeping the previous identity` | 新文件过期/损坏/不成对；旧身份仍在服务，修正文件后等待下个周期 |
| 生产模式启动报端点必须 `https://` | 配了证书/令牌却用了 `http://`；改为 https 或去掉凭据 |
| 证书还有不到 30 天过期 | 日志出现 `expires within 30 days` warning；按第 4/6 节轮换 |

## 8. 仍未自动化 / 边界

- 证书签发、分发、吊销仍是人工流程；本 runbook 不等于生产验收。
- 只有**文件内容**可以轮询重载；env/flag 或路径变更必须重启 OpsMesh。
- LEVEE 侧的 CA/证书重载按其自身部署能力执行，不在本仓库范围内。
- 建议的证书有效期（示例 90 天）为运维约定，不是代码强制值；代码只对 30 天内到期打 warning。
