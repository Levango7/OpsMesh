package federation

import (
	"testing"

	"github.com/Levango7/OpsMesh/pkg/netsec"
)

func TestDeviceOpWhitelist(t *testing.T) {
	for _, op := range []string{"retire", "provision", "metrics", "system", "netsec", "cmdb-discover"} {
		if !IsAllowedDeviceOp(op) {
			t.Errorf("IsAllowedDeviceOp(%q) = false, want true", op)
		}
	}
	for _, op := range []string{"", "exec", "retire ", "RETIRE", "delete"} {
		if IsAllowedDeviceOp(op) {
			t.Errorf("IsAllowedDeviceOp(%q) = true, want false", op)
		}
	}
	if got := DeviceOpNames(); got != "retire|provision|metrics|system|netsec|cmdb-discover" {
		t.Errorf("DeviceOpNames() = %q", got)
	}
	if DeviceOpPath != "/api/v1/federation/forward/device-op" {
		t.Errorf("DeviceOpPath = %q", DeviceOpPath)
	}
}

func TestNetSecCapabilityMapping(t *testing.T) {
	cases := []struct {
		in       string
		wantCap  netsec.Capability
		wantPath string
	}{
		{"ips", netsec.CapIPSIDS, "ips"},
		{"ips_ids", netsec.CapIPSIDS, "ips"},
		{"IDS", netsec.CapIPSIDS, "ips"},
		{"siem", netsec.CapSIEM, "siem"},
		{"honeypot", netsec.CapHoneypot, "honeypot"},
		{"traffic_shaping", netsec.CapTrafficShaping, "traffic"},
		{"vpn", netsec.CapVPN, "vpn"},
		{"zero-trust", netsec.CapZeroTrust, "zerotrust"},
		{"  ZeroTrust ", netsec.CapZeroTrust, "zerotrust"},
	}
	for _, tc := range cases {
		gotCap, gotPath, ok := NetSecCapability(tc.in)
		if !ok || gotCap != tc.wantCap || gotPath != tc.wantPath {
			t.Errorf("NetSecCapability(%q) = (%v, %q, %v), want (%v, %q, true)", tc.in, gotCap, gotPath, ok, tc.wantCap, tc.wantPath)
		}
	}
	if _, _, ok := NetSecCapability("unknown"); ok {
		t.Error("NetSecCapability(unknown) ok = true, want false")
	}
}
