package aiops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func highRiskProposalPlan() *RemediationPlan {
	return &RemediationPlan{
		Title: "stop service",
		Commands: []RemediationCommand{
			{AgentID: "a1", Command: "systemctl stop nginx", Type: "shell"},
		},
		Safety:      RemediationSafety{RiskLevel: RiskLow},
		GeneratedAt: time.Now().UTC(),
	}
}

func TestHighRiskProposalIsPersistedInOutboxWithExactPayload(t *testing.T) {
	eng, st := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.NotNil(t, res.Delivery)
	assert.Equal(t, model.ProposalDeliveryPending, res.Delivery.State)
	require.Equal(t, proto.ProposalRouteLEVEE, res.Proposal.RoutingContext.Route)

	rec, err := st.GetProposalDelivery(context.Background(), "t1", res.Proposal.ProposalID, res.Proposal.Revision)
	require.NoError(t, err)
	require.NotNil(t, rec, "a high-risk proposal must not report success without a durable outbox row")
	assert.Equal(t, model.ProposalDeliveryPending, rec.State)
	assert.Equal(t, res.ProposalDigest, rec.ProposalDigest)
	digest, err := proto.ComputeProposalDigest([]byte(rec.Payload))
	require.NoError(t, err)
	assert.Equal(t, res.ProposalDigest, digest)
	parsed, err := proto.ParseChangeProposalForLEVEE([]byte(rec.Payload), time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, res.Proposal.ProposalID, parsed.ProposalID)
	assert.Equal(t, proto.ProposalRouteLEVEE, parsed.RoutingContext.Route)
}

func TestHighRiskProposalReplayDoesNotDuplicateOutbox(t *testing.T) {
	eng, st := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	first, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	second, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.NotNil(t, second.Delivery)
	assert.Equal(t, first.Delivery.ID, second.Delivery.ID)
	rows, err := st.ListProposalDeliveries(context.Background(), "t1", 10)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
}

func TestLowRiskProposalDoesNotEnterLEVEEOutbox(t *testing.T) {
	eng, st := newTestEngine(t)
	req := testProposalRequest(testPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	assert.Nil(t, res.Delivery)
	rows, err := st.ListProposalDeliveries(context.Background(), "t1", 10)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestHighRiskProposalFailsClosedWithoutDurableOutbox(t *testing.T) {
	eng := NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, nil)
	req := testProposalRequest(highRiskProposalPlan())
	_, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.ErrorIs(t, err, ErrProposalOutboxUnavailable)
}

func TestLEVEECrossProcessProposalAcceptance(t *testing.T) {
	endpoint := os.Getenv("OPSMESH_TEST_LEVEE_URL")
	token := os.Getenv("OPSMESH_TEST_LEVEE_TOKEN")
	if endpoint == "" || token == "" {
		t.Skip("OPSMESH_TEST_LEVEE_URL/TOKEN not set; skipping real LEVEE acceptance")
	}
	eng, st := newTestEngine(t)
	if raw := os.Getenv("OPSMESH_TEST_LEVEE_APPROVERS"); raw != "" {
		for _, name := range strings.Split(raw, ",") {
			if name = strings.TrimSpace(name); name != "" {
				eng.cfg.LEVEEApprovers = append(eng.cfg.LEVEEApprovers, name)
			}
		}
	}
	req := testProposalRequest(highRiskProposalPlan())
	// The LEVEE service credential is tenant-bound; a real deployment must
	// provision the token for the same tenant as the proposals it submits.
	req.TenantID = "default"
	if req.Alert != nil {
		req.Alert.TenantID = "default"
	}
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.NotNil(t, res.Delivery)
	rec, err := st.GetProposalDelivery(context.Background(), "default", res.Proposal.ProposalID, res.Proposal.Revision)
	require.NoError(t, err)
	require.NotNil(t, rec)

	client := NewLEVEEClient(endpoint, token, 10*time.Second)
	first, err := client.Submit(context.Background(), rec)
	require.NoError(t, err)
	assert.Equal(t, res.Proposal.ProposalID, first.ProposalID)
	assert.Equal(t, res.ProposalDigest, first.ProposalDigest.Value)
	assert.NotEmpty(t, first.ChangeID, "a real draft Change must be created even when planning is unavailable")
	assert.NotContains(t, []string{"approved", "executing", "completed"}, first.State,
		"acceptance must never imply approval or execution")

	replay, err := client.Submit(context.Background(), rec)
	require.NoError(t, err)
	assert.Equal(t, first.ChangeID, replay.ChangeID, "replaying the same revision must not create a second Change")
	assert.Equal(t, first.State, replay.State)
}

func TestHighRiskProposalEmbedsOperatorApproversNotModelNames(t *testing.T) {
	st := store.NewMemoryStore()
	eng := NewEngine(&config.Config{
		AIOpsEnabled: true, AIOpsModel: "test-model",
		AIOpsLEVEEApprovers: "alice, bob,alice, ,",
	}, st)
	req := testProposalRequest(highRiskProposalPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.Equal(t, proto.ProposalRouteLEVEE, res.Proposal.RoutingContext.Route)
	draft := res.Proposal.ProposedChange.WorkflowDraft
	assert.Contains(t, draft, "approval:\n  level: high\n  approvers: [\"alice\", \"bob\"]")
	assert.NotContains(t, draft, "model-approver")
}

func TestHighRiskProposalWithoutApproversStillQueuesForHonestRepair(t *testing.T) {
	eng, _ := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	assert.NotContains(t, res.Proposal.ProposedChange.WorkflowDraft, "approval:",
		"the model must not invent approvers; LEVEE will stop at needs_repair")
}

func TestLEVEEClientRequiresConfiguredTokenAndRefusesRedirects(t *testing.T) {
	assert.False(t, NewLEVEEClient("", "tok", time.Second).Configured())
	assert.False(t, NewLEVEEClient("http://levee", "", time.Second).Configured())

	reached := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()

	client := NewLEVEEClient(redirect.URL, "service-token", time.Second)
	delivery := &model.ProposalDelivery{TenantID: "default", ProposalID: "p", Revision: 1, Payload: `{}`}
	_, err := client.Submit(context.Background(), delivery)
	require.Error(t, err)
	assert.False(t, reached, "the service token must not be replayed to a redirect target")
	var derr *LEVEEDeliveryError
	require.True(t, errors.As(err, &derr))
	assert.False(t, derr.Retryable)
	assert.Equal(t, http.StatusTemporaryRedirect, derr.StatusCode)
}

func TestDeliveriesEndpointExposesOutboxWithoutPayload(t *testing.T) {
	eng, st := newTestEngine(t)
	_, _, err := st.EnqueueProposalDelivery(context.Background(), &model.ProposalDelivery{
		TenantID: "t1", ProposalID: "proposal-list", Revision: 1,
		IdempotencyKey: "proposal-list-v1", ProposalDigest: "digest-list",
		Payload: `{"secretish":"payload must not be re-served"}`, State: model.ProposalDeliveryPending,
	})
	require.NoError(t, err)
	h := NewHandler(eng)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/aiops/deliveries", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	h.handleDeliveries(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp struct {
		Deliveries []ProposalDeliveryView `json:"deliveries"`
		Count      int                    `json:"count"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Count)
	assert.Equal(t, "proposal-list", resp.Deliveries[0].ProposalID)
	assert.NotContains(t, rec.Body.String(), "payload must not be re-served",
		"the observability projection must not echo the stored proposal body")
}

func TestOutboxConflictIsSurfaced(t *testing.T) {
	eng, _ := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	first, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)

	tampered := *first.Proposal
	tampered.Intent.Summary = "different content under the same revision"
	_, err = eng.enqueueProposalDelivery(context.Background(), &req, &tampered, "different-digest")
	require.True(t, errors.Is(err, ErrProposalDeliveryConflict), "got %v", err)
}
