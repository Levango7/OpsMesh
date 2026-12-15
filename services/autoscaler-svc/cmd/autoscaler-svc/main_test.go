package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/evaluator"
	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/handler"
	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/k8s"
	"github.com/Levango7/OpsMesh/services/autoscaler-svc/internal/service"
)

// TestProbeEndpointsBypassTenantEnforcement 钉死 autoscaler-svc 的租户装配口径：
// 探针/版本端点不带 X-Tenant-ID 必须可达（否则容器恒 unhealthy），而业务路由
// 仍必须经 RequireTenant。测试直接调用 buildMux——即 main 的装配面。
func TestProbeEndpointsBypassTenantEnforcement(t *testing.T) {
	eng := evaluator.NewEvaluator(func() time.Time { return time.Unix(0, 0) })
	svc := service.NewService(eng, nil, k8s.NewClient())
	h := handler.NewHandler(svc)
	mux := buildMux(h, "")

	// infra 路由：无租户头也必须 200。
	for _, path := range []string{"/health", "/ready", "/version", "/api/v1/health"} {
		req := httptest.NewRequest(http.MethodGet, path, nil) // 故意不带 X-Tenant-ID
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s 无租户头应为 200（探针可达），实际 %d", path, rec.Code)
		}
	}

	// 业务路由：无租户头必须被 RequireTenant 拒掉（403）。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/rules", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("/api/v1/rules 无租户头应为 403（租户校验），实际 %d", rec.Code)
	}

	// 业务路由：带租户头应越过租户校验（进入 handler，非 403）。
	req = httptest.NewRequest(http.MethodGet, "/api/v1/rules", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Errorf("/api/v1/rules 带租户头不应 403，实际 %d", rec.Code)
	}
}
