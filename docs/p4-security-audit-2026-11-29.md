# P4 Security Closure Audit — 2026-11-29

Scope: documentation only. No runtime code changed. Evidence gathered by grep/counts and read-only audit scripts in `F:\Agent\kilo\workspace\OpsMesh`.

## 1. Anonymous / unauthenticated route inventory

Source: `scripts/authz-route-audit.py` (`internal/controlplane`, 675 registered routes).

- RBAC-checked: 651
- Tenant-only / no RBAC: 6
- Anonymous (no RBAC, no tenant): 18
- Dispatchable routes: 467; dispatchable without RBAC: 0

Anonymous routes (from heuristic audit; intended public/infra/auth bootstrap endpoints):

| Route | File | Handler |
|---|---|---|
| `/` | `internal/controlplane/server_lifecycle.go` | `handleDashboard` |
| `/assets/` | `internal/controlplane/server_lifecycle.go` | `handleAsset` |
| `/enterprise/` | `internal/controlplane/server_lifecycle.go` | `handleEnterpriseUI` |
| `/enterprise/assets/` | `internal/controlplane/server_lifecycle.go` | `handleEnterpriseAsset` |
| `/healthz` | `internal/controlplane/server_lifecycle.go` | `handleHealthz` |
| `/readyz` | `internal/controlplane/server_lifecycle.go` | `handleReadyz` |
| `/version` | `internal/controlplane/server_lifecycle.go` | `handleVersion` |
| `/install.sh` | `internal/controlplane/server_lifecycle.go` | `handleInstallSh` |
| `/bin/opsmesh-agent` | `internal/controlplane/server_lifecycle.go` | `handleServeAgent` |
| `/api/v1/auth/register` | `internal/controlplane/server_lifecycle.go` | `handleAuthRegister` |
| `/api/v1/auth/login` | `internal/controlplane/server_lifecycle.go` | `handleAuthLogin` |
| `/api/v1/auth/me` | `internal/controlplane/server_lifecycle.go` | `handleAuthMe` |
| `/api/v1/auth/logout` | `internal/controlplane/server_lifecycle.go` | `handleAuthLogout` |
| `/api/v1/auth/refresh` | `internal/controlplane/server_lifecycle.go` | `handleAuthRefresh` |
| `/api/v1/auth/change-password` | `internal/controlplane/server_lifecycle.go` | `handleAuthChangePassword` |
| `/api/v1/permissions` | `internal/controlplane/server_lifecycle.go` | `handlePermissions` |
| `/api/v1/ha/health` | `internal/controlplane/server_lifecycle.go` | `handleHAHealth` |
| `/metrics` | `internal/controlplane/server_lifecycle.go` | `handlePrometheusMetrics` |

Gate reference: `internal/gates/authz_wiring_gate_test.go` (exempted unwired capabilities: `pkg/tenant.RequireTenant`, `pkg/tenant.(Manager).QuotaMiddleware`, `pkg/auth.AuthMiddleware`, `pkg/auth.RequirePermission`, `pkg/auth.ServiceAuthMiddleware`).

## 2. Tenant fail-open sites (beyond device-svc)

Services not mounting `tenant.Middleware` in their HTTP handler chain (direct access fail-open surface):

- `services/aio-svc/cmd/aio-svc/main.go`
- `services/autoscaler-svc/cmd/autoscaler-svc/main.go`
- `services/config-svc/cmd/config-svc/main.go`
- `services/gpu-svc/cmd/gpu-svc/main.go`
- `services/incident-svc/cmd/incident-svc/main.go`
- `services/log-svc/cmd/log-svc/main.go`
- `services/portal-svc/cmd/portal-svc/main.go`
- `services/runbook-svc/cmd/runbook-svc/main.go`
- `services/alert-svc/cmd/alert-svc/main.go` (security headers only, no tenant middleware)
- `services/tf-provider/main.go`

Residual query/empty-tenant guards (omit/empty param skips check) in service gateways:

- `services/device-svc/internal/http/gateway.go:249,296` (`dev.TenantID != "" && (tenantID == "" || dev.TenantID != tenantID)`)
- `services/task-svc/internal/http/gateway_approval.go:152,347`
- `services/task-svc/internal/http/gateway_batch.go:201`

Controlplane fail-open pattern: many handlers gate tenant checks with `tenantID != "" &&` / `actx.TenantID != "" &&`, so an empty tenant bypasses isolation (e.g. `internal/controlplane/server_devices.go`, `server_network.go`, `server_tasks.go`, ops files). Proxy layer strips client tenant headers (`internal/controlplane/service_proxy.go:103-110`), but direct microservice access remains fail-open.

## 3. ABAC default opt-in status and enforce preset coverage

- Default off: `--abac-enforce` default empty (kill switch); `--abac-enforce-preset` default empty (`internal/config/config.go:805-806`).
- `--abac-shadow` default false.
- Agent-side bundle/mode defaults off: `--abac-bundle-enabled` default false; `--abac-device-mode` default `off`.
- Preset `high-risk` expands to 6 routes (`internal/config/config.go:1767-1775`):
  - `DELETE /api/v1/devices/{id}`
  - `DELETE /api/v1/system/users`
  - `POST /api/v1/system/firewall`
  - `DELETE /api/v1/system/firewall`
  - `DELETE /api/v1/tenants/{id}`
  - `POST /api/v1/fileshare/mount`
- Default tests: `internal/config/config_abac_enforce_default_test.go`; enforce tests: `internal/controlplane/abac_enforce_test.go`.

## 4. Injection audit status

Source: `scripts/shell-injection-audit.py` (default root `internal/controlplane`).

- Candidate lines total: 0 (sprintf=0, concat=0)
- raw_interp (C): 0
- derived_interp (D): 0
- raw_arg (E): 0
- raw_fprintf (F): 0
- Raw sinks: 0

## 5. Prioritized P4 fixes

P4-1 (high): Mount `tenant.Middleware` or enforce `pkg/tenant.RequireTenant` on services listed in §2; remove empty-tenant bypass in `services/device-svc/internal/http/gateway.go:249,296`, `services/task-svc/internal/http/gateway_approval.go:152,347`, `services/task-svc/internal/http/gateway_batch.go:201`. Paths: service `main.go` files, `services/device-svc/internal/http/gateway.go`, `services/task-svc/internal/http/gateway*.go`.

P4-2 (high): ABAC opt-in remains default off; document threat model and require explicit `--abac-enforce-preset=high-risk` for high-risk routes. Paths: `internal/config/config.go`, `internal/controlplane/abac_enforce.go`, `docs/semantic-rulings-2026-11-01.md`.

P4-3 (medium): Reduce tenant fail-open guards in controlplane handlers (`tenantID != "" &&` / `actx.TenantID != "" &&`). Paths: `internal/controlplane/server_devices.go`, `server_network.go`, `server_tasks.go`, and ops files.

P4-4 (medium): Keep injection audit at 0; add guard tests per op family if new shell sinks are introduced. Paths: `scripts/shell-injection-audit.py`, `internal/controlplane/*_ops.go`.

P4-5 (low): Reconcile anonymous route list with intended public surface; ensure no dispatchable route is anonymous (currently 0). Paths: `internal/controlplane/server_lifecycle.go`, `scripts/authz-route-audit.py`, `internal/gates/authz_wiring_gate_test.go`.
