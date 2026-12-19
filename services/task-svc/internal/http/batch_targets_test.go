package http

import (
	"context"
	"testing"
)

func TestBatchTargetResolverGroupsValidTargets(t *testing.T) {
	t.Cleanup(func() { ConfigureBatchTargets(nil, nil) })
	ConfigureBatchTargets(func(_ context.Context, tenant, device string) (string, error) {
		if tenant == "tenant-a" && device == "dev-1" {
			return "agent-1", nil
		}
		return "", errTenantMismatch
	}, nil)
	got := groupBatchTargets(context.Background(), "tenant-a", []string{"dev-1", "dev-2", "dev-1", ""})
	if got["dev-1"] != "agent-1" {
		t.Fatalf("dev-1 resolved to %q, want agent-1", got["dev-1"])
	}
	if got["dev-2"] != "" {
		t.Fatalf("dev-2 should not resolve: %q", got["dev-2"])
	}
	if !batchTargetsConfigured() {
		t.Fatal("configured resolver not detected")
	}
}

func TestBatchTargetBindingUnconfigured(t *testing.T) {
	ConfigureBatchTargets(nil, nil)
	if batchTargetsConfigured() {
		t.Fatal("nil resolver must be unavailable")
	}
}
