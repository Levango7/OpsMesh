// gateway_tenant_test.go — Finding A 跨租户负例：schedules 列表不再允许
// default 租户被 ?tenantID= 覆盖为他租户；自报他租户返回 403。
package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/pkg/tenant"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/approval"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

// newTenantTaskGateway 与 main.go 同挂法：业务路由挂 tenant.RequireTenant。
func newTenantTaskGateway(t *testing.T) http.Handler {
	t.Helper()
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	svc.SetCanaryStore(st)
	g := NewGateway(svc, "")
	g.SetApprovalEngine(approval.New())
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	return tenant.RequireTenant("")(mux)
}

func doTenantTaskReq(t *testing.T, h http.Handler, tenantID, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFindingA_TaskSvc_ScheduleListTenantScope(t *testing.T) {
	h := newTenantTaskGateway(t)

	// 两个租户各建一个定时任务（body 不传 tenantID，强制落已验签租户）。
	ids := map[string]string{}
	for _, tc := range []struct{ tenantID, name string }{
		{"tenant-a", "sched-a"},
		{"tenant-b", "sched-b"},
	} {
		rec := doTenantTaskReq(t, h, tc.tenantID, http.MethodPost, "/api/v1/schedules",
			`{"name":"`+tc.name+`","cronExpr":"0 * * * *","taskType":"shell","command":"echo hi"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create schedule %s: got %d, body=%s", tc.tenantID, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"tenantID":"`+tc.tenantID+`"`) {
			t.Fatalf("schedule tenant not forced to ctx: %s", rec.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
			t.Fatalf("decode schedule id: %v body=%s", err, rec.Body.String())
		}
		ids[tc.tenantID] = created.ID
	}

	// tenant-a 自报 tenant-b → 403（修复前 default 分支/show 覆盖路径的同类风险）。
	rec := doTenantTaskReq(t, h, "tenant-a", http.MethodGet, "/api/v1/schedules?tenantID=tenant-b", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("list schedules cross-tenant query: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	// tenant-a 默认列表：只看到自家任务，不泄漏 sched-b。
	rec = doTenantTaskReq(t, h, "tenant-a", http.MethodGet, "/api/v1/schedules", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list own schedules: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sched-b") || !strings.Contains(rec.Body.String(), "sched-a") {
		t.Fatalf("schedule list scope wrong: %s", rec.Body.String())
	}
	// 同租户自报仍 200。
	if rec = doTenantTaskReq(t, h, "tenant-a", http.MethodGet, "/api/v1/schedules?tenantID=tenant-a", ""); rec.Code != http.StatusOK {
		t.Fatalf("list own schedules with matching query: got %d, body=%s", rec.Code, rec.Body.String())
	}
	// default 身份（无租户头直连）也不能用 ?tenantID=tenant-b 读他租户。
	// 注：RequireTenant 下无头即 403；此处给 default 头模拟 default 租户身份。
	rec = doTenantTaskReq(t, h, "default", http.MethodGet, "/api/v1/schedules?tenantID=tenant-b", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("default tenant query override: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// 按 ID 访问/改/停/启/删他租户定时任务 → 全部 403。
	bID := ids["tenant-b"]
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/v1/schedules/" + bID, ""},
		{http.MethodPut, "/api/v1/schedules/" + bID, `{"name":"pwned"}`},
		{http.MethodPost, "/api/v1/schedules/" + bID + "/pause", ""},
		{http.MethodPost, "/api/v1/schedules/" + bID + "/resume", ""},
		{http.MethodDelete, "/api/v1/schedules/" + bID, ""},
	} {
		rec = doTenantTaskReq(t, h, "tenant-a", tc.method, tc.path, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s: got %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	// tenant-b 自己的任务未被改动。
	rec = doTenantTaskReq(t, h, "tenant-b", http.MethodGet, "/api/v1/schedules/"+bID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sched-b") {
		t.Fatalf("tenant-b schedule changed or unreadable: %d %s", rec.Code, rec.Body.String())
	}

	// 同租户按 ID 读写正常；PUT body 自报他租户被 403，改不改归属以已验签为准。
	aID := ids["tenant-a"]
	if rec = doTenantTaskReq(t, h, "tenant-a", http.MethodGet, "/api/v1/schedules/"+aID, ""); rec.Code != http.StatusOK {
		t.Fatalf("own schedule get: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec = doTenantTaskReq(t, h, "tenant-a", http.MethodPost, "/api/v1/schedules/"+aID+"/pause", ""); rec.Code != http.StatusOK {
		t.Fatalf("own schedule pause: got %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec = doTenantTaskReq(t, h, "tenant-a", http.MethodPut, "/api/v1/schedules/"+aID, `{"name":"renamed","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("own schedule put: got %d, body=%s", rec.Code, rec.Body.String())
	}
}
