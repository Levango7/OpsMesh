package controlplane

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authpkg "github.com/Levango7/OpsMesh/pkg/auth"
	federationpkg "github.com/Levango7/OpsMesh/pkg/federation"
)

func TestFederationDeviceDelegateTarget_GatedByEnv(t *testing.T) {
	t.Setenv("DEVICE_SVC_FEDERATION_DELEGATE", "")
	t.Setenv("DEVICE_SVC_URL", "http://device-svc:8081")
	if _, ok := federationDeviceDelegateTarget(); ok {
		t.Fatal("默认（未设 DEVICE_SVC_FEDERATION_DELEGATE）必须不委派")
	}
	t.Setenv("DEVICE_SVC_FEDERATION_DELEGATE", "true")
	t.Setenv("DEVICE_SVC_URL", "http://device-svc:8081/")
	base, ok := federationDeviceDelegateTarget()
	if !ok || base != "http://device-svc:8081" {
		t.Fatalf("开门后应返回去尾斜杠的 device-svc 地址，got (%q, %v)", base, ok)
	}
	t.Setenv("DEVICE_SVC_URL", "")
	if _, ok := federationDeviceDelegateTarget(); ok {
		t.Fatal("DEVICE_SVC_URL 为空时必须不委派")
	}
}

func TestDelegateFederationDeviceOp_SignsAndRelays(t *testing.T) {
	const secret = "federation-delegate-test-secret"
	var gotOp, gotTenant, gotUser string
	var verifyErr error
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != federationpkg.DeviceOpPath {
			t.Errorf("device-svc 收到路径 %q，want %q", r.URL.Path, federationpkg.DeviceOpPath)
		}
		body, _ := io.ReadAll(r.Body)
		verifyErr = authpkg.VerifyFederationSignatureAny(
			[][]byte{[]byte(secret)},
			authpkg.DefaultFederationMaxSkew,
			r.Method,
			r.URL.Path,
			r.Header,
			body,
			authpkg.NewNonceCache(10*time.Minute),
			time.Now(),
		)
		var req struct {
			Op      string `json:"op"`
			Payload []byte `json:"payload"`
		}
		_ = json.Unmarshal(body, &req)
		gotOp = req.Op
		gotTenant = r.Header.Get("X-Tenant-ID")
		gotUser = r.Header.Get("X-User-Id")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"retired","deviceID":"dev-1"}`))
	}))
	defer stub.Close()

	fed := NewFederationManager([]string{"http://peer.example:8080"}, nil, secret, nil)
	if fed == nil {
		t.Fatal("NewFederationManager 返回 nil")
	}
	s := &Server{fed: fed}

	inbound := httptest.NewRequest(http.MethodPost, federationpkg.DeviceOpPath, strings.NewReader("{}"))
	inbound.Header.Set("X-Tenant-ID", "t1")
	inbound.Header.Set("X-User-Id", "u1")
	payload, _ := json.Marshal(federationpkg.DeviceOpPayload{DeviceID: "dev-1"})

	status, resp := s.delegateFederationDeviceOp(context.Background(), stub.URL, inbound, "retire", payload)
	if status != http.StatusOK {
		t.Fatalf("委派应透传 device-svc 状态码 200，got %d body=%s", status, string(resp))
	}
	if !strings.Contains(string(resp), `"deviceID":"dev-1"`) {
		t.Fatalf("委派应透传 device-svc 响应体，got %s", string(resp))
	}
	if verifyErr != nil {
		t.Fatalf("device-svc 侧用同一全局联邦密钥验签失败: %v", verifyErr)
	}
	if gotOp != "retire" || gotTenant != "t1" || gotUser != "u1" {
		t.Fatalf("透传字段不符: op=%q tenant=%q user=%q", gotOp, gotTenant, gotUser)
	}
}
