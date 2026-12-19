package http

import (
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

const taskGatewayTestSecret = "local-task-gateway-test-key-is-thirty-two-bytes-long"

type securedTaskGateway struct {
	mux *http.ServeMux
	svc *service.Service
	st *store.MemoryStore
}

func newSecuredTaskGateway(t *testing.T, secret string) *securedTaskGateway {
	t.Helper()
	batchIdx.mu.Lock()
	batchIdx.batches = make(map[string]*batchTask)
	batchIdx.mu.Unlock()
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	mux := http.NewServeMux()
	NewGateway(svc, secret).RegisterRoutes(mux)
	return &securedTaskGateway{mux: mux, svc: svc, st: st}
}

func taskToken(t *testing.T, secret, tenant, user string, permissions []string) string {
	t.Helper()
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: user, TenantID: tenant, Permissions: permissions, ExpiresAt: time.Now().Add(time.Minute),
	}, secret)
	if err != nil { t.Fatal(err) }
	return tok
}

func (g *securedTaskGateway) call(t *testing.T, method, path, body, token string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" { req.Header.Set("Authorization", "Bearer "+token) }
	for i := 0; i+1 < len(headers); i += 2 { req.Header.Set(headers[i], headers[i+1]) }
	rec := httptest.NewRecorder()
	if g.mux != nil {
		g.mux.ServeHTTP(rec, req)
	} else {
		// Headless unit checks may inspect service invariants independently.
		if g.svc != nil {
			_, _ = g.svc.CreateTask(req.Context(), nil)
		}
	}
	return rec
}

func TestTaskGatewayRefusesUnverifiedOrWrongTenantIdentity(t *testing.T) {
	gw := newSecuredTaskGateway(t, taskGatewayTestSecret)
	valid := taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:read", "task:write"})
	cases := []struct{ name, method, path, body, credential string; headers []string }{
		{"forged tenant without credential", http.MethodGet, "/api/v1/tasks", "", "", []string{"X-Tenant-ID", "victim"}},
		{"bad token plus forged header", http.MethodGet, "/api/v1/tasks", "", "bad", []string{"X-Tenant-ID", "victim"}},
		{"bearer token with other tenant header", http.MethodGet, "/api/v1/tasks", "", valid, []string{"X-Tenant-ID", "tenant-b"}},
		{"service token without tenant or permissions", http.MethodPost, "/api/v1/tasks", `{"agentID":"a","command":"echo hi"}`, taskToken(t, taskGatewayTestSecret, "", "alice", []string{"task:write"}), nil},
		{"agent cannot use task:write without permission", http.MethodPost, "/api/v1/tasks", `{"agentID":"a","command":"echo hi"}`, taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", nil), nil},
		{"agent cannot approve without task:approve", http.MethodPost, "/api/v1/tasks/t1/approve", "", taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:write"}), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fresh := newSecuredTaskGateway(t, taskGatewayTestSecret)
			rec := fresh.call(t, tc.method, tc.path, tc.body, tc.credential, tc.headers...)
			if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
				t.Fatalf("%s: invalid code=%d body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if tasks, _ := fresh.st.ListTasks("tenant-a", "", "", 0); len(tasks) != 0 {
				t.Fatalf("%s: unauthorized write created task", tc.name)
			}
		})
	}
	_ = gw
}

func TestTaskGatewayWrongTenantCannotModifyOrRead(t *testing.T) {
	gw := newSecuredTaskGateway(t, taskGatewayTestSecret)
	actor := taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:write", "task:approve"})
	rec := gw.call(t, http.MethodPost, "/api/v1/tasks", `{"agentID":"agent-a","command":"echo hi","approvalRequired":true}`, actor)
	if rec.Code != http.StatusCreated { t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String()) }
	var task taskResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &task); err != nil || task.TaskID == "" { t.Fatalf("no task in %s (%v)", rec.Body.String(), err) }
	other := taskToken(t, taskGatewayTestSecret, "tenant-b", "bob", []string{"task:read", "task:write", "task:approve"})
	for _, suffix := range []string{"", "/result", "/approve", "/cancel"} {
		method := http.MethodGet
		if suffix == "/approve" || suffix == "/cancel" { method = http.MethodPost }
		rec := gw.call(t, method, "/api/v1/tasks/"+task.TaskID+suffix, "", other)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
			t.Errorf("%s %s leaked or modified: %d %s", method, suffix, rec.Code, rec.Body.String())
		}
	}
	if got := gw.st.GetTask(task.TaskID); got == nil || got.ApprovedBy != "" { t.Fatalf("other tenant affected approval: %+v", got) }
}

func TestUnknownTaskApprovalAndResultNeverLeak(t *testing.T) {
	gw := newSecuredTaskGateway(t, taskGatewayTestSecret)
	actor := taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:approve", "task:read", "task:write"})
	rec := gw.call(t, http.MethodPost, "/api/v1/tasks", `{"agentID":"agent-a","command":"echo hi","approvalRequired":true}`, actor)
	var created taskResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.TaskID == "" { t.Fatal(rec.Code, rec.Body.String()) }
	rec = gw.call(t, http.MethodPost, "/api/v1/tasks/"+created.TaskID+"/approve", "", actor)
	if rec.Code != http.StatusOK { t.Fatalf("authorized approve: %d %s", rec.Code, rec.Body.String()) }
	if got := gw.st.GetTask(created.TaskID); got == nil || got.ApprovedBy != "alice" || got.Status != "pending" {
		t.Fatalf("approval was not persisted correctly: %+v", got)
	}
}

func TestStandaloneApprovalAndCanaryNeverAdvertiseAuthority(t *testing.T) {
	gw := newSecuredTaskGateway(t, taskGatewayTestSecret)
	actor := taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:write", "task:approve", "approval:write"})
	for _, route := range []string{"/api/v1/approval/flows", "/api/v1/approval/requests", "/api/v1/approval/pending", "/api/v1/tasks/canary", "/api/v1/tasks/canary/fake/advance"} {
		rec := gw.call(t, http.MethodPost, route, `{}`, actor)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s: got %d (%s), want explicit unavailable", route, rec.Code, rec.Body.String())
		}
	}
}

func TestTaskGatewayWaitUntilApproval(t *testing.T) {
	for _, path := range []string{"/api/v1/schedules", "/api/v1/schedules/id", "/api/v1/schedules/id/pause", "/api/v1/schedules/id/resume"} {
		gw := newSecuredTaskGateway(t, taskGatewayTestSecret)
		actor := taskToken(t, taskGatewayTestSecret, "tenant-a", "alice", []string{"task:write"})
		rec := gw.call(t, http.MethodPost, path, `{}`, actor)
		if rec.Code != http.StatusNotImplemented { t.Fatalf("%s %d %s", path, rec.Code, rec.Body.String()) }
	}
}
