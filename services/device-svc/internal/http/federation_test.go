package http

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	authpkg "github.com/Levango7/OpsMesh/pkg/auth"
	federationpkg "github.com/Levango7/OpsMesh/pkg/federation"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
)

const testFedSecret = "device-svc-federation-test-secret"

// newFederationTestGateway 构造带种子设备与联邦配置的 gateway/mux。
func newFederationTestGateway(t *testing.T, cfg FederationConfig) (*Gateway, *http.ServeMux, *store.MemoryStore) {
	t.Helper()
	ms := store.NewMemoryStore()
	ms.RegisterDevice(&models.Device{ID: "dev-1", TenantID: "default", Name: "web-1", IP: "10.0.0.1", Status: "online"})
	g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
	if cfg.Secret != "" || len(cfg.PeerSecrets) > 0 {
		g.SetFederation(cfg)
	}
	mux := http.NewServeMux()
	g.RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })
	return g, mux, ms
}

// opEnvelope 生成 controlplane ForwardDeviceOp 同形的请求体（payload 为 JSON 字节，marshal 为 base64）。
func opEnvelope(t *testing.T, op string, payload federationpkg.DeviceOpPayload) []byte {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	b, err := json.Marshal(struct {
		Op      string `json:"op"`
		Payload []byte `json:"payload"`
	}{Op: op, Payload: raw})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return b
}

// signedFederationRequest 构造带完整 X-Federation-* 签名头的入站请求。
func signedFederationRequest(t *testing.T, secret, peerID, nonce, tenant string, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, federationpkg.DeviceOpPath, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	if peerID != "" {
		req.Header.Set(authpkg.FederationHeaderPeerID, peerID)
	}
	canonical := authpkg.FederationCanonicalString(
		req.Method, req.URL.Path, ts, nonce,
		req.Header.Get("X-Tenant-ID"), req.Header.Get("X-User-Id"), req.Header.Get("X-User-Roles"),
		authpkg.FederationBodySHA256(body),
	)
	req.Header.Set(authpkg.FederationHeaderForwarded, "1")
	req.Header.Set(authpkg.FederationHeaderTS, ts)
	req.Header.Set(authpkg.FederationHeaderNonce, nonce)
	req.Header.Set(authpkg.FederationHeaderSignature, authpkg.SignFederation(secret, canonical))
	return req
}

func serveFederation(t *testing.T, mux *http.ServeMux, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestFederationForwardDeviceOp_NotConfigured(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{})
	req := httptest.NewRequest(http.MethodPost, federationpkg.DeviceOpPath, strings.NewReader(`{"op":"retire","payload":""}`))
	rec := serveFederation(t, mux, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "federation not configured") {
		t.Fatalf("未配置联邦密钥应 403 fail-closed，got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFederationForwardDeviceOp_RequiresSignature(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	req := httptest.NewRequest(http.MethodPost, federationpkg.DeviceOpPath, strings.NewReader(`{"op":"retire","payload":""}`))
	req.Header.Set("X-Tenant-ID", "default")
	rec := serveFederation(t, mux, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 X-Federation-Forwarded/签名头应 401，got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFederationForwardDeviceOp_InvalidSignature(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	body := opEnvelope(t, "retire", federationpkg.DeviceOpPayload{DeviceID: "dev-1"})
	req := signedFederationRequest(t, "wrong-secret", "", "nonce-invalid-sig", "default", body)
	rec := serveFederation(t, mux, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid federation signature") {
		t.Fatalf("错误签名应 401，got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFederationForwardDeviceOp_Retire(t *testing.T) {
	_, mux, ms := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	body := opEnvelope(t, "retire", federationpkg.DeviceOpPayload{DeviceID: "dev-1"})
	req := signedFederationRequest(t, testFedSecret, "", "nonce-retire-1", "default", body)
	rec := serveFederation(t, mux, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("retire 应 200，got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"retired"`) || !strings.Contains(rec.Body.String(), `"deviceID":"dev-1"`) {
		t.Fatalf("retire 响应应含 status=retired 与 deviceID，got %s", rec.Body.String())
	}
	dev := ms.Device("dev-1")
	if dev == nil || !dev.Retired || dev.Status != "retired" {
		t.Fatalf("设备应已退役且 status=retired，got %+v", dev)
	}
}

func TestFederationForwardDeviceOp_ReplayRejected(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	body := opEnvelope(t, "metrics", federationpkg.DeviceOpPayload{DeviceID: "dev-1"})
	req := signedFederationRequest(t, testFedSecret, "", "nonce-replay-1", "default", body)
	first := serveFederation(t, mux, req)
	if first.Code == http.StatusUnauthorized || first.Code == http.StatusForbidden {
		t.Fatalf("首次签名请求不应被拒，got %d body=%s", first.Code, first.Body.String())
	}
	// 重放同一 nonce（同一请求对象再发一次）。
	req2 := signedFederationRequest(t, testFedSecret, "", "nonce-replay-1", "default", body)
	second := serveFederation(t, mux, req2)
	if second.Code != http.StatusForbidden || !strings.Contains(second.Body.String(), "replay") {
		t.Fatalf("nonce 重放应 403 replay，got %d body=%s", second.Code, second.Body.String())
	}
}

func TestFederationForwardDeviceOp_PeerOpsRestriction(t *testing.T) {
	const peerSecret = "peer-a-secret"
	_, mux, _ := newFederationTestGateway(t, FederationConfig{
		PeerSecrets: []string{"peer-a@http://peer-a:8080=" + peerSecret + ";ops=retire"},
	})
	// peer-a 未被允许 metrics → 403。
	metricsBody := opEnvelope(t, "metrics", federationpkg.DeviceOpPayload{DeviceID: "dev-1"})
	denied := serveFederation(t, mux, signedFederationRequest(t, peerSecret, "peer-a", "nonce-peer-1", "default", metricsBody))
	if denied.Code != http.StatusForbidden || !strings.Contains(denied.Body.String(), "not allowed") {
		t.Fatalf("peer 越权 op 应 403，got %d body=%s", denied.Code, denied.Body.String())
	}
	// peer-a 被允许 retire → 200。
	retireBody := opEnvelope(t, "retire", federationpkg.DeviceOpPayload{DeviceID: "dev-1"})
	allowed := serveFederation(t, mux, signedFederationRequest(t, peerSecret, "peer-a", "nonce-peer-2", "default", retireBody))
	if allowed.Code != http.StatusOK {
		t.Fatalf("peer 允许的 retire 应 200，got %d body=%s", allowed.Code, allowed.Body.String())
	}
}

func TestFederationForwardDeviceOp_NetSecNoDispatcher(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	body := opEnvelope(t, "netsec", federationpkg.DeviceOpPayload{DeviceID: "dev-1", Capability: "ips", Action: "status"})
	rec := serveFederation(t, mux, signedFederationRequest(t, testFedSecret, "", "nonce-netsec-1", "default", body))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未注入 TaskDispatcher 的 netsec 应 503，got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFederationForwardDeviceOp_CMDBDiscoverExplicit501(t *testing.T) {
	_, mux, _ := newFederationTestGateway(t, FederationConfig{Secret: testFedSecret})
	body := opEnvelope(t, "cmdb-discover", federationpkg.DeviceOpPayload{})
	rec := serveFederation(t, mux, signedFederationRequest(t, testFedSecret, "", "nonce-cmdb-1", "default", body))
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "cmdb-discover") {
		t.Fatalf("cmdb-discover 应显式 501，got %d body=%s", rec.Code, rec.Body.String())
	}
}
