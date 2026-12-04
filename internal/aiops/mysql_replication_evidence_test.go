package aiops

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const replicationStatusV84 = `*************************** 1. row ***************************
               Source_Host: db-primary-a
             Source_User: repl
        Replica_IO_Running: Yes
       Replica_SQL_Running: No
        Seconds_Behind_Source: 42
             Relay_Log_File: relay-bin.000456
              Relay_Log_Pos: 123456
             Relay_Log_Space: 789012
          Retrieved_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-12
           Executed_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-10
              Auto_Position: 1
              Channel_Name: 
              Last_IO_Errno: 0
             Last_SQL_Errno: 1053
            Master_Password: do-not-persist-this-value
`

func replicationObservation() *MySQLReplicationObservation {
	return &MySQLReplicationObservation{
		RawStatus: replicationStatusV84, Resource: "db-replica-b",
		ObservedAt: time.Now().UTC().Add(-time.Minute),
	}
}

func TestMySQLReplicationEvidenceParsesSourceReplicaAliases(t *testing.T) {
	obs := replicationObservation()
	facts, evidence, err := NewMySQLReplicationEvidence(obs)
	require.NoError(t, err)
	require.NotNil(t, facts.LagSeconds)
	assert.Equal(t, int64(42), *facts.LagSeconds)
	assert.Equal(t, "db-primary-a", facts.SourceHost)
	assert.Equal(t, "Yes", facts.IORunning)
	assert.Equal(t, "No", facts.SQLRunning)
	assert.True(t, facts.AutoPosition)
	require.NotNil(t, facts.RelayLogPosition)
	assert.Equal(t, uint64(123456), *facts.RelayLogPosition)
	require.NotNil(t, facts.RelayLogSpaceBytes)
	assert.Equal(t, uint64(789012), *facts.RelayLogSpaceBytes)
	assert.Equal(t, "db-replica-b", evidence.Resource)
	assert.Equal(t, "metric", evidence.Kind)
	assert.Equal(t, "machine_observed", evidence.Trust)
	assert.Equal(t, obs.ObservedAt.Add(15*time.Minute), evidence.ExpiresAt)

	encoded, err := json.Marshal(facts)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "do-not-persist-this-value")
	assert.NotContains(t, string(encoded), "Master_Password")

	// Identical observations are one evidence item, not two IDs.
	_, again, err := NewMySQLReplicationEvidence(obs)
	require.NoError(t, err)
	assert.Equal(t, evidence.EvidenceID, again.EvidenceID)
	assert.Equal(t, evidence.Digest, again.Digest)
}

func TestMySQLReplicationEvidenceNullLagIsNotZero(t *testing.T) {
	obs := replicationObservation()
	obs.RawStatus = strings.Replace(obs.RawStatus, "Seconds_Behind_Source: 42", "Seconds_Behind_Source: NULL", 1)
	facts, _, err := NewMySQLReplicationEvidence(obs)
	require.NoError(t, err)
	assert.Nil(t, facts.LagSeconds, "NULL means unknown, not zero lag")
}

func TestMySQLReplicationEvidenceRejectsMissingFactsAndBadTime(t *testing.T) {
	t.Run("missing thread state", func(t *testing.T) {
		obs := replicationObservation()
		obs.RawStatus = "Master_Host: db-a\nMaster_Password: secret-password\n"
		_, _, err := NewMySQLReplicationEvidence(obs)
		require.ErrorIs(t, err, ErrMySQLReplicationEvidenceInvalid)
		assert.NotContains(t, err.Error(), "secret-password", "errors must not quote raw status")
	})
	t.Run("invalid lag", func(t *testing.T) {
		obs := replicationObservation()
		obs.RawStatus = strings.Replace(obs.RawStatus, "Seconds_Behind_Source: 42", "Seconds_Behind_Source: unknown", 1)
		_, _, err := NewMySQLReplicationEvidence(obs)
		require.ErrorIs(t, err, ErrMySQLReplicationEvidenceInvalid)
	})
	t.Run("expiry before observation", func(t *testing.T) {
		obs := replicationObservation()
		obs.ExpiresAt = obs.ObservedAt.Add(-time.Second)
		_, _, err := NewMySQLReplicationEvidence(obs)
		require.ErrorIs(t, err, ErrMySQLReplicationEvidenceInvalid)
	})
}

func TestProposalIncludesReplicationEvidenceWithoutRawStatus(t *testing.T) {
	eng, st := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	req.MySQLReplication = replicationObservation()

	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	require.NotNil(t, res.MySQLReplication)
	require.NotNil(t, res.MySQLReplication.LagSeconds)
	assert.Equal(t, int64(42), *res.MySQLReplication.LagSeconds)
	require.Len(t, res.Proposal.Evidence, 1)
	assert.Equal(t, "db-replica-b", res.Proposal.Evidence[0].Resource)

	rec, err := st.AIChangeOutbox(context.Background(), "t1", model.AIChangeKindProposal, res.Proposal.IdempotencyKey)
	require.NoError(t, err)
	require.NotNil(t, rec)
	assert.NotContains(t, string(rec.Payload), "do-not-persist-this-value")
	assert.NotContains(t, string(rec.Payload), "Master_Password")
	parsed, err := proto.ParseChangeProposalForLEVEE(rec.Payload, time.Now().UTC())
	require.NoError(t, err)
	assert.Equal(t, res.Proposal.Evidence[0].EvidenceID, parsed.Evidence[0].EvidenceID)

	// Input is not mutated by evidence assembly.
	assert.Empty(t, req.Evidence)
}

func TestProposalReplicationEvidenceIsDeduped(t *testing.T) {
	eng, _ := newTestEngine(t)
	obs := replicationObservation()
	_, item, err := NewMySQLReplicationEvidence(obs)
	require.NoError(t, err)
	req := testProposalRequest(highRiskProposalPlan())
	req.Evidence = []proto.ResolutionEvidenceRef{*item}
	req.MySQLReplication = obs

	res, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.NoError(t, err)
	assert.Len(t, res.Proposal.Evidence, 1, "the same observation must not be attached twice")
	assert.Len(t, req.Evidence, 1, "the caller's evidence slice must not be rewritten")
}

func TestProposalRejectsExpiredReplicationObservation(t *testing.T) {
	eng, _ := newTestEngine(t)
	req := testProposalRequest(highRiskProposalPlan())
	req.MySQLReplication = replicationObservation()
	req.MySQLReplication.ObservedAt = time.Now().UTC().Add(-time.Hour)
	req.MySQLReplication.ExpiresAt = time.Now().UTC().Add(-time.Minute)

	_, err := eng.SubmitRemediationProposal(context.Background(), &req)
	require.ErrorIs(t, err, proto.ErrEvidenceExpired)
}

func TestProposalRejectsConflictingDuplicateEvidence(t *testing.T) {
	eng, st := newTestEngine(t)
	obs := replicationObservation()
	_, item, err := NewMySQLReplicationEvidence(obs)
	require.NoError(t, err)
	req := testProposalRequest(highRiskProposalPlan())
	req.Evidence = []proto.ResolutionEvidenceRef{*item}
	req.MySQLReplication = obs
	// The observation is now expired, while the caller-supplied item with the
	// same evidence ID still has a future expiry. The conflict must not let the
	// caller's fresher-looking copy launder the stale observation.
	obs.ExpiresAt = time.Now().UTC().Add(-time.Second)

	_, err = eng.SubmitRemediationProposal(context.Background(), &req)
	require.ErrorIs(t, err, proto.ErrInvalidProposal)
	rows, err := st.ListAIChangeOutbox(context.Background(), "t1", 10)
	require.NoError(t, err)
	assert.Empty(t, rows, "a conflicting evidence ID must not produce an outbox record")
}

func TestMySQLReplicationEvidenceRejectsMultipleRowsAndAliasDuplicates(t *testing.T) {
	t.Run("multiple rows", func(t *testing.T) {
		obs := replicationObservation()
		obs.RawStatus = replicationStatusV84 + "\n*************************** 2. row ***************************\n" + replicationStatusV84
		_, _, err := NewMySQLReplicationEvidence(obs)
		require.ErrorIs(t, err, ErrMySQLReplicationEvidenceInvalid)
	})
	t.Run("mixed aliases for one fact", func(t *testing.T) {
		obs := replicationObservation()
		obs.RawStatus = replicationStatusV84 + "\n               Master_Host: db-other\n"
		_, _, err := NewMySQLReplicationEvidence(obs)
		require.ErrorIs(t, err, ErrMySQLReplicationEvidenceInvalid)
	})
}
