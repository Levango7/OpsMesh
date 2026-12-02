package proto

import "time"

const (
	ProposalRouteOpsMeshLocal = "opsmesh_local"
	ProposalRouteLEVEE        = "levee"
)

type ProposalPrincipal struct {
	PrincipalID   string `json:"principal_id"`
	PrincipalType string `json:"principal_type"`
	DisplayName   string `json:"display_name,omitempty"`
}

type ProposalSource struct {
	System      string            `json:"system"`
	AlertID     string            `json:"alert_id,omitempty"`
	IncidentID  string            `json:"incident_id,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	RequestedBy ProposalPrincipal `json:"requested_by"`
}

type ProposalIntent struct {
	Summary     string `json:"summary"`
	ChangeClass string `json:"change_class"`
}

type ProposalTarget struct {
	TargetID    string            `json:"target_id"`
	Kind        string            `json:"kind"`
	Address     string            `json:"address,omitempty"`
	Environment string            `json:"environment"`
	Labels      map[string]string `json:"labels,omitempty"`
}

type ProposalTargetScope struct {
	Environment string           `json:"environment"`
	Targets     []ProposalTarget `json:"targets"`
}

type ProposalModelInfo struct {
	Provider      string            `json:"provider"`
	Model         string            `json:"model"`
	Version       string            `json:"version"`
	PromptVersion string            `json:"prompt_version"`
	PromptDigest  *ResolutionDigest `json:"prompt_digest,omitempty"`
	GeneratedAt   time.Time         `json:"generated_at"`
}

type ProposalInference struct {
	Diagnosis        string            `json:"diagnosis"`
	Assumptions      []string          `json:"assumptions"`
	Model            ProposalModelInfo `json:"model"`
	ConfidenceSource string            `json:"confidence_source"`
	ModelConfidence  *float64          `json:"model_confidence"`
	GeneratedAt      time.Time         `json:"generated_at"`
}

type ProposedChange struct {
	WorkflowDraft      string   `json:"workflow_draft"`
	RollbackDraft      string   `json:"rollback_draft"`
	ActionTemplateRefs []string `json:"action_template_refs,omitempty"`
	DryRunRef          string   `json:"dry_run_ref,omitempty"`
}

type ProposalRiskHint struct {
	Code         string `json:"code"`
	SeverityHint string `json:"severity_hint"`
	Rationale    string `json:"rationale"`
}

type ProposalRoutingContext struct {
	Route         string   `json:"route"`
	RiskFloor     string   `json:"risk_floor"`
	PolicyVersion string   `json:"policy_version"`
	ReasonCodes   []string `json:"reason_codes"`
}

// ChangeProposal is decision evidence, never an executable OpsMesh task.
type ChangeProposal struct {
	SchemaVersion      string                  `json:"schema_version"`
	ProposalID         string                  `json:"proposal_id"`
	Revision           int                     `json:"revision"`
	PreviousProposalID string                  `json:"previous_proposal_id,omitempty"`
	TenantID           string                  `json:"tenant_id"`
	Source             ProposalSource          `json:"source"`
	Intent             ProposalIntent          `json:"intent"`
	TargetScope        ProposalTargetScope     `json:"target_scope"`
	Evidence           []ResolutionEvidenceRef `json:"evidence"`
	Inference          ProposalInference       `json:"inference"`
	ProposedChange     ProposedChange          `json:"proposed_change"`
	RiskHints          []ProposalRiskHint      `json:"risk_hints"`
	RoutingContext     ProposalRoutingContext  `json:"routing_context"`
	ExpiresAt          time.Time               `json:"expires_at"`
	IdempotencyKey     string                  `json:"idempotency_key"`
}
