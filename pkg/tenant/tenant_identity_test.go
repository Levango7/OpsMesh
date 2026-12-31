package tenant

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Levango7/OpsMesh/pkg/auth"
)

// Only an already authenticated caller may omit the service identity and use
// the verified tenant. A missing claim must never make the header authoritative.
func TestExtractTenant_AuthenticatedIdentity(t *testing.T) {
	const secret = "test-secret-tenant-0123456789"
	service, err := auth.GenerateServiceToken(auth.ServiceClaims{ServiceID: "svc-1", TenantID: "tenant-a"}, secret)
	if err != nil {
		t.Fatal(err)
	}
	userOnly, err := auth.GenerateServiceToken(auth.ServiceClaims{TenantID: "tenant-a"}, secret)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, token, header, want, wantErr string
	}{
		{"verified service with matching header", service, "tenant-a", "tenant-a", ""},
		{"verified service alone", service, "", "tenant-a", ""},
		{"verified service with other header", service, "tenant-b", "", ErrTenantConflict.Error()},
		{"verified user-only tenant", userOnly, "", "tenant-a", ""},
		{"verified user-only tenant with other header", userOnly, "tenant-b", "", ErrTenantConflict.Error()},
		{"wrong signature with header", corruptSignature(service), "tenant-a", "", ErrUnauthenticated.Error()},
		{"malformed bearer with header", "not-a-jwt", "tenant-a", "", ErrUnauthenticated.Error()},
		{"missing tenant with matching header", withoutTenantToken(t, secret, "svc-1"), "tenant-a", "", ErrTenantNotFound.Error()},
		{"missing tenant without header", withoutTenantToken(t, secret, "svc-1"), "", "", ErrTenantNotFound.Error()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Authorization", "Bearer "+tc.token)
			if tc.header != "" {
				r.Header.Set("X-Tenant-ID", tc.header)
			}
			got, err := extractTenant(r, secret)
			if got != tc.want || !matchesTenantErr(err, tc.wantErr) {
				t.Fatalf("got (%q, %v), want (%q, %q)", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

// TestExtractTenant_RejectsMalformedCredentials verifies that the envelope is
// not an alternative identity source when a credential was supplied, or when
// the caller explicitly enables signature checking.
func TestExtractTenant_RejectsMalformedCredentials(t *testing.T) {
	const secret = "test-secret-tenant-0123456789"
	noID, err := auth.GenerateServiceToken(auth.ServiceClaims{ServiceID: "svc-1"}, secret)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, secret, authHeader, header, wantErr string
	}{
		{"empty bearer with header", secret, "Bearer ", "tenant-b", ErrUnauthenticated.Error()},
		{"non-bearer credential", secret, "Basic dXNlcjpwYXNz", "tenant-b", ErrUnauthenticated.Error()},
		{"null auth ignored", secret, "null", "tenant-a", ErrUnauthenticated.Error()},
		{"bad signature without header", secret, "Bearer not-a-jwt", "", ErrUnauthenticated.Error()},
		{"expired token with matching header", secret, "Bearer " + expired(t, secret), "tenant-a", ErrUnauthenticated.Error()},
		{"future token with matching header", secret, "Bearer " + future(t, secret), "tenant-a", ErrUnauthenticated.Error()},
		{"header only with configured service secret", secret, "", "tenant-b", ErrUnauthenticated.Error()},
		{"missing identity with configured secret", secret, "Bearer " + noID, "tenant-a", ErrTenantNotFound.Error()},
		{"malformed no-identity bearer", secret, "Bearer not-a-jwt", "tenant-a", ErrUnauthenticated.Error()},
		{"explicit envelope-only mode", "", "", "tenant-b", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.authHeader != "" {
				r.Header.Set("Authorization", tc.authHeader)
			}
			if tc.header != "" {
				r.Header.Set("X-Tenant-ID", tc.header)
			}
			_, err := extractTenant(r, tc.secret)
			if !matchesTenantErr(err, tc.wantErr) {
				t.Fatalf("got err=%v want=%q", err, tc.wantErr)
			}
		})
	}
}

func TestRequireTenant_RejectsBrokenCredentialsBeforeHandler(t *testing.T) {
	const secret = "test-secret-tenant-0123456789"
	called := false
	h := RequireTenant(secret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer not-a-jwt")
	r.Header.Set("X-Tenant-ID", "tenant-b")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if called || rec.Code != http.StatusUnauthorized {
		t.Fatalf("called=%v code=%d, want false/401", called, rec.Code)
	}
}

func TestExtractTenant_RejectsUnmetTimeClaims(t *testing.T) {
	const secret = "test-secret-tenant-0123456789"
	called := false
	h := Middleware(secret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	// GenerateServiceToken used NotBefore/Expiry in the past with no leeway.
	for _, claims := range []auth.ServiceClaims{
		{ServiceID: "svc-1", TenantID: "tenant-a", ExpiresAt: time.Now().Add(-time.Minute)},
		{ServiceID: "svc-1", TenantID: "tenant-a", ExpiresAt: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		tok, err := auth.GenerateServiceToken(claims, secret)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("X-Tenant-ID", claims.TenantID)
		got, err := extractTenant(r, secret)
		if got != "" || err == nil {
			t.Fatalf("expired token passed: got=%q, err=%v", got, err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer not-a-jwt")
	r.Header.Set("X-Tenant-ID", "tenant-b")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if called || rec.Code != http.StatusUnauthorized {
		t.Fatalf("middleware called=%v code=%d", called, rec.Code)
	}
}

func TestExtractTenant_SignedRolesDoNotGrantAuthorization(t *testing.T) {
	const secret = "test-secret-tenant-0123456789"
	tok, err := auth.GenerateServiceToken(auth.ServiceClaims{ServiceID: "svc-1", TenantID: "tenant-a", Permissions: []string{"anything"}}, secret)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	if got, err := extractTenant(r, secret); err != nil || got != "tenant-a" {
		t.Fatalf("static fixture invalid: got=%q err=%v", got, err)
	}
}

func matchesTenantErr(err error, want string) bool {
	if want == "" {
		return err == nil
	}
	if want == ErrTenantNotFound.Error() {
		return errors.Is(err, ErrTenantNotFound)
	}
	if want == ErrTenantConflict.Error() {
		return errors.Is(err, ErrTenantConflict)
	}
	return errors.Is(err, ErrUnauthenticated)
}

// corruptSignature flips the first character of the JWT signature segment. The
// leading base64url quantum is fully significant, so the decoded HMAC tag always
// changes and the token is always rejected. Rewriting the LAST character (or a
// fixed literal) is unreliable: base64url pads the final quantum with
// insignificant bits, and an overwrite can leave the decoded signature byte-for-
// byte identical — which made this assertion flaky (~2–6% of runs).
func corruptSignature(token string) string {
	dot := strings.LastIndexByte(token, '.')
	if dot < 0 || dot+1 >= len(token) {
		return token
	}
	at := dot + 1
	replacement := byte('A')
	if token[at] == 'A' {
		replacement = 'B'
	}
	return token[:at] + string(replacement) + token[at+1:]
}

func withoutTenantToken(t *testing.T, secret, serviceID string) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"service_id": serviceID, "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func expired(t *testing.T, secret string) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"service_id": "svc-1", "tenant_id": "tenant-a", "exp": time.Now().Add(-time.Minute).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func future(t *testing.T, secret string) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"service_id": "svc-1", "tenant_id": "tenant-a", "exp": time.Now().Add(time.Hour).Unix(),
		"nbf": time.Now().Add(20 * time.Minute).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// TestRequestTenant_FindingA 钉住 Finding A 修复的统一作用域解析语义：
// 有已验签上下文租户时以 ctx 为准，自报值冲突必须 ErrTenantScopeMismatch；
// 无上下文租户（未挂中间件的兼容直调）才回退自报值。
func TestRequestTenant_FindingA(t *testing.T) {
	tests := []struct {
		name         string
		ctxTenant    string
		hasCtx       bool
		selfReported string
		want         string
		wantErr      error
	}{
		{"verified ctx wins over empty self-report", "tenant-a", true, "", "tenant-a", nil},
		{"verified ctx accepts matching self-report", "tenant-a", true, "tenant-a", "tenant-a", nil},
		{"verified ctx trims matching self-report", "tenant-a", true, " tenant-a ", "tenant-a", nil},
		{"verified ctx rejects other self-report", "tenant-a", true, "tenant-b", "", ErrTenantScopeMismatch},
		{"verified ctx rejects default self-report for named tenant", "tenant-a", true, "default", "", ErrTenantScopeMismatch},
		{"default ctx accepts default self-report", "default", true, "default", "default", nil},
		{"default ctx rejects named self-report", "default", true, "tenant-b", "", ErrTenantScopeMismatch},
		{"no ctx falls back to self-report", "", false, "tenant-b", "tenant-b", nil},
		{"no ctx empty self-report stays empty", "", false, "", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.hasCtx {
				ctx = WithTenantID(ctx, tc.ctxTenant)
			}
			got, err := RequestTenant(ctx, tc.selfReported)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v want=%v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("got=%q want=%q", got, tc.want)
			}
		})
	}
}

// TestAuthorizedTenant_FindingA 钉住按 ID 访问资源的归属校验：
// 有上下文租户时按 SameTenant 比较（空资源租户归一 default），无上下文才兼容放行。
func TestAuthorizedTenant_FindingA(t *testing.T) {
	tests := []struct {
		name           string
		ctxTenant      string
		hasCtx         bool
		resourceTenant string
		want           bool
	}{
		{"same tenant allowed", "tenant-a", true, "tenant-a", true},
		{"other tenant rejected", "tenant-a", true, "tenant-b", false},
		{"named tenant cannot see unlabeled resource", "tenant-a", true, "", false},
		{"default tenant sees unlabeled resource", "default", true, "", true},
		{"default tenant sees default resource", "default", true, "default", true},
		{"named tenant cannot see default resource", "tenant-a", true, "default", false},
		{"no ctx keeps legacy compat", "", false, "tenant-b", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.hasCtx {
				ctx = WithTenantID(ctx, tc.ctxTenant)
			}
			if got := AuthorizedTenant(ctx, tc.resourceTenant); got != tc.want {
				t.Fatalf("got=%v want=%v", got, tc.want)
			}
		})
	}
}
