package controlplane

import (
	"context"
	"strings"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// resolveBatchTarget resolves a target identifier to the agent that may
// execute the task. The canonical contract for batch/canary deviceIDs is a
// device ID: the device record must exist, be managed, not be retired, belong
// to the caller's tenant, and point at an agent in the same tenant.
//
// Legacy callers used to put agent IDs in deviceIDs. To keep those requests
// working we fall back to an agent lookup only when no device with that ID
// exists. When a device record exists we never fall back: an unmanaged,
// retired or tenant-mismatched device must fail as that device, not silently
// execute on a same-looking agent ID.
func (s *Server) resolveBatchTarget(targetID, tenant string) (*proto.AgentInfo, string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return nil, "device ID is required"
	}
	if dev := s.store.Device(context.Background(), targetID); dev != nil {
		if dev.Retired {
			return nil, "device retired"
		}
		if tenant != "" && dev.TenantID != "" && dev.TenantID != tenant {
			return nil, "device tenant mismatch"
		}
		if !dev.Managed || strings.TrimSpace(dev.AgentID) == "" {
			return nil, "device is not managed by an agent"
		}
		agent := s.lookupAgent(dev.AgentID)
		if agent == nil || (tenant != "" && agent.TenantID != tenant) {
			return nil, "agent not found or tenant mismatch"
		}
		if dev.TenantID != "" && agent.TenantID != "" && dev.TenantID != agent.TenantID {
			return nil, "device tenant mismatch"
		}
		return agent, ""
	}
	if agent := s.lookupAgent(targetID); agent != nil && (tenant == "" || agent.TenantID == tenant) {
		return agent, ""
	}
	return nil, "agent not found or tenant mismatch"
}
