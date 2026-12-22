package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

func newDBPGExtTestServer() *Server {
	return &Server{
		store:       store.NewMemoryStore(),
		cfg:         &config.Config{TaskMaxRetries: 1, Demo: false, TrustGatewayHeaders: true},
		requireAuth: false,
	}
}

func dbpgPost(t *testing.T, s *Server, path string, h http.HandlerFunc, body map[string]interface{}, tenant string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenant)
	req.Header.Set("X-User-Id", "audit")
	req.Header.Set("X-User-Roles", "admin")
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// TestDBPGExtTable covers unknown action, missing deviceID, valid, injection.
func TestDBPGExtTable(t *testing.T) {
	s := newDBPGExtTestServer()

	// unknown action
	rec := dbpgPost(t, s, "/api/v1/db/postgresql/extensions", s.handleDBPGExtensions, map[string]interface{}{
		"deviceID": "dev-1", "action": "nope",
	}, "default")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown action: got %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// missing deviceID
	rec = dbpgPost(t, s, "/api/v1/db/postgresql/extensions", s.handleDBPGExtensions, map[string]interface{}{
		"action": "list-installed",
	}, "default")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing deviceID: got %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// valid
	rec = dbpgPost(t, s, "/api/v1/db/postgresql/extensions", s.handleDBPGExtensions, map[string]interface{}{
		"deviceID": "dev-1", "action": "list-installed",
	}, "default")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid: got %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp["taskID"] == nil || resp["taskID"] == "" {
		t.Fatalf("valid: missing taskID: %s", rec.Body.String())
	}

	// injection attempts rejected (extensionName)
	for _, p := range []string{`x;id`, `$(id)`, "`id`", "a b", "a/b"} {
		rec = dbpgPost(t, s, "/api/v1/db/postgresql/extensions", s.handleDBPGExtensions, map[string]interface{}{
			"deviceID": "dev-1", "action": "install", "extensionName": p,
		}, "default")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("injection ext=%q: got %d, want 400: %s", p, rec.Code, rec.Body.String())
		}
	}

	// cross-tenant
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: "dev-ct", TenantID: "other", State: "online"})
	rec = dbpgPost(t, s, "/api/v1/db/postgresql/extensions", s.handleDBPGExtensions, map[string]interface{}{
		"deviceID": "dev-ct", "action": "list-installed",
	}, "default")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant: got %d, want 403: %s", rec.Code, rec.Body.String())
	}
}
