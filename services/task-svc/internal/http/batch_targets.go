package http

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// BatchResolver resolves a device identifier to the single bound agent at the
// time the task is created. It is deliberately asynchronous so an authoritative
// device registry can be queried without putting its client into the store layer.
type BatchResolver func(ctx context.Context, tenantID, deviceID string) (agentID string, err error)

// requireBatchResolver is a separate opt-in for callers that own an inventory.
// Existing low-level HTTP tests omit it; a production binary must wire it.
var (
	resolverMu       sync.RWMutex
	batchResolver    BatchResolver
	batchResolverErr error
)

// ConfigureBatchTargets installs the inventory adapter used by this handler
// process. It must succeed before exposing batch writes. It does not itself
// certify that the upstream is authenticated; adapters should return an error.
func ConfigureBatchTargets(resolver BatchResolver, err error) {
	resolverMu.Lock()
	defer resolverMu.Unlock()
	batchResolver = resolver
	batchResolverErr = err
}

func resolveBatchTarget(ctx context.Context, tenantID, deviceID string) (string, error) {
	resolverMu.RLock()
	resolver, configureErr := batchResolver, batchResolverErr
	resolverMu.RUnlock()
	if configureErr != nil {
		return "", fmt.Errorf("device registry unavailable")
	}
	if resolver == nil {
		return "", fmt.Errorf("batch target binding is not configured")
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	agentID, err := resolver(callCtx, tenantID, deviceID)
	if err != nil {
		return "", err
	}
	if agentID == "" {
		return "", fmt.Errorf("device is not bound to an agent")
	}
	return agentID, nil
}

// batchTargetsConfigured reports whether this process has an authoritative
// device registry adapter. Without one the batch API is unavailable (503),
// never a batch of per-item failures with a success status code.
func batchTargetsConfigured() bool {
	resolverMu.RLock()
	defer resolverMu.RUnlock()
	return batchResolver != nil && batchResolverErr == nil
}

// groupBatchTargets reports unbound targets separately; no task is created for
// an invalid member, while each valid member retains its own stable input ID.
func groupBatchTargets(ctx context.Context, tenantID string, deviceIDs []string) map[string]string {
	ids := append([]string(nil), deviceIDs...)
	sort.Strings(ids)
	ids = uniqueStrings(ids)
	grouped := make(map[string]string, len(deviceIDs))
	for _, id := range ids {
		grouped[id] = id
	}
	for _, id := range uniqueStrings(deviceIDs) {
		agent, err := resolveBatchTarget(ctx, tenantID, id)
		if err != nil {
			grouped[id] = ""
			continue
		}
		grouped[id] = agent
	}
	return grouped
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, value := range in {
		if value == "" {
			continue
		}
		found := false
		for _, seen := range out {
			if seen == value {
				found = true
				break
			}
		}
		if !found {
			out = append(out, value)
		}
	}
	return out
}
