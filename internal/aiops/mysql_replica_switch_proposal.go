package aiops

import (
	"errors"
	"strconv"
	"strings"
)

// ReplicaSwitchProposalSpec selects the deterministic LEVEE
// mysql.replica_switch action instead of a model-generated shell command.
// TargetHost is the existing replica to repoint; NewPrimary is an already
// promoted sibling, not a host to promote implicitly.
type ReplicaSwitchProposalSpec struct {
	TargetHost string `json:"targetHost"`
	NewPrimary string `json:"newPrimary"`
}

var ErrReplicaSwitchProposalInvalid = errors.New("aiops: invalid mysql replica switch proposal")

func validateReplicaSwitchProposal(req *ProposeRemediationRequest) error {
	spec := req.ReplicaSwitch
	if spec == nil {
		return nil
	}
	if req.MySQLReplication == nil {
		return ErrProposalEvidenceRequired
	}
	spec.TargetHost = strings.TrimSpace(spec.TargetHost)
	spec.NewPrimary = strings.TrimSpace(spec.NewPrimary)
	if spec.TargetHost == "" || spec.NewPrimary == "" {
		return ErrReplicaSwitchProposalInvalid
	}
	if spec.TargetHost == spec.NewPrimary {
		return ErrReplicaSwitchProposalInvalid
	}
	return nil
}

// replicaSwitchWorkflowDraft emits LEVEELang for the existing irreversible
// module. The proposal itself is still only decision evidence; approval and
// execution happen later through LEVEE's normal L2 chain.
func replicaSwitchWorkflowDraft(spec *ReplicaSwitchProposalSpec, approvers []string) string {
	var b strings.Builder
	b.WriteString("name: \"mysql-replica-switch\"\n")
	b.WriteString("version: \"1.0\"\n")
	b.WriteString(proposalTargetBlock([]string{spec.TargetHost}))
	if len(approvers) > 0 {
		b.WriteString("approval:\n  level: high\n  approvers: [")
		for i, name := range approvers {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(strconv.Quote(name))
		}
		b.WriteString("]\n")
	}
	b.WriteString("steps:\n")
	b.WriteString("  - name: \"switch-replica\"\n")
	b.WriteString("    action: mysql.replica_switch\n")
	b.WriteString("    irreversible: true\n")
	b.WriteString("    args:\n")
	b.WriteString("      new_primary: " + strconv.Quote(spec.NewPrimary) + "\n")
	b.WriteString("      confirm: \"yes\"\n")
	return b.String()
}
