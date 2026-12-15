// bootstrap_token_test.go — bootstrap 端点凭证只接受 Authorization 头，拒绝 ?token= 查询参数。
//
// 背景（2026-12 安全加固）：URL 中的凭证会落入反向代理/网关访问日志、浏览器历史与
// Referer，且常被运维贴进工单/聊天记录；原实现接受 ?token= 回退。
package controlplane

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Levango7/OpsMesh/internal/config"
)

func TestVerifyBootstrapToken_RejectsQueryToken(t *testing.T) {
	s := &Server{cfg: &config.Config{ProvisionSecret: "bootstrap-secret-value"}}
	req := httptest.NewRequest(http.MethodGet, "/install.sh?token=bootstrap-secret-value", nil)
	rec := httptest.NewRecorder()
	if s.verifyBootstrapToken(rec, req) {
		t.Fatal("?token= 查询参数必须被拒绝（凭证不得出现在 URL 中）")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("应返回 401，得到 %d", rec.Code)
	}
}

func TestVerifyBootstrapToken_AcceptsBearer(t *testing.T) {
	s := &Server{cfg: &config.Config{ProvisionSecret: "bootstrap-secret-value"}}
	req := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	req.Header.Set("Authorization", "Bearer bootstrap-secret-value")
	rec := httptest.NewRecorder()
	if !s.verifyBootstrapToken(rec, req) {
		t.Fatalf("Authorization: Bearer 应被接受，得到 %d；body=%s", rec.Code, rec.Body.String())
	}
}

func TestVerifyBootstrapToken_RejectsWrongBearer(t *testing.T) {
	s := &Server{cfg: &config.Config{ProvisionSecret: "bootstrap-secret-value"}}
	req := httptest.NewRequest(http.MethodGet, "/install.sh", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	if s.verifyBootstrapToken(rec, req) {
		t.Fatal("错误 Bearer token 必须被拒绝")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("应返回 401，得到 %d", rec.Code)
	}
}
