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

// TestTaskOwningSwitch_DoesNotWithdrawProxyTraffic 钉住 D-1 ① 后的真实语义（2026-12-27 评估复核）：
// 代理模式（TASK_SVC_PROXY_ENABLED=true + 外部 task-svc）下，增量开关热切只改归属标记，
// 不改变 taskSvcProxied 判据——即「软回退不撤流量」；撤流量必须硬回退（总闸 false + 重启）。
// 该测试保护 service-routing 的 note 文案与行为不再回退成「软回退=撤流量」的旧承诺。
func TestTaskOwningSwitch_DoesNotWithdrawProxyTraffic(t *testing.T) {
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_OWNS_NEW_TASKS", "true")
	t.Setenv("OPSMESH_SERVICE_PROXY", "")
	s := newHATestServer()
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052" // 外部 task-svc（非本机嵌入）
	if !s.taskSvcProxied() {
		t.Fatal("前置：总闸开 + 外部 task-svc 时 taskSvcProxied 应为 true")
	}
	auth := loginAsAdmin(t, s)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/service-routing/task-owning", strings.NewReader(`{"ownsNewTasks":false}`))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	s.handleTaskOwningSwitch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if !s.taskSvcProxied() {
		t.Fatal("软回退后 taskSvcProxied 必须仍为 true（代理模式不撤流量；撤流量须 TASK_SVC_PROXY_ENABLED=false+重启）")
	}
	if !strings.Contains(rec.Body.String(), "不撤回代理流量") {
		t.Fatalf("toggle 响应 note 应明确不撤回代理流量: %s", rec.Body.String())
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
