package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/pkg/auth"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func resetBatchResolver(t *testing.T, resolver BatchResolver) {
	t.Helper()
	t.Cleanup(func() { ConfigureBatchTargets(nil, nil) })
	ConfigureBatchTargets(resolver, nil)
}

func TestBatchTargetBindingRejectsWrongTenantAndMissingAgent(t *testing.T) {
	t.Run("wrong tenant", func(t *testing.T) {
		mux := newTestGateway(t)
		resetBatchResolver(t, func(_ context.Context, tenant, device string) (string, error) {
			if tenant == "default" && device == "dev-1" { return "agent-1", nil }
			return "", errTenantMismatch
		})
		body := `{"deviceIDs":["dev-2","dev-1"],"command":"echo hello"}`
		rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", body)
		var response struct { Tasks []struct { TaskID string `json:"taskID"`; Error string `json:"error"` } `json:"tasks"` }
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
		if rec.Code != http.StatusCreated || len(response.Tasks) != 2 || response.Tasks[0].TaskID != "" || response.Tasks[0].Error == "" {
			t.Fatalf("must not execute other tenant's target: code=%d response=%+v", rec.Code, response)
		}
	})
	t.Run("device is not an agent", func(t *testing.T) {
		mux := newTestGateway(t)
		resetBatchResolver(t, func(context.Context, string, string) (string, error) { return "", nil })
		rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["agent-1"],"command":"echo hello"}`)
		if rec.Code != http.StatusCreated { t.Fatal(rec.Code, rec.Body.String()) }
		var response struct { Tasks []struct { TaskID string `json:"taskID"`; Error string `json:"error"` } `json:"tasks"` }
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
		if len(response.Tasks) != 1 || response.Tasks[0].TaskID != "" || response.Tasks[0].Error == "" {
			t.Fatalf("device must map through binding instead of being filled as agent ID: %s", rec.Body.String())
		}
	})
}

func TestBatchUnavailableWhenDeviceBindingNotConfigured(t *testing.T) {
	ConfigureBatchTargets(nil, nil)
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	mux := http.NewServeMux()
	NewGateway(svc, taskGatewayTestSecret).RegisterRoutes(mux)
	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["dev-1"],"command":"echo hello"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured batch binding: code=%d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if tasks, _ := st.ListTasks("default", "", "", 0); len(tasks) != 0 {
		t.Fatalf("unconfigured resolver still created tasks: %v", tasks)
	}
}

func TestBatchTargetWithValidJWTAndTenantMapsDeviceToAgent(t *testing.T) {
	const secret = "this-secret-is-long-enough-for-test-only"
	token, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: "operator", TenantID: "tenant-a", ExpiresAt: time.Now().Add(time.Minute),
	}, secret)
	if err != nil { t.Fatal(err) }
	resetBatchResolver(t, func(_ context.Context, tenant, device string) (string, error) {
		if tenant != "tenant-a" || device != "dev-1" { return "", errTenantMismatch }
		return "agent-physically-bound", nil
	})
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	mux := http.NewServeMux()
	NewGateway(svc, secret).RegisterRoutes(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/batch-exec", strings.NewReader(`{"deviceIDs":["dev-1"],"command":"echo hello"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("code=%d, body=%s", rec.Code, rec.Body.String()) }
	var response struct { Tasks []struct { TaskID string `json:"taskID"` } `json:"tasks"` }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	if len(response.Tasks) != 1 || response.Tasks[0].TaskID == "" { t.Fatalf("no task created: %s", rec.Body.String()) }
	got := st.GetTask(response.Tasks[0].TaskID)
	if got == nil || got.AgentID != "agent-physically-bound" || got.TenantID != "tenant-a" {
		t.Fatalf("wrong resolved task: %+v", got)
	}
}
