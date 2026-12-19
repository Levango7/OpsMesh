package http

import (
	"net/http"
	"testing"
)

// The in-memory standalone approval engine is not bound to task admission or
// LEVEE governance. These routes must not pretend to be an approval authority.
func TestApprovalRoutesAreExplicitlyUnavailable(t *testing.T) {
	mux := newTestGateway(t)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/approval/flows"},
		{http.MethodPost, "/api/v1/approval/flows"},
		{http.MethodGet, "/api/v1/approval/flows/flow-1"},
		{http.MethodPost, "/api/v1/approval/requests"},
		{http.MethodGet, "/api/v1/approval/requests/req-1"},
		{http.MethodPost, "/api/v1/approval/requests/req-1/approve"},
		{http.MethodPost, "/api/v1/approval/requests/req-1/reject"},
		{http.MethodGet, "/api/v1/approval/pending"},
	}
	for _, route := range routes {
		rec := doReq(t, mux, route.method, route.path, `{}`)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s: code=%d, want 501; body=%s", route.method, route.path, rec.Code, rec.Body.String())
		}
	}
}
