package aiops

import (
	"errors"
	"regexp"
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

// replicaHostPattern mirrors LEVEE's mysql module host validation. Accepting a
// host LEVEE will refuse turns into an approved-then-failed change; reject it
// at the producer boundary instead. Length is bounded separately.
var replicaHostPattern = regexp.MustCompile(`^[A-Za-z0-9._:\-\[\]]+$`)

func validateReplicaHost(value string) bool {
	return len(value) <= 255 && replicaHostPattern.MatchString(value)
}

func validateReplicaSwitchProposal(req *ProposeRemediationRequest) error {
	spec := req.ReplicaSwitch
	if spec == nil {
		return nil
	}
	if req.MySQLReplication == nil {
		return ErrProposalEvidenceRequired
	}
	// Require already-canonical values instead of trimming in place: the
	// proposal path promises not to mutate the caller's request, and a value
	// that needed trimming is not a hostname.
	target := spec.TargetHost
	newPrimary := spec.NewPrimary
	if target != strings.TrimSpace(target) || newPrimary != strings.TrimSpace(newPrimary) {
		return ErrReplicaSwitchProposalInvalid
	}
	if target == "" || newPrimary == "" {
		return ErrReplicaSwitchProposalInvalid
	}
	if !validateReplicaHost(target) || !validateReplicaHost(newPrimary) {
		return ErrReplicaSwitchProposalInvalid
	}
	if strings.EqualFold(target, newPrimary) {
		return ErrReplicaSwitchProposalInvalid
	}
	// Fresh evidence is not evidence for the target unless it observed the
	// target. Without this check a fresh observation of a different replica
	// would satisfy the "replication evidence" gate.
	resource := strings.TrimSpace(req.MySQLReplication.Resource)
	if resource == "" || !strings.EqualFold(resource, target) {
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
	b.WriteString("allow_irreversible:\n")
	b.WriteString("  - mysql.replica_switch\n")
	b.WriteString("steps:\n")
	b.WriteString("  - name: \"switch-replica\"\n")
	b.WriteString("    action: mysql.replica_switch\n")
	b.WriteString("    irreversible: true\n")
	b.WriteString("    args:\n")
	b.WriteString("      new_primary: " + strconv.Quote(spec.NewPrimary) + "\n")
	b.WriteString("      confirm: \"yes\"\n")
	return b.String()
}
