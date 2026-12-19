package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestValidateToken_TimeAndRequiredExpiry(t *testing.T) {
	eng := NewEngine("test-secret-32-chars-long!!!!!!!!", 15*time.Minute, 7*24*time.Hour)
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
			claims := jwtClaims{RegisteredClaims: jwt.RegisteredClaims{
				Subject: "user-test", ID: "jti-test",
			}, Username: "user", TenantID: "tenant-test"}
			if !tc.expiresAt.IsZero() {
				claims.ExpiresAt = jwt.NewNumericDate(tc.expiresAt)
			}
			if !tc.nbf.IsZero() {
				claims.NotBefore = jwt.NewNumericDate(tc.nbf)
			}
			tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(eng.secret)
			if err != nil {
				t.Fatal(err)
			}
			got, err := eng.ValidateToken(tok)
			if tc.want {
				if err != nil || got == nil || got.UserID != "user-test" || got.JTI != "jti-test" {
					t.Fatalf("validity error: got %+v, err=%v", got, err)
				}
			} else if err == nil {
				t.Fatalf("token must be rejected: got %+v", got)
			}
		})
	}
}
