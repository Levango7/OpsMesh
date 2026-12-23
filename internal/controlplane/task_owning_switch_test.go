package controlplane

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/controlplane/cutover"
)

func TestHandleTaskOwningSwitch_HotToggleImmediate(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_OWNS_NEW_TASKS", "true")
	t.Setenv("OPSMESH_SERVICE_PROXY", "")
	rt := cutover.NewRouter(nil)
	if !rt.RouteTaskCreate() {
		t.Fatal("前置：总闸开 + owns=true 时 RouteTaskCreate 应为 true")
	}
	s := newHATestServer()
	auth := loginAsAdmin(t, s)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/service-routing/task-owning", strings.NewReader(`{"ownsNewTasks":false}`))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if got := os.Getenv("TASK_SVC_OWNS_NEW_TASKS"); got != "false" {
		t.Fatalf("env 应被置为 false，got %q", got)
	}
	if rt.RouteTaskCreate() {
		t.Fatal("toggle 后 RouteTaskCreate 应立即为 false（Router 无缓存读 env）")
	}
	if !strings.Contains(rec.Body.String(), `"ownsNewTasks":false`) || !strings.Contains(rec.Body.String(), `"source":"runtime"`) {
		t.Fatalf("响应不符: %s", rec.Body.String())
	}
}

func TestHandleTaskOwningSwitch_AuthAndValidation(t *testing.T) {
	s := newHATestServer()
	// 无凭证 → 401
	rec := httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/service-routing/task-owning", strings.NewReader(`{"ownsNewTasks":false}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无凭证应 401，got %d", rec.Code)
	}
	// 网关头 operator（无 platform:write）→ 403
	s.cfg.TrustGatewayHeaders = true
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/service-routing/task-owning", strings.NewReader(`{"ownsNewTasks":false}`))
	req.Header.Set("X-User-Roles", "operator")
	rec = httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("operator 应 403，got %d body=%s", rec.Code, rec.Body.String())
	}
	// admin 错 body → 400
	auth := loginAsAdmin(t, s)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/service-routing/task-owning", strings.NewReader(`{}`))
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 ownsNewTasks 应 400，got %d", rec.Code)
	}
	// GET → 405
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/service-routing/task-owning", nil)
	rec = httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应 405，got %d", rec.Code)
	}
}
