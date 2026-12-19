package http

import (
	"net/http"
	"testing"
)

// Standalone canary rollout creates tasks for opaque device IDs without
// resolving their device/agent binding. Until that is wired, the routes must
// advertise unavailability rather than issuing executable tasks.
func TestCanaryRoutesAreExplicitlyUnavailable(t *testing.T) {
	mux := newTestGateway(t)
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/tasks/canary"},
		{http.MethodGet, "/api/v1/tasks/canary/canary-1"},
		{http.MethodPost, "/api/v1/tasks/canary/canary-1/advance"},
	}
	for _, route := range routes {
		rec := doReq(t, mux, route.method, route.path, `{}`)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s: code=%d, want 501; body=%s", route.method, route.path, rec.Code, rec.Body.String())
		}
	}
}
