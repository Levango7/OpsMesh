// escalation_http_tenant_test.go — Finding A 跨租户负例（已验签上下文租户 A + 自报租户 B）。
package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/escalation"
)

// newTenantEscalationMux 与 main.go 同挂法：escalation 路由包 tenant.RequireTenant。
func newTenantEscalationMux(t *testing.T) (*http.ServeMux, *escalation.Escalator) {
	t.Helper()
	esc := escalation.NewEscalator()
	t.Cleanup(esc.Stop)
	mux := http.NewServeMux()
	NewEscalationHandler(esc).RegisterRoutes(mux)
	return mux, esc
}

func doTenantEscReq(t *testing.T, mux *http.ServeMux, tenantID, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	rec := httptest.NewRecorder()
	tenant.RequireTenant("")(mux).ServeHTTP(rec, req)
	return rec
}

func TestFindingA_Escalation_PolicyAndScheduleScope(t *testing.T) {
	mux, _ := newTenantEscalationMux(t)

	// 替 tenant-b 建策略/排班 → 403。
	for _, tc := range []struct {
		path string
		body map[string]any
	}{
		{policiesPath, map[string]any{"id": "evil-p", "tenant_id": "tenant-b", "enabled": true}},
		{schedulesPath, map[string]any{"id": "evil-s", "tenant_id": "tenant-b"}},
	} {
		rec := doTenantEscReq(t, mux, "tenant-a", http.MethodPost, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s cross-tenant: got %d, want 403; body=%s", tc.path, rec.Code, rec.Body.String())
		}
	}
	// 不传租户：强制落已验签租户 A。
	rec := doTenantEscReq(t, mux, "tenant-a", http.MethodPost, policiesPath, map[string]any{"id": "p-a", "name": "a", "enabled": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create own policy: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tenant_id":"tenant-a"`) {
		t.Fatalf("policy tenant not forced to ctx: %s", rec.Body.String())
	}
	rec = doTenantEscReq(t, mux, "tenant-b", http.MethodPost, policiesPath, map[string]any{"id": "p-b", "name": "b", "enabled": true})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create policy b: got %d, body=%s", rec.Code, rec.Body.String())
	}

	// 列表：默认只返回本租户；自报他租户 → 403。
	rec = doTenantEscReq(t, mux, "tenant-a", http.MethodGet, policiesPath, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "p-a") || strings.Contains(rec.Body.String(), "p-b") {
		t.Fatalf("policy list scope wrong: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{
		policiesPath + "?tenant_id=tenant-b",
		schedulesPath + "?tenant_id=tenant-b",
	} {
		rec = doTenantEscReq(t, mux, "tenant-a", http.MethodGet, path, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET %s cross-tenant: got %d, want 403; body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestFindingA_Escalation_ActiveAndOnCallScope(t *testing.T) {
	mux, esc := newTenantEscalationMux(t)

	// 两个租户各一个活动升级（策略经 engine 直建，模拟告警触发）。
	for _, p := range []*escalation.EscalationPolicy{
		{ID: "p-a", TenantID: "tenant-a", Enabled: true},
		{ID: "p-b", TenantID: "tenant-b", Enabled: true},
	} {
		if err := esc.AddPolicy(p); err != nil {
			t.Fatal(err)
		}
	}
	for _, pair := range [][2]string{{"alert-a", "p-a"}, {"alert-b", "p-b"}} {
		if _, err := esc.StartEscalation(pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}

	// 活动升级：tenant-a 只看到 alert-a，不泄漏 alert-b；自报 B → 403。
	rec := doTenantEscReq(t, mux, "tenant-a", http.MethodGet, activePath, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alert-a") || strings.Contains(rec.Body.String(), "alert-b") {
		t.Fatalf("active escalations scope wrong: %d %s", rec.Code, rec.Body.String())
	}
	rec = doTenantEscReq(t, mux, "tenant-a", http.MethodGet, activePath+"?tenant_id=tenant-b", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("active escalations cross-tenant query: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// 值班：tenant-b 的排班当前有人值班；tenant-a 按 schedule_id 读 → 403，按自己 → 404；
	// tenant-b 自己读 → 200。
	now := time.Now()
	if err := esc.AddSchedule(&escalation.OnCallSchedule{
		ID:       "sched-b",
		TenantID: "tenant-b",
		Entries: []escalation.OnCallEntry{{
			UserID:    "bob",
			StartTime: now.Add(-time.Hour),
			EndTime:   now.Add(time.Hour),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if rec = doTenantEscReq(t, mux, "tenant-a", http.MethodGet, onCallPath+"?schedule_id=sched-b", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant-a read tenant-b on-call by schedule_id: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if rec = doTenantEscReq(t, mux, "tenant-a", http.MethodGet, onCallPath, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("tenant-a default on-call: got %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if rec = doTenantEscReq(t, mux, "tenant-b", http.MethodGet, onCallPath, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "bob") {
		t.Fatalf("tenant-b own on-call: got %d, body=%s", rec.Code, rec.Body.String())
	}
}
