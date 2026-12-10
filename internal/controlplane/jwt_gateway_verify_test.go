package controlplane

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Levango7/OpsMesh/internal/config"
)

// gatewayTestKey 生成测试用 RSA 密钥对并把公钥写成 LoadJWTPublicKey 可读的 PEM。
func gatewayTestKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	path := filepath.Join(t.TempDir(), "gateway.pub.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return priv, path
}

// gatewayTestToken 签发 RS256 token；roles 故意带上管理员权限，用于验证"只取租户"。
func gatewayTestToken(t *testing.T, priv *rsa.PrivateKey, issuer, tenant, user string, roles []string) string {
	t.Helper()
	claims := jwt.MapClaims{
		"iss":        issuer,
		"exp":        time.Now().Add(time.Hour).Unix(),
		"iat":        time.Now().Add(-time.Minute).Unix(),
		"nbf":        time.Now().Add(-time.Minute).Unix(),
		"tenant_id":  tenant,
		"user_id":    user,
		"user_roles": roles,
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(priv)
	if err != nil {
		t.Fatalf("SignedString: %v", err)
	}
	return raw
}

func gatewayTestRequest(token string) *http.Request {
	r := httptest.NewRequest("GET", "/api/v1/devices", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

// TestGatewayRS256_TenantOnly：RS256 token 的 tenant_id 可用，但 user_id / user_roles
// 一律不进入身份。这正是方案 (b) 的核心断言——网关不是 IdP。
func TestGatewayRS256_TenantOnly(t *testing.T) {
	priv, pubPath := gatewayTestKey(t)
	s := &Server{cfg: &config.Config{JWTPublicKey: pubPath, JWTIssuer: "om-gateway"}}

	token := gatewayTestToken(t, priv, "om-gateway", "t-gateway", "gateway-superuser", []string{"admin", "auditor"})
	r := gatewayTestRequest(token)

	if got := s.gatewayTenantFromBearer(r); got != "t-gateway" {
		t.Fatalf("租户应来自 RS256 token, got %q", got)
	}
	tenantID, userID, roles := s.tenantFromBearer(r)
	if tenantID != "t-gateway" {
		t.Fatalf("tenantFromBearer 租户应回退到 RS256, got %q", tenantID)
	}
	if userID != "" || len(roles) != 0 {
		t.Fatalf("网关 token 不得授予用户/角色, got user=%q roles=%v", userID, roles)
	}
}

// TestGatewayRS256_NoConfig：未配置公钥时完全不改变现有行为。
func TestGatewayRS256_NoConfig(t *testing.T) {
	priv, _ := gatewayTestKey(t)
	token := gatewayTestToken(t, priv, "om-gateway", "t-gateway", "u", []string{"admin"})
	r := gatewayTestRequest(token)

	for name, s := range map[string]*Server{
		"nil cfg":        {},
		"empty key path": {cfg: &config.Config{}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := s.gatewayTenantFromBearer(r); got != "" {
				t.Fatalf("未配置公钥应返回空, got %q", got)
			}
			tenantID, userID, roles := s.tenantFromBearer(r)
			if tenantID != "" || userID != "" || len(roles) != 0 {
				t.Fatalf("未配置公钥时 HS256 失败应保持空, got %q %q %v", tenantID, userID, roles)
			}
		})
	}
}

// TestGatewayRS256_Rejects：错误签名、错误 issuer、不可读公钥一律不采信。
func TestGatewayRS256_Rejects(t *testing.T) {
	priv, pubPath := gatewayTestKey(t)
	s := &Server{cfg: &config.Config{JWTPublicKey: pubPath, JWTIssuer: "om-gateway"}}

	otherPriv, _ := gatewayTestKey(t)
	cases := map[string]string{
		"wrong signature": gatewayTestToken(t, otherPriv, "om-gateway", "t-gateway", "u", nil),
		"wrong issuer":    gatewayTestToken(t, priv, "another-gw", "t-gateway", "u", nil),
	}
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			if got := s.gatewayTenantFromBearer(gatewayTestRequest(token)); got != "" {
				t.Fatalf("应拒绝, got %q", got)
			}
		})
	}

	bad := &Server{cfg: &config.Config{JWTPublicKey: filepath.Join(t.TempDir(), "missing.pem"), JWTIssuer: "om-gateway"}}
	good := gatewayTestToken(t, priv, "om-gateway", "t-gateway", "u", nil)
	if got := bad.gatewayTenantFromBearer(gatewayTestRequest(good)); got != "" {
		t.Fatalf("公钥不可读应拒绝, got %q", got)
	}
}
