package aiops

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

func postProposeForPrincipal(t *testing.T, input ProposeRemediationRequest, headers map[string]string) *proto.ProposalPrincipal {
	t.Helper()
	eng, _ := newTestEngine(t)
	h := NewHandler(eng)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", strings.NewReader(string(body)))
	req.Header.Set("X-Tenant-ID", "t1")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.handlePropose(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var result ProposalResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return &result.Proposal.Source.RequestedBy
}

// TestProposeEndpointDerivesPrincipalFromCredentials 守护 requested_by 的
// principal_type 只能由可信凭据推导：网关注入的 X-User-Id 记 human；
// API Key / 联邦转发记 service；无身份头时落默认服务主体。
func TestProposeEndpointDerivesPrincipalFromCredentials(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		wantID  string
		wantTyp string
	}{
		{"human gateway header", map[string]string{"X-User-Id": "alice"}, "alice", "human"},
		{"api key header", map[string]string{"X-API-Key": "om_test", "X-User-Id": "ci-bot"}, "ci-bot", "service"},
		{"bearer api key", map[string]string{"Authorization": "Bearer om_0123456789abcdef0123456789abcdef"}, "opsmesh-ai-proposal-service", "service"},
		{"federation forwarded", map[string]string{"X-Federation-Forwarded": "1", "X-User-Id": "peer"}, "peer", "service"},
		{"no principal header", nil, "opsmesh-ai-proposal-service", "service"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := postProposeForPrincipal(t, testProposalRequest(testPlan()), tc.headers)
			if got.PrincipalID != tc.wantID || got.PrincipalType != tc.wantTyp {
				t.Fatalf("requested_by=%+v, want id=%q type=%q", got, tc.wantID, tc.wantTyp)
			}
		})
	}
}

// TestProposeEndpointRejectsBodySuppliedPrincipal 守护请求体自报的 requestedBy
// 不得被采信（客户端可自封 human 伪装人类发起的变更）。
func TestProposeEndpointRejectsBodySuppliedPrincipal(t *testing.T) {
	input := testProposalRequest(testPlan())
	input.RequestedBy = &proto.ProposalPrincipal{PrincipalID: "spoofed-admin", PrincipalType: "human"}
	got := postProposeForPrincipal(t, input, nil)
	if got.PrincipalID == "spoofed-admin" || got.PrincipalType != "service" {
		t.Fatalf("body-supplied principal was trusted: %+v", got)
	}
	got = postProposeForPrincipal(t, input, map[string]string{"X-User-Id": "alice"})
	if got.PrincipalID != "alice" || got.PrincipalType != "human" {
		t.Fatalf("gateway identity did not replace body principal: %+v", got)
	}
}
