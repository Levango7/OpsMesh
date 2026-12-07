package aiops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

var (
	ErrProposalEvidenceRequired   = errors.New("aiops: evidence is required before submitting a proposal")
	ErrProposalNoExecutableChange = errors.New("aiops: no executable change remains after deterministic filtering")
)

func alertEvidence(alert *proto.Alert, observedAt time.Time, expiresAt time.Time) (proto.ResolutionEvidenceRef, error) {
	if alert == nil {
		return proto.ResolutionEvidenceRef{}, ErrProposalEvidenceRequired
	}
	raw, err := json.Marshal(alert)
	if err != nil {
		return proto.ResolutionEvidenceRef{}, err
	}
	digest := sha256.Sum256(raw)
	digestHex := hex.EncodeToString(digest[:])
	return proto.ResolutionEvidenceRef{
		EvidenceID: "ev-alert-" + digestHex[:24], SourceSystem: "opsmesh", Kind: "alert",
		Resource: "alert://" + alert.AlertID, ObservedAt: observedAt, ExpiresAt: expiresAt,
		Digest: proto.ResolutionDigest{Alg: "sha256", Value: digestHex}, Trust: "machine_observed", Classification: "internal",
	}, nil
}

func latestEvidenceTime(evidence []proto.ResolutionEvidenceRef) time.Time {
	var latest time.Time
	for _, item := range evidence {
		if item.ObservedAt.After(latest) {
			latest = item.ObservedAt
		}
	}
	return latest.UTC()
}

func inferProposalClass(plan *RemediationPlan) string {
	var text strings.Builder
	if plan != nil {
		text.WriteString(strings.ToLower(plan.Title))
		for _, cmd := range plan.Commands {
			text.WriteByte(' ')
			text.WriteString(strings.ToLower(cmd.Command))
		}
	}
	value := text.String()
	switch {
	case strings.Contains(value, "mysql"), strings.Contains(value, "postgres"), strings.Contains(value, "replication"), strings.Contains(value, "database"):
		return "database"
	case strings.Contains(value, "iptables"), strings.Contains(value, "ip route"), strings.Contains(value, "network"), strings.Contains(value, "dns"):
		return "network"
	case strings.Contains(value, "systemctl"), strings.Contains(value, "service"), strings.Contains(value, "nginx"), strings.Contains(value, "docker"):
		return "service"
	case strings.Contains(value, "config"), strings.Contains(value, "file"):
		return "configuration"
	default:
		return "other"
	}
}

func proposalTargetHosts(commands []RemediationCommand) []string {
	seen := make(map[string]struct{})
	hosts := make([]string, 0, len(commands))
	for _, cmd := range commands {
		agentID := strings.TrimSpace(cmd.AgentID)
		if agentID == "" {
			continue
		}
		if _, exists := seen[agentID]; exists {
			continue
		}
		seen[agentID] = struct{}{}
		hosts = append(hosts, agentID)
	}
	return hosts
}

func proposalTargetBlock(hosts []string) string {
	quoted := make([]string, 0, len(hosts))
	for _, host := range hosts {
		quoted = append(quoted, strconv.Quote(host))
	}
	return fmt.Sprintf("target:\n  name: ai-remediation-targets\n  type: host\n  hosts: [%s]\n  min_count: 1\n  max_count: %d\n", strings.Join(quoted, ", "), len(hosts))
}

func proposalWorkflowDraft(plan *RemediationPlan, commands []RemediationCommand, hosts []string, approvers []string) string {
	var b strings.Builder
	b.WriteString("name: " + strconv.Quote(plan.Title) + "\n")
	b.WriteString("version: \"1.0\"\n")
	b.WriteString(proposalTargetBlock(hosts))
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
	for i, cmd := range commands {
		fmt.Fprintf(&b, "  - name: %s\n", strconv.Quote(fmt.Sprintf("cmd-%d", i)))
		b.WriteString("    action: shell.exec\n")
		b.WriteString("    args:\n")
		b.WriteString("      cmd: " + strconv.Quote(cmd.Command) + "\n")
	}
	return b.String()
}

func proposalRollbackDraft(plan *RemediationPlan, hosts []string) string {
	rollback := strings.TrimSpace(plan.Safety.RollbackCmd)
	if rollback == "" {
		return "MANUAL_ROLLBACK_REQUIRED: no verified automatic rollback was supplied"
	}
	var b strings.Builder
	b.WriteString("name: " + strconv.Quote(plan.Title+"-rollback") + "\n")
	b.WriteString("version: \"1.0\"\n")
	b.WriteString(proposalTargetBlock(hosts))
	b.WriteString("steps:\n  - name: rollback-command\n    action: shell.exec\n    args:\n")
	b.WriteString("      cmd: " + strconv.Quote(rollback) + "\n")
	return b.String()
}

func buildChangeProposal(e *Engine, req *ProposeRemediationRequest, plan *RemediationPlan, assessment RiskAssessment, kept []RemediationCommand) (*proto.ChangeProposal, string, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	evidence := append([]proto.ResolutionEvidenceRef(nil), req.Evidence...)
	generatedAt := plan.GeneratedAt.UTC()
	if generatedAt.IsZero() {
		generatedAt = latestEvidenceTime(evidence)
	}
	if generatedAt.IsZero() && req.Alert != nil {
		generatedAt = req.Alert.CreatedAt.UTC()
	}
	if generatedAt.IsZero() {
		generatedAt = latestEvidenceTime(evidence)
	}
	if generatedAt.IsZero() {
		return nil, "", ErrProposalEvidenceRequired
	}
	expiresAt := generatedAt.Add(15 * time.Minute)
	if len(evidence) == 0 && req.Alert != nil {
		item, err := alertEvidence(req.Alert, generatedAt, expiresAt)
		if err != nil {
			return nil, "", err
		}
		evidence = append(evidence, item)
	}
	if len(evidence) == 0 {
		return nil, "", ErrProposalEvidenceRequired
	}
	hosts := proposalTargetHosts(kept)
	if req.ReplicaSwitch != nil {
		hosts = []string{req.ReplicaSwitch.TargetHost}
	} else if len(hosts) == 0 || len(kept) == 0 {
		return nil, "", ErrProposalNoExecutableChange
	}
	targets := make([]proto.ProposalTarget, 0, len(hosts))
	environment := strings.TrimSpace(req.Environment)
	if environment == "" {
		environment = "unspecified"
	}
	for _, host := range hosts {
		targets = append(targets, proto.ProposalTarget{TargetID: host, Kind: "host", Environment: environment})
	}
	requestedBy := proto.ProposalPrincipal{PrincipalID: "opsmesh-ai-proposal-service", PrincipalType: "service"}
	if req.RequestedBy != nil {
		requestedBy = *req.RequestedBy
	}
	alertID := ""
	if req.Alert != nil {
		alertID = req.Alert.AlertID
	}
	identityRaw, err := json.Marshal(struct {
		TenantID      string                     `json:"tenant_id"`
		AlertID       string                     `json:"alert_id"`
		Title         string                     `json:"title"`
		Plan          *RemediationPlan           `json:"plan"`
		ReplicaSwitch *ReplicaSwitchProposalSpec `json:"replica_switch,omitempty"`
	}{TenantID: tenantID, AlertID: alertID, Title: plan.Title, Plan: plan, ReplicaSwitch: req.ReplicaSwitch})
	if err != nil {
		return nil, "", err
	}
	identityHash := sha256.Sum256(identityRaw)
	proposalID := "proposal-" + hex.EncodeToString(identityHash[:])[:24]
	route := proto.ProposalRouteOpsMeshLocal
	reasonCodes := []string{"ai-generated-action", "risk-level-" + assessment.Level}
	var workflowApprovers []string
	if assessment.Level == RiskHigh {
		route = proto.ProposalRouteLEVEE
		reasonCodes = append(reasonCodes, "high-risk-change")
		workflowApprovers = append([]string{}, e.cfg.LEVEEApprovers...)
	}
	workflowDraft := proposalWorkflowDraft(plan, kept, hosts, workflowApprovers)
	proposalClass := inferProposalClass(plan)
	if req.ReplicaSwitch != nil {
		workflowDraft = replicaSwitchWorkflowDraft(req.ReplicaSwitch, workflowApprovers)
		proposalClass = "database"
	}
	riskHints := make([]proto.ProposalRiskHint, 0, len(assessment.Reasons))
	for i, reason := range assessment.Reasons {
		riskHints = append(riskHints, proto.ProposalRiskHint{Code: fmt.Sprintf("risk-%03d", i+1), SeverityHint: assessment.Level, Rationale: reason})
	}
	promptHash := sha256.Sum256([]byte(systemPromptRemediation()))
	rollbackDraft := proposalRollbackDraft(plan, hosts)
	if req.ReplicaSwitch != nil {
		// The deterministic replica-switch path must not smuggle caller
		// RollbackCmd text into the proposal: a topology switch has no verified
		// automatic inverse, so the honest artifact is a manual marker.
		rollbackDraft = "MANUAL_ROLLBACK_REQUIRED: replica topology switch is irreversible; restore the previous replication source from the operator runbook"
	}
	proposal := &proto.ChangeProposal{
		SchemaVersion: proto.AIChangeSchemaVersionV1, ProposalID: proposalID, Revision: 1, TenantID: tenantID,
		Source:      proto.ProposalSource{System: "opsmesh", AlertID: alertID, IncidentID: req.IncidentID, CreatedAt: generatedAt, RequestedBy: requestedBy},
		Intent:      proto.ProposalIntent{Summary: plan.Title, ChangeClass: proposalClass},
		TargetScope: proto.ProposalTargetScope{Environment: environment, Targets: targets}, Evidence: evidence,
		Inference: proto.ProposalInference{Diagnosis: plan.Title, Assumptions: append([]string{}, plan.Safety.Notes...),
			Model: proto.ProposalModelInfo{Provider: string(e.cfg.Provider), Model: e.cfg.Model, Version: "unspecified", PromptVersion: "remediation-v1",
				PromptDigest: &proto.ResolutionDigest{Alg: "sha256", Value: hex.EncodeToString(promptHash[:])}, GeneratedAt: generatedAt},
			ConfidenceSource: "model_self_report", ModelConfidence: nil, GeneratedAt: generatedAt},
		ProposedChange: proto.ProposedChange{WorkflowDraft: workflowDraft, RollbackDraft: rollbackDraft},
		RiskHints:      riskHints,
		RoutingContext: proto.ProposalRoutingContext{Route: route, RiskFloor: assessment.Level, PolicyVersion: "opsmesh-ai-routing/2026-12-02", ReasonCodes: reasonCodes},
		ExpiresAt:      expiresAt, IdempotencyKey: proposalID + "-v1",
	}
	if err := proposal.Validate(time.Now().UTC()); err != nil {
		return nil, "", err
	}
	digest, err := proposal.Digest()
	if err != nil {
		return nil, "", err
	}
	return proposal, digest, nil
}
