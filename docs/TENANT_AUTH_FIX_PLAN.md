# Tenant Authentication & Authorization Fix Plan

## Executive Summary

Analysis of the controlplane HTTP routes and authentication middleware revealed **two critical fail-open patterns** in `requireTenantContext` that allow unauthorized cross-tenant access when `requireAuth=false` (default) or in demo mode. Additionally, **18 routes** registered in `server_lifecycle.go` need classification as intentionally public vs. protected.

---

## 1. 18 Anonymous Routes Classification

Routes registered directly on `mux` in `server_lifecycle.go:Start()` that bypass explicit handler-level `requireTenantContext` calls (but still pass through `defaultDenyMiddleware` which enforces identity on `/api/v1/*` in production).

| # | Route | Handler | Classification | Rationale |
|---|-------|---------|----------------|-----------|
| 1 | `/` | `handleDashboard` | **Public** | Landing page, no auth needed |
| 2 | `/assets/` | `handleAsset` | **Public** | Static assets |
| 3 | `/enterprise/` | `handleEnterpriseUI` | **Public** | Enterprise UI shell |
| 4 | `/enterprise/assets/` | `handleEnterpriseAsset` | **Public** | Enterprise static assets |
| 5 | `/healthz` | `handleHealthz` | **Public** | K8s liveness probe |
| 6 | `/readyz` | `handleReadyz` | **Public** | K8s readiness probe |
| 7 | `/version` | `handleVersion` | **Public** | Build info (explicitly documented as no auth, line 56-57) |
| 8 | `/install.sh` | `handleInstallSh` | **Public** | Agent install script distribution |
| 9 | `/bin/opsmesh-agent` | `handleServeAgent` | **Public** | Agent binary distribution |
| 10 | `/api/v1/auth/register` | `handleAuthRegister` | **Public** | Registration endpoint |
| 11 | `/api/v1/auth/login` | `handleAuthLogin` | **Public** | Login endpoint |
| 12 | `/api/v1/auth/me` | `handleAuthMe` | **Protected** | Requires valid session (cookie) |
| 13 | `/api/v1/auth/logout` | `handleAuthLogout` | **Protected** | Requires valid session |
| 14 | `/api/v1/auth/refresh` | `handleAuthRefresh` | **Protected** | Requires valid refresh token |
| 15 | `/api/v1/auth/change-password` | `handleAuthChangePassword` | **Protected** | Requires valid session |
| 16 | `/api/v1/license` | `handleLicenseStatus` | **Protected** | Comment line 49-52: "需登录" (needs login) |
| 17 | `/metrics` | `handlePrometheusMetrics` | **Public** | Prometheus scrape endpoint |
| 18 | `/api/services` | `handleTraceServices` | **Public** | Jaeger query (graceful degradation) |
| 19 | `/api/services/` | `handleTraceRouting` | **Public** | Jaeger query |
| 20 | `/api/traces` | `handleListTraces` | **Public** | Jaeger query |
| 21 | `/api/traces/` | `handleTraceRouting` | **Public** | Jaeger query |

**Note:** Routes 12-16 are under `/api/v1/auth/` and `/api/v1/license` - they pass through `defaultDenyMiddleware` which requires identity in production. However, the auth endpoints (register/login) are intentionally accessible without prior auth. The middleware must allow these specific paths.

**Action Required:** Verify `defaultDenyMiddleware` has an allowlist for `/api/v1/auth/register`, `/api/v1/auth/login`, `/api/v1/license`, `/metrics`, `/healthz`, `/readyz`, `/version`, `/install.sh`, `/bin/opsmesh-agent`, `/api/services*`, `/api/traces*`, `/assets*`, `/enterprise*`, `/`.

---

## 2. Fail-Open Patterns in `requireTenantContext` (http_infra.go)

### 2.1 Demo Mode Auto-Fill (Lines 142-146, 209-215)
**Severity: HIGH**

```go
// Federation path (line 142-146)
if s.cfg != nil && s.cfg.Demo {
    actx.TenantID = "default"
    if actx.UserID == "" {
        actx.UserID = "demo"
    }
}

// Regular path (line 209-215)
if s.cfg != nil && s.cfg.Demo {
    actx.TenantID = "default"
    if actx.UserID == "" {
        actx.UserID = "demo"
    }
    return actx, true
}
```

**Problem:** In demo mode (`--demo` flag), any request without credentials automatically gets `tenantID="default"` and `userID="demo"`. This allows:
- Cross-tenant data access in demo deployments
- Bypassing authentication entirely
- No audit trail of actual requestor

**Fix:** Demo mode should still require valid credentials. Only allow auto-fill for specific local development scenarios with explicit opt-in (e.g., `--demo-auto-auth`).

### 2.2 `requireAuth=false` Header-Only Pass-Through (Lines 164-179)
**Severity: CRITICAL**

```go
if actx.TenantID != "" {
    // Header present but NO token/credential
    if tokenTenant == "" && s.requireAuth && !trustGateway {
        // Only blocks if requireAuth=true AND not trust-gateway
        // When requireAuth=false (DEFAULT), this check is SKIPPED
        return actx, true  // FAIL-OPEN: accepts X-Tenant-ID header alone
    }
    ...
}
```

**Problem:** When `requireAuth=false` (the default configuration), any request with an `X-Tenant-ID` header is accepted **without any verifiable credential**. An attacker can:
1. Send `X-Tenant-ID: victim-tenant` header
2. Access all victim's data (devices, tasks, audits, etc.)
3. Execute operations as that tenant

**Root Cause:** The CI E2E-sec test (line 172-173 comment) caught this but the fix only applies when `requireAuth=true`.

**Fix:** Always require a verifiable credential (Bearer token, cookie, or `--trust-gateway-headers` with trusted gateway) when a tenant header is present. The `requireAuth` flag should control behavior for requests **without** a tenant header, not bypass verification when one is present.

### 2.3 Federation Path Demo Fallback (Lines 142-146)
Same issue as 2.1 but for federated requests.

---

## 3. Handler-Level Verification (server_tasks.go, server_devices.go, server_audits.go)

### 3.1 server_tasks.go - ✅ GOOD
All handlers properly call:
- `s.requireTenantContext(w, r)` with `ok` check
- `s.requireProd(w, r, "task:read|write|cancel|approve")` for RBAC
- Explicit tenant verification via `actx.TenantID` against resource ownership

### 3.2 server_devices.go - ✅ GOOD
All handlers properly call:
- `s.requireTenantContext(w, r)` with `ok` check
- `s.requireProd(w, r, "device:read|delete", "provision:execute")` for RBAC
- Explicit tenant verification: `if tenant != "" && dev.TenantID != tenant`

### 3.3 server_audits.go - ⚠️ PARTIAL
`handleAudits` calls `requireTenantContext` and `requireProd("audit:read")` correctly.
**However:** Line 58-60 logic for platform tenant cross-query:
```go
if tenantOrDefault(actx.TenantID) != store.DefaultTenantID {
    tenant = actx.TenantID  // Forces non-platform to own tenant
}
```
This is correct but depends on `requireTenantContext` not being fail-open.

---

## 4. Fix Implementation Plan

### Phase 1: Fix `requireTenantContext` Fail-Open Patterns (PRIORITY: CRITICAL)

#### Fix 1.1: Remove Demo Mode Auto-Fill
**File:** `internal/controlplane/http_infra.go`
**Lines:** 142-146, 209-215
**Change:** Remove automatic `default`/`demo` identity injection. Demo mode should behave like production for auth - require valid credentials. Add new flag `--demo-auto-auth` if local dev truly needs this.

#### Fix 1.2: Enforce Credential Verification When Tenant Header Present
**File:** `internal/controlplane/http_infra.go`
**Lines:** 164-179
**Change:** When `actx.TenantID != ""` (header present), always verify credential:
- If `tokenTenant != ""` → cross-check consistency (already done)
- If `tokenTenant == ""` → require either:
  - Valid Bearer token/cookie with matching tenant
  - `--trust-gateway-headers=true` (explicit opt-in for trusted gateway deployment)
- **Never** allow header-only pass-through regardless of `requireAuth` setting

The `requireAuth` flag should only affect behavior when **no tenant header is present**:
- `requireAuth=true` + no header → 401
- `requireAuth=false` + no header + demo → 400 (or demo auto-fill if new flag set)
- `requireAuth=false` + no header + non-demo → 400

#### Fix 1.3: Federation Path Demo Fallback
**File:** `internal/controlplane/http_infra.go`
**Lines:** 142-146
**Change:** Same as Fix 1.1 - remove demo auto-fill for federated requests.

### Phase 2: Verify `defaultDenyMiddleware` Allowlist (PRIORITY: HIGH)

**File:** `internal/controlplane/http_infra.go` (find `defaultDenyMiddleware`)
**Action:** Ensure allowlist includes all intentionally public routes:
- `/`, `/assets/*`, `/enterprise/*`
- `/healthz`, `/readyz`, `/version`
- `/install.sh`, `/bin/opsmesh-agent`
- `/api/v1/auth/register`, `/api/v1/auth/login`
- `/api/v1/license` (per comment "需登录" but not enterprise-gated)
- `/metrics`
- `/api/services*`, `/api/traces*`

### Phase 3: Add Integration Tests (PRIORITY: MEDIUM)

**File:** New test file or existing test suite
**Tests:**
1. Request with `X-Tenant-ID: victim` + no token → 401/403 (not 200)
2. Request with `X-Tenant-ID: victim` + `--trust-gateway-headers` → 200 (if gateway trusted)
3. Demo mode request without credentials → 401 (not auto-filled)
4. All 18 anonymous routes return expected status without auth
5. Cross-tenant access attempts blocked

---

## 5. Risk Assessment

| Risk | Likelihood | Impact | Mitigation |
|------|------------|--------|------------|
| Breaking existing demo deployments | Medium | Low | Document migration; add `--demo-auto-auth` flag |
| Breaking `requireAuth=false` deployments | High | High | This is the security fix - deployments MUST enable proper auth or `--trust-gateway-headers` |
| `defaultDenyMiddleware` blocking legitimate public routes | Low | Medium | Comprehensive allowlist + integration tests |

---

## 6. Implementation Order

1. **Fix 1.1** - Remove demo auto-fill (simplest, lowest risk)
2. **Fix 1.2** - Enforce credential verification with tenant header (core security fix)
3. **Fix 1.3** - Federation demo fallback
4. **Phase 2** - Verify/fix `defaultDenyMiddleware` allowlist
5. **Phase 3** - Add integration tests

---

## 7. Files to Modify

1. `internal/controlplane/http_infra.go` - Core fixes (1.1, 1.2, 1.3, Phase 2)
2. `internal/controlplane/server.go` or config - Add `--demo-auto-auth` flag if needed
3. Test files - Integration tests for the fixes

---

*Plan created: 2026-12-05*
*Based on analysis of server_lifecycle.go, http_infra.go, server_tasks.go, server_devices.go, server_audits.go*