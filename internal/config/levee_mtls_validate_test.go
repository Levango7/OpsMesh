package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateLEVEEDeliveryEndpoint(t *testing.T) {
	cases := []struct {
		name    string
		cfg     *Config
		wantErr bool
	}{
		{"http token in production", &Config{Production: true, AIOpsLEVEEEndpoint: "http://levee:8080", AIOpsLEVEEAPIToken: "tok"}, true},
		{"http certificate in production", &Config{Production: true, AIOpsLEVEEEndpoint: "http://levee:8080", AIOpsLEVEETLSCert: "client.pem"}, true},
		{"https token in production", &Config{Production: true, AIOpsLEVEEEndpoint: "https://levee:8080", AIOpsLEVEEAPIToken: "tok"}, false},
		{"http token outside production (lab)", &Config{AIOpsLEVEEEndpoint: "http://127.0.0.1:8080", AIOpsLEVEEAPIToken: "tok"}, false},
		{"no endpoint", &Config{Production: true, AIOpsLEVEEAPIToken: "tok"}, false},
	}
	for _, tc := range cases {
		err := validateLEVEEDeliveryEndpoint(tc.cfg)
		if tc.wantErr {
			require.Error(t, err, tc.name)
		} else {
			require.NoError(t, err, tc.name)
		}
	}
}
