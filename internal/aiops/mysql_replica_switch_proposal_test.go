package aiops

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplicaSwitchProposalUsesDeterministicMySQLAction(t *testing.T) {
	st := store.NewMemoryStore()
	eng := NewEngine(&config.Config{
		AIOpsEnabled: true, AIOpsModel: "test-model", AIOpsLEVEEApprovers: "alice,bob",
	}, st)
	req := testProposalRequest(testPlan())
	req.MySQLReplication = replicationObservation()
	req.ReplicaSwitch = &ReplicaSwitchProposalSpec{
		TargetHost: "p05-test-mysql-c", NewPrimary: "p05-test-mysql-b",
	}
	req.MySQLReplication.Resource = req.ReplicaSwitch.TargetHost

	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.NotNil(t, res.Delivery)
	assert.Equal(t, proto.ProposalRouteLEVEE, res.Proposal.RoutingContext.Route)
	assert.Equal(t, "high", res.Proposal.RoutingContext.RiskFloor)
	assert.Equal(t, "database", res.Proposal.Intent.ChangeClass)
	require.Len(t, res.Proposal.TargetScope.Targets, 1)
	assert.Equal(t, "p05-test-mysql-c", res.Proposal.TargetScope.Targets[0].TargetID)

	draft := res.Proposal.ProposedChange.WorkflowDraft
	assert.Contains(t, draft, "action: mysql.replica_switch")
	assert.Contains(t, draft, "irreversible: true")
	assert.Contains(t, draft, "allow_irreversible:\n  - mysql.replica_switch\n")
	assert.Contains(t, draft, "new_primary: \"p05-test-mysql-b\"")
	assert.Contains(t, draft, "confirm: \"yes\"")
	assert.NotContains(t, draft, "shell.exec")
	assert.Contains(t, draft, "level: high")
	assert.Equal(t, "MANUAL_ROLLBACK_REQUIRED", res.Proposal.ProposedChange.RollbackDraft[:len("MANUAL_ROLLBACK_REQUIRED")])
	assert.NotContains(t, res.Proposal.ProposedChange.RollbackDraft, "shell.exec")

	parsed, err := proto.ParseChangeProposalForLEVEE(mustProposalJSON(t, res.Proposal), time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, res.Proposal.ProposalID, parsed.ProposalID)
	rows, err := st.ListAIChangeOutbox(context.Background(), "t1", 10)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "the high-risk replica switch must use the existing outbox")
}

func TestReplicaSwitchProposalValidation(t *testing.T) {
	t.Run("fresh replication evidence is required", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "c", NewPrimary: "b"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrProposalEvidenceRequired)
	})
	t.Run("evidence must observe the target", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "c", NewPrimary: "b"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("target and new primary must differ", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.MySQLReplication.Resource = "same"
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "same", NewPrimary: "same"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("case-only difference is still the same host", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.MySQLReplication.Resource = "DB-C"
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "DB-C", NewPrimary: "db-c"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("empty target", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "", NewPrimary: "b"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("empty new primary", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "c", NewPrimary: ""}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("whitespace must be canonicalized by the caller", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: " c", NewPrimary: "b"}
		_, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid)
	})
	t.Run("shell metacharacters are rejected", func(t *testing.T) {
		for _, host := range []string{"c;id", "c$(id)", "c`id`", "c b", "c|id"} {
			eng, _ := newTestEngine(t)
			req := testProposalRequest(testPlan())
			req.MySQLReplication = replicationObservation()
			req.MySQLReplication.Resource = host
			req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: host, NewPrimary: "b"}
			_, err := eng.SubmitRemediationProposal(context.Background(), &req)
			require.ErrorIs(t, err, ErrReplicaSwitchProposalInvalid, host)
		}
	})
}

func TestReplicaSwitchProposalInvalidIsHTTP422(t *testing.T) {
	eng, _ := newTestEngine(t)
	h := NewHandler(eng)
	req := testProposalRequest(testPlan())
	req.MySQLReplication = replicationObservation()
	req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "", NewPrimary: "b"}
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequest(http.MethodPost, "/api/v1/aiops/propose", bytes.NewReader(raw))
	h.handlePropose(rec, httpReq)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
}

func TestReplicaSwitchProposalIDsIncludeTopology(t *testing.T) {
	eng, _ := newTestEngine(t)
	build := func(target, primary string) *ProposalResult {
		t.Helper()
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.MySQLReplication.Resource = target
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: target, NewPrimary: primary}
		res, err := eng.SubmitRemediationProposal(context.Background(), &req)
		require.NoError(t, err)
		return res
	}
	base := build("c", "b")
	otherPrimary := build("c", "different")
	otherTarget := build("c2", "b")
	assert.NotEqual(t, base.Proposal.ProposalID, otherPrimary.Proposal.ProposalID,
		"a different new-primary must not share one proposal ID")
	assert.NotEqual(t, base.ProposalDigest, otherPrimary.ProposalDigest)
	assert.NotEqual(t, base.Proposal.ProposalID, otherTarget.Proposal.ProposalID,
		"a different target must not share one proposal ID")
	assert.NotEqual(t, base.ProposalDigest, otherTarget.ProposalDigest)
}

func mustProposalJSON(t *testing.T, proposal *proto.ChangeProposal) []byte {
	t.Helper()
	raw, err := json.Marshal(proposal)
	require.NoError(t, err)
	return raw
}
