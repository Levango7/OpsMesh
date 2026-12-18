package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opsmesh.io/log-svc/internal/service"
	"opsmesh.io/log-svc/pkg/logstore"

	"github.com/Levango7/OpsMesh/pkg/tenant"
)

func newTestMux(t *testing.T) (*http.ServeMux, logstore.LogStore) {
	t.Helper()
	st := logstore.NewMemory(100)
	mux := http.NewServeMux()
	New(service.NewService(st)).Register(mux)
	return mux, st
}

func doGET(t *testing.T, mux *http.ServeMux, tenantID, target string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(tenant.WithTenantID(req.Context(), tenantID))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var body map[string]interface{}
	_ = json.Unmarshal(rr.Body.Bytes(), &body)
	return rr, body
}

func seed(t *testing.T, st logstore.LogStore) {
	t.Helper()
	ctx := context.Background()
	for _, e := range []*logstore.Entry{
		{TenantID: "t1", DeviceID: "d1", Level: "error", Source: "agent", Message: "boom"},
		{TenantID: "t1", DeviceID: "d2", Level: "info", Source: "task", Message: "ok"},
		{TenantID: "t2", DeviceID: "d9", Level: "error", Source: "agent", Message: "other-tenant"},
	} {
		if err := st.Append(ctx, e); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
}

func TestSearchLogsIsTenantScoped(t *testing.T) {
	mux, st := newTestMux(t)
	seed(t, st)

	rr, body := doGET(t, mux, "t1", "/api/v1/logs")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rr.Code, rr.Body.String())
	}
	entries, _ := body["entries"].([]interface{})
	if len(entries) != 2 {
		t.Fatalf("t1 should see 2 entries, got %d (%v)", len(entries), body)
	}
	for _, raw := range entries {
		if got := raw.(map[string]interface{})["tenant_id"]; got != "t1" {
			t.Fatalf("cross-tenant leak: tenant_id=%v", got)
		}
	}
}

func TestSearchLogsIgnoresQueryTenantID(t *testing.T) {
	mux, st := newTestMux(t)
	seed(t, st)

	// 攻击面：调用方在 query 里塞 tenant_id=t2，仍只能拿到自己（t1）的数据。
	rr, body := doGET(t, mux, "t1", "/api/v1/logs?tenant_id=t2")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	entries, _ := body["entries"].([]interface{})
	if len(entries) != 2 {
		t.Fatalf("query tenant_id must be ignored; got %d entries", len(entries))
	}
	for _, raw := range entries {
		if got := raw.(map[string]interface{})["tenant_id"]; got != "t1" {
			t.Fatalf("tenant_id in query caused leak: %v", got)
		}
	}
}

func TestSearchLogsFiltersByLevel(t *testing.T) {
	mux, st := newTestMux(t)
	seed(t, st)

	rr, body := doGET(t, mux, "t1", "/api/v1/logs?level=error")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	entries, _ := body["entries"].([]interface{})
	if len(entries) != 1 {
		t.Fatalf("level=error should yield 1 t1 entry, got %d", len(entries))
	}
}

func TestStatsAndSources(t *testing.T) {
	mux, st := newTestMux(t)
	seed(t, st)

	rr, body := doGET(t, mux, "t1", "/api/v1/logs/stats")
	if rr.Code != http.StatusOK {
		t.Fatalf("stats status = %d", rr.Code)
	}
	if body["total_entries"].(float64) != 2 {
		t.Fatalf("total_entries = %v, want 2", body["total_entries"])
	}
	if body["error_count"].(float64) != 1 {
		t.Fatalf("error_count = %v, want 1", body["error_count"])
	}

	rr2, body2 := doGET(t, mux, "t1", "/api/v1/logs/sources")
	if rr2.Code != http.StatusOK {
		t.Fatalf("sources status = %d", rr2.Code)
	}
	srcs, _ := body2["sources"].([]interface{})
	if len(srcs) != 2 { // agent, task
		t.Fatalf("sources = %v, want 2 distinct", srcs)
	}
}

func TestBadTimeIsRejected(t *testing.T) {
	mux, _ := newTestMux(t)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs?from=not-a-time", nil)
	req = req.WithContext(tenant.WithTenantID(req.Context(), "t1"))
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

// failingStore 模拟存储层故障，错误文本故意带内部细节（地址/DSN），
// 用于验证 500 响应只回固定脱敏文案、不把内部错误回吐给调用方。
type failingStore struct{}

var errStoreDown = errors.New("dial tcp 10.0.0.9:3306: DSN opsmesh:secret@tcp(mysql:3306)/opsmesh refused")

func (failingStore) Append(context.Context, *logstore.Entry) error { return errStoreDown }
func (failingStore) Query(context.Context, logstore.Query) ([]logstore.Entry, error) {
	return nil, errStoreDown
}
func (failingStore) Close() error { return nil }

func TestInternalErrorResponseIsSanitized(t *testing.T) {
	mux := http.NewServeMux()
	New(service.NewService(failingStore{})).Register(mux)

	for _, path := range []string{"/api/v1/logs", "/api/v1/logs/stats", "/api/v1/logs/sources"} {
		rr, body := doGET(t, mux, "t1", path)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("%s status = %d, want 500 (body=%s)", path, rr.Code, rr.Body.String())
		}
		if got, _ := body["error"].(string); got != "internal server error" {
			t.Errorf("%s error = %q, want fixed sanitized message", path, got)
		}
		if strings.Contains(rr.Body.String(), "DSN") || strings.Contains(rr.Body.String(), "10.0.0.9") {
			t.Errorf("%s leaked internal error detail: %s", path, rr.Body.String())
		}
	}
}
