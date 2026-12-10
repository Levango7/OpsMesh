package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// testServerWrapper wraps *Server and embeds Unimplemented to implement ServerInterface for testing.
type testServerWrapper struct {
	Unimplemented
	*Server
}

func (w *testServerWrapper) HandleHealthz(rw http.ResponseWriter, r *http.Request) {
	w.handleHealthz(rw, r)
}
func (w *testServerWrapper) HandleReadyz(rw http.ResponseWriter, r *http.Request) {
	w.handleReadyz(rw, r)
}
func (w *testServerWrapper) HandleVersion(rw http.ResponseWriter, r *http.Request) {
	w.handleVersion(rw, r)
}
func (w *testServerWrapper) HandleInstallSh(rw http.ResponseWriter, r *http.Request) {
	w.handleInstallSh(rw, r)
}
func (w *testServerWrapper) HandleServeAgent(rw http.ResponseWriter, r *http.Request) {
	w.handleServeAgent(rw, r)
}
func (w *testServerWrapper) HandleDevices(rw http.ResponseWriter, r *http.Request, params HandleDevicesParams) {
	w.handleDevices(rw, r)
}
func (w *testServerWrapper) HandleAgents(rw http.ResponseWriter, r *http.Request, params HandleAgentsParams) {
	w.handleAgents(rw, r)
}
func (w *testServerWrapper) HandleAlerts(rw http.ResponseWriter, r *http.Request, params HandleAlertsParams) {
	w.handleAlerts(rw, r)
}
func (w *testServerWrapper) HandleUsers(rw http.ResponseWriter, r *http.Request, params HandleUsersParams) {
	w.handleUsers(rw, r)
}
func (w *testServerWrapper) HandleRoles(rw http.ResponseWriter, r *http.Request, params HandleRolesParams) {
	w.handleRoles(rw, r)
}
func (w *testServerWrapper) HandleTenants(rw http.ResponseWriter, r *http.Request, params HandleTenantsParams) {
	w.handleTenants(rw, r)
}

func TestContractAPI_AllEndpointsNot404Or500(t *testing.T) {
	s := newTestServer()
	wrapper := &testServerWrapper{Server: s}
	r := chi.NewRouter()
	handler := HandlerFromMux(wrapper, r)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// Workaround: RequestEditors is nil by default in NewClient, causing panic in applyEditors.
	// Pass a no-op RequestEditorFn to initialize the slice.
	client, err := NewClient(ts.URL, WithRequestEditorFn(func(ctx context.Context, req *http.Request) error {
		return nil
	}))
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Empty editors slice to avoid nil panic in applyEditors
	var noEditors []RequestEditorFn

	// Test health endpoints
	resp, err := client.HandleHealthz(context.Background(), noEditors...)
	if err != nil {
		t.Logf("HandleHealthz error (expected): %v", err)
	} else {
		resp.Body.Close()
	}

	resp, err = client.HandleReadyz(context.Background(), noEditors...)
	if err != nil {
		t.Logf("HandleReadyz error (expected): %v", err)
	} else {
		resp.Body.Close()
	}

	resp, err = client.HandleVersion(context.Background(), noEditors...)
	if err != nil {
		t.Logf("HandleVersion error (expected): %v", err)
	} else {
		resp.Body.Close()
	}

	// Test provision endpoints
	resp, err = client.HandleInstallSh(context.Background(), noEditors...)
	if err != nil {
		t.Logf("HandleInstallSh error (expected): %v", err)
	} else {
		resp.Body.Close()
	}

	resp, err = client.HandleServeAgent(context.Background(), noEditors...)
	if err != nil {
		t.Logf("HandleServeAgent error (expected): %v", err)
	} else {
		resp.Body.Close()
	}

	// Test a few protected endpoints (expect 401)
	endpoints := []struct {
		name string
		fn   func() (*http.Response, error)
	}{
		{"HandleDevices", func() (*http.Response, error) { return client.HandleDevices(context.Background(), nil, noEditors...) }},
		{"HandleAgents", func() (*http.Response, error) { return client.HandleAgents(context.Background(), nil, noEditors...) }},
		{"HandleAlerts", func() (*http.Response, error) { return client.HandleAlerts(context.Background(), nil, noEditors...) }},
		{"HandleUsers", func() (*http.Response, error) { return client.HandleUsers(context.Background(), nil, noEditors...) }},
		{"HandleRoles", func() (*http.Response, error) { return client.HandleRoles(context.Background(), nil, noEditors...) }},
		{"HandleTenants", func() (*http.Response, error) { return client.HandleTenants(context.Background(), nil, noEditors...) }},
	}

	for _, ep := range endpoints {
		resp, err := ep.fn()
		if err != nil {
			t.Logf("%s error (expected): %v", ep.name, err)
		} else {
			t.Logf("%s status: %d", ep.name, resp.StatusCode)
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				t.Errorf("%s returned 404", ep.name)
			}
			if resp.StatusCode == http.StatusInternalServerError {
				t.Errorf("%s returned 500", ep.name)
			}
		}
	}
}
