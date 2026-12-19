package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/pkg/auth"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

func newTestGateway(t *testing.T) *http.ServeMux {
	t.Helper()
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	g := NewGateway(svc, taskGatewayTestSecret)
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	return mux
}

func doReq(t *testing.T, mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{
		ServiceID: "test-operator", TenantID: "default", Permissions: []string{"*"},
		ExpiresAt: time.Now().Add(time.Hour),
	}, taskGatewayTestSecret)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// Standalone task-svc batch is withdrawn: the device registry lives in the
// controlplane. Both creating a batch and reading a batch index must say so
// explicitly rather than issue tasks for arbitrary device IDs.
func TestStandaloneBatchIsWithdrawn(t *testing.T) {
	mux := newTestGateway(t)
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["dev-1"],"command":"echo hi"}`},
		{http.MethodGet, "/api/v1/tasks/batch/batch-x", ""},
	} {
		rec := doReq(t, mux, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s: code=%d, want 501; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
