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
)

const (
	// MySQLReplicationSchemaV1 identifies the bounded, machine-observed facts
	// extracted from SHOW SLAVE STATUS. The raw status text is not retained.
	MySQLReplicationSchemaV1 = "mysql-replication-status/v1"
	maxReplicationStatusSize = 256 << 10
	maxReplicationGTIDSize   = 64 << 10
)

// ErrMySQLReplicationEvidenceInvalid is returned when the observation cannot
// prove replication state. Errors never quote the raw status text because it
// may contain environment-specific or sensitive details.
var ErrMySQLReplicationEvidenceInvalid = errors.New("aiops: invalid MySQL replication evidence")

// MySQLReplicationObservation is the optional input attached to a proposal
// request. Resource identifies the replica (for example "db-replica-b"), not a
// connection string. ExpiresAt defaults to ObservedAt + 15 minutes.
type MySQLReplicationObservation struct {
	RawStatus  string    `json:"rawStatus"`
	Resource   string    `json:"resource"`
	ObservedAt time.Time `json:"observedAt"`
	ExpiresAt  time.Time `json:"expiresAt,omitempty"`
}

// MySQLReplicationFacts is the bounded machine-fact projection used for
// diagnosis and evidence digesting. NULL lag is deliberately different from
// zero: LagSeconds == nil means MySQL reported no usable delay value.
type MySQLReplicationFacts struct {
	SchemaVersion      string    `json:"schema_version"`
	Resource           string    `json:"resource"`
	ObservedAt         time.Time `json:"observed_at"`
	SourceHost         string    `json:"source_host"`
	ChannelName        string    `json:"channel_name,omitempty"`
	IORunning          string    `json:"io_running"`
	SQLRunning         string    `json:"sql_running"`
	LagSeconds         *int64    `json:"lag_seconds"`
	RelayLogFile       string    `json:"relay_log_file,omitempty"`
	RelayLogPosition   *uint64   `json:"relay_log_position,omitempty"`
	RelayLogSpaceBytes *uint64   `json:"relay_log_space_bytes,omitempty"`
	AutoPosition       bool      `json:"auto_position"`
	RetrievedGTIDSet   string    `json:"retrieved_gtid_set,omitempty"`
	ExecutedGTIDSet    string    `json:"executed_gtid_set,omitempty"`
	LastIOErrno        string    `json:"last_io_errno,omitempty"`
	LastSQLErrno       string    `json:"last_sql_errno,omitempty"`
}

var replicationFieldAliases = map[string]string{
	"Source_Host":           "Master_Host",
	"Source_User":           "Master_User",
	"Source_Port":           "Master_Port",
	"Replica_IO_Running":    "Slave_IO_Running",
	"Replica_SQL_Running":   "Slave_SQL_Running",
	"Seconds_Behind_Source": "Seconds_Behind_Master",
	"Relay_Log_Space":       "Relay_Log_Space",
	"Retrieved_Gtid_Set":    "Retrieved_Gtid_Set",
	"Executed_Gtid_Set":     "Executed_Gtid_Set",
	"Relay_Log_File":        "Relay_Log_File",
	"Relay_Log_Pos":         "Relay_Log_Pos",
	"Auto_Position":         "Auto_Position",
	"Channel_Name":          "Channel_Name",
	"Last_IO_Errno":         "Last_IO_Errno",
	"Last_SQL_Errno":        "Last_SQL_Errno",
	"Seconds_Behind_Master": "Seconds_Behind_Master",
	"Slave_IO_Running":      "Slave_IO_Running",
	"Slave_SQL_Running":     "Slave_SQL_Running",
	"Master_Host":           "Master_Host",
}

// NewMySQLReplicationEvidence validates one SHOW SLAVE STATUS observation,
// extracts bounded facts and returns the ai-change/v1 evidence reference. The
// evidence digest covers the canonical facts JSON, so semantically identical
// observations produce the same evidence ID without retaining raw log text.
func NewMySQLReplicationEvidence(obs *MySQLReplicationObservation) (*MySQLReplicationFacts, *proto.ResolutionEvidenceRef, error) {
	if obs == nil {
		return nil, nil, fmt.Errorf("%w: observation is required", ErrMySQLReplicationEvidenceInvalid)
	}
	if len(obs.RawStatus) == 0 || len(obs.RawStatus) > maxReplicationStatusSize {
		return nil, nil, fmt.Errorf("%w: raw status is empty or exceeds the size limit", ErrMySQLReplicationEvidenceInvalid)
	}
	resource := strings.TrimSpace(obs.Resource)
	if resource == "" || len(resource) > 512 {
		return nil, nil, fmt.Errorf("%w: resource is required and must be at most 512 bytes", ErrMySQLReplicationEvidenceInvalid)
	}
	if obs.ObservedAt.IsZero() {
		return nil, nil, fmt.Errorf("%w: observed_at is required", ErrMySQLReplicationEvidenceInvalid)
	}
	observedAt := obs.ObservedAt.UTC()
	expiresAt := obs.ExpiresAt.UTC()
	if expiresAt.IsZero() {
		expiresAt = observedAt.Add(15 * time.Minute)
	}
	if !expiresAt.After(observedAt) {
		return nil, nil, fmt.Errorf("%w: expires_at must be after observed_at", ErrMySQLReplicationEvidenceInvalid)
	}

	fields, err := parseReplicationStatusFields(obs.RawStatus)
	if err != nil {
		return nil, nil, err
	}
	facts, err := replicationFactsFromFields(resource, observedAt, fields)
	if err != nil {
		return nil, nil, err
	}
	canonical, err := json.Marshal(facts)
	if err != nil {
		return nil, nil, fmt.Errorf("aiops: encode replication evidence: %w", err)
	}
	digest := sha256.Sum256(canonical)
	digestHex := hex.EncodeToString(digest[:])
	return facts, &proto.ResolutionEvidenceRef{
		EvidenceID: "ev-mysql-replication-" + digestHex[:24], SourceSystem: "opsmesh", Kind: "metric",
		Resource: resource, ObservedAt: observedAt, ExpiresAt: expiresAt,
		Digest: proto.ResolutionDigest{Alg: "sha256", Value: digestHex},
		Trust:  "machine_observed", Classification: "internal",
	}, nil
}

// parseReplicationStatusFields accepts both the older Master/Slave names and
// the newer Source/Replica names. Only whitelisted fields are returned. A
// single observation must describe exactly one row/channel: duplicate fields,
// mixed aliases for the same fact and multiple row markers are all refused
// rather than silently assembled into misleading machine evidence.
func parseReplicationStatusFields(raw string) (map[string]string, error) {
	fields := make(map[string]string)
	rowMarkers := 0
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "*") && strings.Contains(trimmed, ". row ") {
			rowMarkers++
			if rowMarkers > 1 {
				return nil, fmt.Errorf("%w: multiple replication rows/channels are not one observation", ErrMySQLReplicationEvidenceInvalid)
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		canonical, ok := replicationFieldAliases[key]
		if !ok {
			continue
		}
		if _, exists := fields[canonical]; exists {
			return nil, fmt.Errorf("%w: duplicate field or mixed Source/Master alias", ErrMySQLReplicationEvidenceInvalid)
		}
		fields[canonical] = strings.TrimSpace(value)
	}
	return fields, nil
}

func replicationFactsFromFields(resource string, observedAt time.Time, fields map[string]string) (*MySQLReplicationFacts, error) {
	sourceHost := fields["Master_Host"]
	ioRunning := fields["Slave_IO_Running"]
	sqlRunning := fields["Slave_SQL_Running"]
	lagRaw, hasLag := fields["Seconds_Behind_Master"]
	if sourceHost == "" || ioRunning == "" || sqlRunning == "" || !hasLag {
		return nil, fmt.Errorf("%w: source host, IO/SQL thread state and lag field are required", ErrMySQLReplicationEvidenceInvalid)
	}
	if len(sourceHost) > 255 || len(ioRunning) > 32 || len(sqlRunning) > 32 {
		return nil, fmt.Errorf("%w: replication state field exceeds its bound", ErrMySQLReplicationEvidenceInvalid)
	}
	facts := &MySQLReplicationFacts{
		SchemaVersion: MySQLReplicationSchemaV1, Resource: resource, ObservedAt: observedAt,
		SourceHost: sourceHost, ChannelName: fields["Channel_Name"],
		IORunning: ioRunning, SQLRunning: sqlRunning,
		RelayLogFile:     fields["Relay_Log_File"],
		AutoPosition:     replicationBool(fields["Auto_Position"]),
		RetrievedGTIDSet: fields["Retrieved_Gtid_Set"], ExecutedGTIDSet: fields["Executed_Gtid_Set"],
		LastIOErrno: fields["Last_IO_Errno"], LastSQLErrno: fields["Last_SQL_Errno"],
	}
	if lagRaw != "NULL" {
		lag, err := strconv.ParseInt(lagRaw, 10, 64)
		if err != nil || lag < 0 {
			return nil, fmt.Errorf("%w: lag must be a non-negative integer or NULL", ErrMySQLReplicationEvidenceInvalid)
		}
		facts.LagSeconds = &lag
	}
	if len(facts.RetrievedGTIDSet) > maxReplicationGTIDSize || len(facts.ExecutedGTIDSet) > maxReplicationGTIDSize {
		return nil, fmt.Errorf("%w: GTID set exceeds the evidence bound", ErrMySQLReplicationEvidenceInvalid)
	}
	if err := setReplicationUint(fields["Relay_Log_Pos"], &facts.RelayLogPosition); err != nil {
		return nil, err
	}
	if err := setReplicationUint(fields["Relay_Log_Space"], &facts.RelayLogSpaceBytes); err != nil {
		return nil, err
	}
	return facts, nil
}

func replicationBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func setReplicationUint(raw string, target **uint64) error {
	if raw == "" {
		return nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: relay position/space must be an unsigned integer", ErrMySQLReplicationEvidenceInvalid)
	}
	*target = &value
	return nil
}
