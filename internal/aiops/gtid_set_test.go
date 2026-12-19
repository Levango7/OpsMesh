package aiops

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	gtidSourceUUID = "3e11fa47-71ca-11e1-9e33-c80aa9429562"
	gtidLocalUUID  = "a137eab4-fbbb-11f1-b526-3ea0cd600eb5"
)

func TestGTIDSetSubset(t *testing.T) {
	cases := []struct {
		name     string
		subset   string
		superset string
		want     bool
	}{
		{"equal", gtidSourceUUID + ":1-12", gtidSourceUUID + ":1-12", true},
		{"executed has extra local uuid", gtidSourceUUID + ":1-12", gtidSourceUUID + ":1-12," + gtidLocalUUID + ":1-5", true},
		{"executed covers wider range", gtidSourceUUID + ":1-12", gtidSourceUUID + ":1-15", true},
		{"split intervals", gtidSourceUUID + ":1-12", gtidSourceUUID + ":1-5:6-12", true},
		{"missing range", gtidSourceUUID + ":1-12", gtidSourceUUID + ":1-10", false},
		{"missing uuid", gtidSourceUUID + ":1-12", gtidLocalUUID + ":1-12", false},
		{"malformed subset", "not-a-gtid", gtidSourceUUID + ":1-12", false},
		{"empty subset", "", gtidSourceUUID + ":1-12", false},
		{"trailing comma truncated set", gtidSourceUUID + ":1-12,", gtidSourceUUID + ":1-12", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gtidSetSubset(tc.subset, tc.superset))
		})
	}
}

func TestHealthyNoBacklogAcceptsReplicaLocalTransactions(t *testing.T) {
	raw := healthyReplicationStatus()
	raw = strings.Replace(raw,
		"Executed_Gtid_Set: "+gtidSourceUUID+":1-12",
		"Executed_Gtid_Set: "+gtidSourceUUID+":1-12,\n"+gtidLocalUUID+":1-5", 1)
	facts, _, err := NewMySQLReplicationEvidence(&MySQLReplicationObservation{
		RawStatus: raw, Resource: "c", ObservedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.Equal(t, gtidSourceUUID+":1-12,"+gtidLocalUUID+":1-5", facts.ExecutedGTIDSet,
		"continuation lines belong to the GTID field they wrap")
	assert.True(t, facts.HealthyNoBacklog())
}

func TestHealthyNoBacklogRejectsPendingRetrievedRange(t *testing.T) {
	raw := healthyReplicationStatus()
	raw = strings.Replace(raw,
		"Retrieved_Gtid_Set: "+gtidSourceUUID+":1-12",
		"Retrieved_Gtid_Set: "+gtidSourceUUID+":1-14", 1)
	facts, _, err := NewMySQLReplicationEvidence(&MySQLReplicationObservation{
		RawStatus: raw, Resource: "c", ObservedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.False(t, facts.HealthyNoBacklog())
}
