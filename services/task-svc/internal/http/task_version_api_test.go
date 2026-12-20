package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func TestExpectedVersionHTTPConflictAndSuccess(t *testing.T) {
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	g := NewGateway(svc, taskGatewayTestSecret)
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	if _, err := st.CreateTask(&models.Task{
		TaskID: "ver-1", AgentID: "agent-1", TenantID: "default",
		Status: models.TaskStatusPendingApproval,
	}); err != nil {
		t.Fatal(err)
	}
	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/ver-1/approve", `{"expectedVersion":5}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale expectedVersion: code=%d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, mux, http.MethodPost, "/api/v1/tasks/ver-1/approve", `{"expectedVersion":0}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("matching expectedVersion: code=%d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["version"] != float64(1) {
		t.Fatalf("response version=%v, want 1; body=%s", body["version"], strings.TrimSpace(rec.Body.String()))
	}
	_ = httptest.NewRecorder
}
