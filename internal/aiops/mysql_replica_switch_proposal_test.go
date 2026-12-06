package aiops

import (
	"context"
	"encoding/json"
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
	assert.Contains(t, draft, "new_primary: \"p05-test-mysql-b\"")
	assert.Contains(t, draft, "confirm: \"yes\"")
	assert.NotContains(t, draft, "shell.exec")
	assert.Contains(t, draft, "level: high")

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
	t.Run("target and new primary must differ", func(t *testing.T) {
		eng, _ := newTestEngine(t)
		req := testProposalRequest(testPlan())
		req.MySQLReplication = replicationObservation()
		req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "same", NewPrimary: "same"}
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
}

func TestReplicaSwitchProposalIDsIncludeTopology(t *testing.T) {
	eng, _ := newTestEngine(t)
	req := testProposalRequest(testPlan())
	req.MySQLReplication = replicationObservation()
	req.ReplicaSwitch = &ReplicaSwitchProposalSpec{TargetHost: "c", NewPrimary: "b"}
	first, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)

	req.ReplicaSwitch.NewPrimary = "different"
	second, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	assert.NotEqual(t, first.Proposal.ProposalID, second.Proposal.ProposalID,
		"different target/new-primary topology must not share one proposal ID")
}

func mustProposalJSON(t *testing.T, proposal *proto.ChangeProposal) []byte {
	t.Helper()
	raw, err := json.Marshal(proposal)
	require.NoError(t, err)
	return raw
}
