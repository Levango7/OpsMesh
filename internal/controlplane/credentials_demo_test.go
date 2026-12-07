package controlplane

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/config"
)

// Demo mode may keep the public seed password only when the operator supplied
// no credential channel. An explicit password/file must be honored, or a lab
// cannot start with demo fixtures and a non-public password.
func TestShouldEnforceInitialCredentials(t *testing.T) {
	provided := strings.Repeat("x", 12)
	cases := []struct {
		name string
		cfg  *config.Config
		want bool
	}{
		{"non-demo", &config.Config{}, true},
		{"demo default keeps seed", &config.Config{Demo: true}, false},
		{"demo with password", &config.Config{Demo: true, AdminPassword: provided}, true},
		{"demo with password file", &config.Config{Demo: true, AdminPasswordFile: filepath.Join(t.TempDir(), "pw")}, true},
	}
	for _, tc := range cases {
		if got := shouldEnforceInitialCredentials(tc.cfg); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
