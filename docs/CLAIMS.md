[RELEASE] 2026-12-05T01:15:00Z from=kilo scope=services/ reason=expired before work started
[RELEASE] 2026-12-05T01:15:00Z from=kilo scope=pkg/provision/ reason=expired before work started
[CLAIM] 2026-12-05T01:20:00Z from=kilo ttl=8h scope=internal/controlplane/http_infra.go note=P4 close empty-tenant fail-open in requireTenantContext
[CLAIM] 2026-12-05T01:20:00Z from=kilo ttl=8h scope=internal/controlplane/server_lifecycle.go note=P4 anonymous route inventory closure (non-auth public routes only)
[CLAIM] 2026-12-05T01:20:00Z from=kilo ttl=8h scope=services/ note=P4 mount tenant middleware in service HTTP chains
[CLAIM] 2026-12-05T01:20:00Z from=kilo ttl=8h scope=pkg/provision/ note=B3 replace fixed port 9100 with dynamic listen port in tests
[DONE] 2026-12-05T01:25:00Z from=kilo scope=pkg/provision/ commit=98a0226a6db518e2fcebdde2e04ac48281982100 note=B3 dynamic listen port (127.0.0.1:0) replaces Windows-reserved 9100; go test ./pkg/provision/... green
[RELEASE] 2026-12-05T01:35:00Z from=kilo scope=internal/controlplane/http_infra.go reason=requireTenantContext already fail-closed; no change needed
[RELEASE] 2026-12-05T01:35:00Z from=kilo scope=internal/controlplane/server_lifecycle.go reason=anonymous routes are intended public/infra; broader handler-level fix deferred
[RELEASE] 2026-12-05T01:35:00Z from=kilo scope=services/ reason=tenant middleware rollout needs broader cross-service change; deferred
[CLAIM] 2026-12-05T04:30:00Z from=kilo ttl=8h scope=services/alert-svc/cmd/alert-svc/ note=P4 tenant middleware pilot: require tenant on /api only, keep health/metrics public
[DONE] 2026-12-05T04:45:00Z from=kilo scope=services/alert-svc/cmd/alert-svc/ commit=ec5cdaedd15ccc35074684a2f9c56a9596e4d75d note=P4 tenant pilot: /api wrapped with tenant.RequireTenant (403 without tenant, X-Tenant-ID honored), health/ready/metrics/version stay public; go test ./services/alert-svc/... green
[CLAIM] 2026-12-04T07:00:00Z from=zcode ttl=24h scope=.github/workflows/mysql-replication-lab.yml,scripts/drill/mysql_replication_lab.py,scripts/drill/test_mysql_replication_lab.py,docs/drill/mysql-replication-lab.md,docs/plans/ai-change-p0-p1-2026-11.md,CHANGELOG.md,docs/CLAIMS.md note=P0-5b 替代 AWS：GitHub Actions hosted runner 三节点 MySQL 实验室（手动 dispatch、随机凭据、0600 env、独立网络、退出清理）；先证明 A/B/C GTID 与 relay backlog，再接 Proposal/LEVEE；不占本机、不使用生产故障注入
[CLAIM] 2026-12-06T01:05:00Z from=zcode ttl=24h scope=internal/controlplane/coverage_extra_test.go,docs/CLAIMS.md note=main 已有 gofmt 对齐错误导致 #216 build-test 失败；无在途修复 PR，仅做 gofmt 最小修复，不改逻辑
[CLAIM] 2026-12-05T00:20:48Z from=opencode ttl=24h scope=internal/store/sqlstore/upsert_ast_test.go,docs/CLAIMS.md note=修复 sqlstore 递归扫描探针在真实仓库树内创建临时目录导致的跨包测试竞态：显式传入扫描根，探针改用 t.TempDir；不变更产品行为
[DONE] 2026-12-05T09:15:00Z from=kilo scope=services/gpu-svc/cmd/gpu-svc/ commit=14c56282 note=P4 gpu-svc tenant middleware pilot done
[CLAIM] 2026-12-05T08:49:18Z from=opencode ttl=24h scope=services/device-svc/internal/service/service.go,services/device-svc/internal/service/autoprovision_test.go,docs/CLAIMS.md note=修复 device-svc 自动纳管测试硬编码 127.0.0.1:9100：服务层透传 pkg/provision.Config.ScanPorts（空值仍默认 [22,9100]），测试改用系统分配端口并断言监听器实际收到探测连接；不变更生产默认行为
[CLAIM] 2026-12-05T12:00:00Z from=kilo ttl=8h scope=services/incident-svc/cmd/incident-svc/ note=P4 tenant middleware pilot: require tenant on /api only, keep health/ready/metrics public
[DONE] 2026-12-05T12:00:00Z from=kilo scope=services/incident-svc/cmd/incident-svc/ commit=ef0a7940 note=P4 incident-svc tenant middleware pilot done
[CLAIM] 2026-12-05T13:00:00Z from=kilo ttl=8h scope=services/log-svc/cmd/log-svc/ note=P4 tenant middleware pilot: require tenant on /api only, keep health/ready/version/metrics public
[DONE] 2026-12-05T13:10:00Z from=kilo scope=services/log-svc/cmd/log-svc/ commit=daa003de note=P4 log-svc tenant middleware pilot done
[CLAIM] 2026-12-05T13:10:00Z from=kilo ttl=8h scope=services/portal-svc/cmd/portal-svc/ note=P4 tenant middleware pilot: require tenant on /api only, keep health/ready/version/metrics public
[DONE] 2026-12-05T13:15:00Z from=kilo scope=services/portal-svc/cmd/portal-svc/ commit=74aa717b note=P4 portal-svc tenant middleware pilot done
[CLAIM] 2026-12-05T13:20:00Z from=kilo ttl=8h scope=services/runbook-svc/cmd/runbook-svc/ note=P4 tenant middleware pilot: require tenant on /api only, keep health/metrics public
[DONE] 2026-12-05T13:45:00Z from=kilo scope=services/runbook-svc/cmd/runbook-svc/ commit=4fb3e3b8 note=P4 runbook-svc tenant middleware pilot done

[CLAIM] 2026-12-05T11:20:56Z from=kilo ttl=8h scope=internal/controlplane/server_lifecycle.go,internal/controlplane/http_infra.go,internal/controlplane/server_tasks.go,internal/controlplane/server_devices.go,internal/controlplane/server_audits.go note=P4 anonymous route inventory closure + handler-level tenant fix
(End of file - total 21 lines)
[CLAIM] 2026-12-05T11:44:00Z from=opencode ttl=24h scope=internal/gates/authz_wiring_gate_test.go,docs/CLAIMS.md note=修复 main build-test 红点：tenant pilot 已把 pkg/tenant.RequireTenant 接到多个服务，authzWiringExempt 仍保留该符号导致门禁判“豁免过期”；删除台账行，不放宽判据，不新增豁免
[CLAIM] 2026-12-05T15:07:43Z from=kilo ttl=8h scope=internal/controlplane/abac_enforce.go,internal/controlplane/abac_shadow.go,internal/controlplane/abac_engine.go,internal/controlplane/abac_persistence.go,internal/controlplane/abac_ops.go,internal/controlplane/abac_bundle_endpoint.go,internal/controlplane/abac_decisions_endpoint.go note=P2 ABAC M4 enforce/soak: run full enforce/soak validation (--abac-enforce-preset=high-risk), verify shadow-to-enforce parity, soak test deny/allow/panic paths, confirm metrics/audit emission, validate multi-replica cache coherence under load
[DONE] 2026-12-05T19:45:00Z from=kilo scope=internal/controlplane/abac_enforce.go,internal/controlplane/abac_shadow.go,internal/controlplane/abac_engine.go,internal/controlplane/abac_persistence.go,internal/controlplane/abac_ops.go,internal/controlplane/abac_bundle_endpoint.go,internal/controlplane/abac_decisions_endpoint.go commit=validation note=P2 ABAC M4 validation: preset high-risk tests pass, metrics+audit present, no code changes required
