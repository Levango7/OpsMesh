package aiops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
)

func TestSubmitRemediationProposalReturnsValidatedProposal(t *testing.T) {
	eng, st := newTestEngine(t)
	plan := testPlan()
	plan.Safety.RiskLevel = RiskHigh
	plan.Safety.RollbackCmd = "systemctl start nginx"
	plan.Commands[0].Command = "systemctl stop nginx"
	req := testProposalRequest(plan)
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil {
		t.Fatal(err)
	}
	proposal := res.Proposal
	if proposal == nil || proposal.RoutingContext.Route != proto.ProposalRouteLEVEE || proposal.RoutingContext.RiskFloor != RiskHigh {
		t.Fatalf("unexpected high-risk proposal: %+v", proposal)
	}
	if proposal.Source.CreatedAt != plan.GeneratedAt || proposal.ExpiresAt.Sub(plan.GeneratedAt) != 15*time.Minute {
		t.Fatalf("unstable proposal timestamps: %+v", proposal)
	}
	if len(proposal.Evidence) != 1 || proposal.Evidence[0].Resource != "alert://alert-test" {
		t.Fatalf("alert evidence missing: %+v", proposal.Evidence)
	}
	if proposal.Inference.ModelConfidence != nil || proposal.Inference.Model.PromptDigest == nil || proposal.Inference.Model.Model != "test-model" {
		t.Fatalf("model metadata is wrong: %+v", proposal.Inference)
	}
	if !strings.Contains(proposal.ProposedChange.WorkflowDraft, "action: shell.exec") ||
		!strings.Contains(proposal.ProposedChange.RollbackDraft, "systemctl start nginx") {
		t.Fatal("workflow or rollback draft missing commands")
	}
	if res.ProposalDigest == "" || len(st.GetTasks("a1")) != 0 {
		t.Fatalf("proposal created a task: digest=%q tasks=%d", res.ProposalDigest, len(st.GetTasks("a1")))
	}
	if err := proposal.Validate(time.Now().UTC()); err != nil {
		t.Fatalf("proposal failed validation: %v", err)
	}
	replayed, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Proposal.ProposalID != proposal.ProposalID || replayed.ProposalDigest != res.ProposalDigest {
		t.Fatalf("idempotent retry changed content: first=%+v replay=%+v", proposal, replayed.Proposal)
	}
}

func TestSubmitRemediationProposalDoesNotRequireTaskStore(t *testing.T) {
	eng := NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, nil)
	req := testProposalRequest(testPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if err != nil || res.Proposal == nil {
		t.Fatalf("nil task store must not block proposals: res=%+v err=%v", res, err)
	}
}

func TestSubmitRemediationProposalRejectsMissingEvidence(t *testing.T) {
	eng, st := newTestEngine(t)
	_, err := eng.SubmitRemediationProposal(context.Background(), &ProposeRemediationRequest{Plan: testPlan(), TenantID: "t1"})
	if !errors.Is(err, ErrProposalEvidenceRequired) {
		t.Fatalf("expected evidence error, got %v", err)
	}
	if tasks := st.GetTasks("a1"); len(tasks) != 0 {
		t.Fatalf("missing evidence created tasks: %d", len(tasks))
	}
}

func TestSubmitRemediationProposalRejectsAllBlocked(t *testing.T) {
	eng, _ := newTestEngine(t)
	plan := testPlan()
	plan.Commands = []RemediationCommand{{AgentID: "a1", Command: "rm -rf /", Type: "shell"}}
	req := testProposalRequest(plan)
	_, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if !errors.Is(err, ErrProposalNoExecutableChange) {
		t.Fatalf("expected no executable change, got %v", err)
	}
}

func TestSubmitRemediationProposalRejectsExpiredEvidence(t *testing.T) {
	eng, _ := newTestEngine(t)
	plan := testPlan()
	plan.GeneratedAt = time.Now().Add(-2 * time.Hour).UTC()
	req := testProposalRequest(plan)
	_, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if !errors.Is(err, proto.ErrProposalExpired) {
		t.Fatalf("expected proposal expiry, got %v", err)
	}
}

func TestSubmitRemediationProposalRejectsCredentialMaterial(t *testing.T) {
	eng, _ := newTestEngine(t)
	plan := testPlan()
	plan.Commands[0].Command = "mysql://replica:secret-password@db03.prod.internal:3306/orders"
	req := testProposalRequest(plan)
	_, err := eng.SubmitRemediationProposal(context.Background(), &req)
	if !errors.Is(err, proto.ErrProposalSecret) {
		t.Fatalf("expected credential rejection, got %v", err)
	}
}

func TestSubmitRemediationProposalRejectsCredentialAssignments(t *testing.T) {
	for _, command := range []string{
		"mysql -uroot -pS3cr3t -e 'select 1'",
		`curl -H "Authorization: Bearer abc.def" https://example.invalid`,
		"app --api-key=deadbeef",
	} {
		eng, _ := newTestEngine(t)
		plan := testPlan()
		plan.Commands[0].Command = command
		req := testProposalRequest(plan)
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		if !errors.Is(err, proto.ErrProposalSecret) {
			t.Fatalf("command %q: expected credential rejection, got %v", command, err)
		}
	}
}

func TestProposeEndpointRejectsMissingEvidenceWith422(t *testing.T) {
	eng, _ := newTestEngine(t)
	h := NewHandler(eng)
	body, err := json.Marshal(ProposeRemediationRequest{Plan: testPlan(), TenantID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", strings.NewReader(string(body)))
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	h.handlePropose(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestProposeEndpointTenantHeaderOverridesBody(t *testing.T) {
	eng, _ := newTestEngine(t)
	h := NewHandler(eng)
	input := testProposalRequest(testPlan())
	input.TenantID = "other-tenant"
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", strings.NewReader(string(body)))
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	h.handlePropose(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var result ProposalResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Proposal.TenantID != "t1" {
		t.Fatalf("body tenant overrode gateway: %q", result.Proposal.TenantID)
	}
}
