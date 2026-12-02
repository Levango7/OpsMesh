package proto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

var proposalFixtureTime = time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)

func officialProposalJSON(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("contracts/ai-change/v1/examples/change-proposal.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func officialProposal(t *testing.T) *ChangeProposal {
	t.Helper()
	proposal, err := ParseChangeProposalForLEVEE(officialProposalJSON(t), proposalFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	return proposal
}

func proposalMutation(t *testing.T, mutate func(map[string]interface{})) []byte {
	t.Helper()
	var value map[string]interface{}
	if err := json.Unmarshal(officialProposalJSON(t), &value); err != nil {
		t.Fatal(err)
	}
	mutate(value)
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOfficialProposalIsValidAndHasStableDigest(t *testing.T) {
	proposal := officialProposal(t)
	if proposal.RoutingContext.Route != ProposalRouteLEVEE || proposal.RoutingContext.RiskFloor != "high" {
		t.Fatalf("unexpected routing: %+v", proposal.RoutingContext)
	}
	if proposal.Inference.ModelConfidence == nil {
		t.Fatal("official model confidence was lost")
	}
	digest, err := proposal.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if digest != "a8c4f6db5dd3fc42b75ac8919553945d28e3397e1b8bae6e2b306432e03ce22e" {
		t.Fatalf("official proposal_digest=%s", digest)
	}
}

func TestVendoredProposalFilesMatchUpstreamPin(t *testing.T) {
	pins := map[string]struct {
		raw []byte
		sha string
	}{
		"schema":  {changeProposalSchemaJSON, "5d77f4b05d2aa25a2ec4af8e864361c950d80884f86f7d6954552a012ae8f219"},
		"example": {officialProposalJSON(t), "2b6eb175856c7ff57be0d90a05c00c6892fc0c7b71a1e8b85d7fcd33c0d41769"},
	}
	for name, pin := range pins {
		sum := sha256.Sum256(pin.raw)
		if got := hex.EncodeToString(sum[:]); got != pin.sha {
			t.Errorf("%s drift: got %s want %s", name, got, pin.sha)
		}
	}
}

func TestProposalDigestUsesJCSNumbersAndKeyOrder(t *testing.T) {
	raw := bytes.Replace(officialProposalJSON(t), []byte(`"model_confidence": 0.72`), []byte(`"model_confidence": 0.720`), 1)
	if bytes.Equal(raw, officialProposalJSON(t)) {
		t.Fatal("numeric mutation did not change fixture bytes")
	}
	first, err := ParseChangeProposal(raw, proposalFixtureTime)
	if err != nil {
		t.Fatal(err)
	}
	second := officialProposal(t)
	firstDigest, err := first.Digest()
	if err != nil {
		t.Fatal(err)
	}
	secondDigest, err := second.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if firstDigest != secondDigest {
		t.Fatalf("JCS-equivalent inputs differ: %s != %s", firstDigest, secondDigest)
	}
}

func TestProposalRejectsRevisionTargetAndRouteViolations(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]interface{})
	}{
		{"missing previous revision", func(value map[string]interface{}) { value["revision"] = 2 }},
		{"duplicate target", func(value map[string]interface{}) {
			scope := value["target_scope"].(map[string]interface{})
			target := scope["targets"].([]interface{})[0]
			scope["targets"] = append(scope["targets"].([]interface{}), target)
		}},
		{"environment mismatch", func(value map[string]interface{}) {
			scope := value["target_scope"].(map[string]interface{})
			target := scope["targets"].([]interface{})[0].(map[string]interface{})
			target["environment"] = "dev"
		}},
		{"local route to LEVEE", func(value map[string]interface{}) {
			value["routing_context"].(map[string]interface{})["route"] = ProposalRouteOpsMeshLocal
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseChangeProposalForLEVEE(proposalMutation(t, tc.mutate), proposalFixtureTime)
			if !errors.Is(err, ErrProposalSemantic) {
				t.Fatalf("expected semantic error, got %v", err)
			}
		})
	}
}

func TestProposalAndEvidenceExpiryAreDistinct(t *testing.T) {
	_, err := ParseChangeProposal(officialProposalJSON(t), time.Date(2026, 11, 30, 9, 0, 1, 0, time.UTC))
	if !errors.Is(err, ErrProposalExpired) {
		t.Fatalf("expected proposal expiry, got %v", err)
	}
	_, err = ParseChangeProposal(officialProposalJSON(t), time.Date(2026, 11, 30, 8, 30, 0, 0, time.UTC))
	if !errors.Is(err, ErrEvidenceExpired) {
		t.Fatalf("expected evidence expiry, got %v", err)
	}
}

func TestProposalRejectsUnknownDuplicateAndCredentialMaterial(t *testing.T) {
	unknown := proposalMutation(t, func(value map[string]interface{}) {
		value["inference"].(map[string]interface{})["unexpected"] = true
	})
	if _, err := ParseChangeProposal(unknown, proposalFixtureTime); !errors.Is(err, ErrInvalidProposal) {
		t.Fatalf("expected invalid proposal, got %v", err)
	}
	duplicate := bytes.Replace(officialProposalJSON(t), []byte(`"revision": 1,`), []byte(`"revision": 1, "revision": 2,`), 1)
	if _, err := ParseChangeProposal(duplicate, proposalFixtureTime); !errors.Is(err, ErrInvalidProposal) {
		t.Fatalf("expected duplicate key rejection, got %v", err)
	}
	withDSN := proposalMutation(t, func(value map[string]interface{}) {
		value["proposed_change"].(map[string]interface{})["workflow_draft"] = "mysql://replica:secret-password@db03.prod.internal:3306/orders"
	})
	if _, err := ParseChangeProposal(withDSN, proposalFixtureTime); !errors.Is(err, ErrProposalSecret) {
		t.Fatalf("expected DSN credential rejection, got %v", err)
	}
	credentialDrafts := map[string]string{
		"jdbc DSN":            "jdbc:postgresql://replica:secret-password@db03.prod.internal:5432/orders",
		"mysql password flag": "mysql -h db03 -u root -pS3cretValue -e 'SHOW SLAVE STATUS'",
		"bearer token":        "curl -H 'Authorization: Bearer abcdef0123456789' https://opsmesh.internal/api",
		"password assignment": "DB_PASSWORD=S3cretValue",
		"cloud access key":    "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE",
	}
	for name, draft := range credentialDrafts {
		t.Run(name, func(t *testing.T) {
			raw := proposalMutation(t, func(value map[string]interface{}) {
				value["proposed_change"].(map[string]interface{})["workflow_draft"] = draft
			})
			if _, err := ParseChangeProposal(raw, proposalFixtureTime); !errors.Is(err, ErrProposalSecret) {
				t.Fatalf("expected credential material rejection, got %v", err)
			}
		})
	}
	withPlaceholder := proposalMutation(t, func(value map[string]interface{}) {
		value["proposed_change"].(map[string]interface{})["workflow_draft"] = "mysql -h db03 -u app -p$MYSQL_PASSWORD -e 'SHOW SLAVE STATUS'"
	})
	if _, err := ParseChangeProposal(withPlaceholder, proposalFixtureTime); err != nil {
		t.Fatalf("credential reference should remain valid: %v", err)
	}
	withPrivateKey := proposalMutation(t, func(value map[string]interface{}) {
		value["proposed_change"].(map[string]interface{})["rollback_draft"] = "-----BEGIN PRIVATE KEY-----\nnot-a-real-key\n-----END PRIVATE KEY-----"
	})
	if _, err := ParseChangeProposal(withPrivateKey, proposalFixtureTime); !errors.Is(err, ErrProposalSecret) {
		t.Fatalf("expected private key rejection, got %v", err)
	}
}
