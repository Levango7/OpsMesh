package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestValidateServiceToken_TimeAndRequiredExpiry(t *testing.T) {
	now := time.Now().Add(-time.Second)
	tests := []struct {
		name           string
		expiresAt, nbf time.Time
		want           bool
	}{
		{"inside lifetime", now.Add(15 * time.Minute), now.Add(-time.Minute), true},
		{"expired", now.Add(-15 * time.Minute), now.Add(-time.Hour), false},
		{"not yet valid", now.Add(time.Hour), now.Add(30 * time.Minute), false},
		{"zero expiry", time.Time{}, now.Add(-time.Minute), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			claims := serviceClaimsInternal{
				RegisteredClaims: jwt.RegisteredClaims{Subject: "svc-test"},
				ServiceID:        "svc-test", TenantID: "tenant-test",
			}
			if !tc.expiresAt.IsZero() {
				claims.ExpiresAt = jwt.NewNumericDate(tc.expiresAt)
			}
			if !tc.nbf.IsZero() {
				claims.NotBefore = jwt.NewNumericDate(tc.nbf)
			}
			tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(testSecret))
			if err != nil {
				t.Fatal(err)
			}
			got, err := ValidateServiceToken(tok, testSecret)
			if tc.want {
				if err != nil || got == nil || got.ServiceID != "svc-test" {
					t.Fatalf("validity error: got %+v, err=%v", got, err)
				}
			} else if err == nil {
				t.Fatalf("token must be rejected: got %+v", got)
			}
		})
	}
}
