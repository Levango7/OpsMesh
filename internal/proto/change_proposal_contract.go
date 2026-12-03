package proto

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gowebpki/jcs"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const changeProposalSchemaURL = "https://github.com/Levango7/Levee/contracts/ai-change/v1/change-proposal.schema.json"

var (
	ErrInvalidProposal  = errors.New("invalid ai-change/v1 proposal")
	ErrProposalSemantic = errors.New("proposal semantic validation failed")
	ErrProposalExpired  = errors.New("proposal expired")
	ErrEvidenceExpired  = errors.New("proposal evidence expired")
	ErrProposalSecret   = errors.New("proposal contains credential material")
)

//go:embed contracts/ai-change/v1/change-proposal.schema.json
var changeProposalSchemaJSON []byte

var (
	proposalSchemaOnce sync.Once
	proposalSchema     *jsonschema.Schema
	proposalSchemaErr  error
)

func compiledChangeProposalSchema() (*jsonschema.Schema, error) {
	proposalSchemaOnce.Do(func() {
		compiler := jsonschema.NewCompiler()
		compiler.AssertFormat()
		for resourceURL, raw := range map[string][]byte{changeProposalSchemaURL: changeProposalSchemaJSON, commonSchemaURL: commonSchemaJSON} {
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
			if err != nil {
				proposalSchemaErr = err
				return
			}
			if err := compiler.AddResource(resourceURL, doc); err != nil {
				proposalSchemaErr = err
				return
			}
		}
		proposalSchema, proposalSchemaErr = compiler.Compile(changeProposalSchemaURL)
	})
	return proposalSchema, proposalSchemaErr
}

func (p *ChangeProposal) CanonicalJSON() ([]byte, error) {
	if p == nil {
		return nil, fmt.Errorf("%w: nil proposal", ErrInvalidProposal)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return jcs.Transform(raw)
}

func ComputeProposalDigest(raw []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return "", err
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	canonical, err := jcs.Transform(plain)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func (p *ChangeProposal) Digest() (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return ComputeProposalDigest(raw)
}

func (p *ChangeProposal) validateSemantic(now time.Time) error {
	if !p.ExpiresAt.After(p.Source.CreatedAt) {
		return fmt.Errorf("%w: expires_at must follow source.created_at", ErrProposalSemantic)
	}
	if !p.ExpiresAt.After(now) {
		return ErrProposalExpired
	}
	if p.Revision > 1 && p.PreviousProposalID == "" {
		return fmt.Errorf("%w: revision>1 requires previous_proposal_id", ErrProposalSemantic)
	}
	seenTargets := make(map[string]struct{}, len(p.TargetScope.Targets))
	for _, target := range p.TargetScope.Targets {
		if _, exists := seenTargets[target.TargetID]; exists {
			return fmt.Errorf("%w: duplicate target_id", ErrProposalSemantic)
		}
		seenTargets[target.TargetID] = struct{}{}
		if target.Environment != p.TargetScope.Environment {
			return fmt.Errorf("%w: target environment differs from target_scope", ErrProposalSemantic)
		}
	}
	for _, evidence := range p.Evidence {
		if evidence.ObservedAt.After(p.ExpiresAt) {
			return fmt.Errorf("%w: evidence observed_at follows proposal expiry", ErrProposalSemantic)
		}
		if evidence.ExpiresAt.Before(evidence.ObservedAt) {
			return fmt.Errorf("%w: evidence expires before observation", ErrProposalSemantic)
		}
		if !evidence.ExpiresAt.After(now) {
			return ErrEvidenceExpired
		}
	}
	return nil
}

func sensitiveProposalKey(key string) bool {
	normalized := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(key))
	switch normalized {
	case "password", "passwd", "token", "secret", "apikey", "privatekey", "accesskey", "secretkey", "connectionstring", "dsn", "credential", "credentials", "authorization":
		return true
	}
	for _, needle := range []string{"password", "passwd", "secret", "token", "apikey", "privatekey", "accesskey", "credential"} {
		if strings.Contains(normalized, needle) {
			return true
		}
	}
	return false
}

func containsCredentialURL(text string) bool {
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'`", r)
	})
	for _, token := range tokens {
		token = strings.Trim(token, "\"'`;,()[]{}")
		if !strings.Contains(token, "://") {
			continue
		}
		parsed, err := url.Parse(token)
		if err == nil && parsed.User != nil {
			if _, hasPassword := parsed.User.Password(); hasPassword {
				return true
			}
		}
	}
	return false
}

func containsCredentialMaterial(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"password=", "passwd=", "pwd=", "api_key=", "apikey=", "secret=", "token=",
		"--password", "--passwd", "--token", "--api-key", "--apikey", "--secret",
		"authorization:",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if strings.Contains(lower, "mysql") || strings.Contains(lower, "mariadb") {
		for _, token := range strings.Fields(text) {
			if strings.HasPrefix(token, "-p") && len(token) > 2 && !strings.HasPrefix(token, "-port") {
				return true
			}
		}
	}
	for _, token := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'`;,()[]{}", r)
	}) {
		if strings.HasPrefix(token, "AKIA") && len(token) >= 20 {
			return true
		}
		if strings.HasPrefix(token, "eyJ") && len(token) >= 40 {
			return true
		}
	}
	return false
}

func rejectProposalSecretValues(value interface{}) error {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, child := range typed {
			if sensitiveProposalKey(key) && child != nil && fmt.Sprint(child) != "" {
				return ErrProposalSecret
			}
			if err := rejectProposalSecretValues(child); err != nil {
				return err
			}
		}
	case []interface{}:
		for _, child := range typed {
			if err := rejectProposalSecretValues(child); err != nil {
				return err
			}
		}
	case string:
		if strings.Contains(typed, "-----BEGIN") && strings.Contains(typed, "PRIVATE KEY-----") {
			return ErrProposalSecret
		}
		if containsCredentialURL(typed) || containsCredentialMaterial(typed) {
			return ErrProposalSecret
		}
	}
	return nil
}

func (p *ChangeProposal) Validate(now time.Time) error {
	raw, err := p.CanonicalJSON()
	if err != nil {
		return err
	}
	_, err = ParseChangeProposal(raw, now)
	return err
}

func ParseChangeProposal(raw []byte, now time.Time) (*ChangeProposal, error) {
	if err := validateJSONShape(raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProposal, err)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid JSON", ErrInvalidProposal)
	}
	schema, err := compiledChangeProposalSchema()
	if err != nil {
		return nil, fmt.Errorf("compile embedded proposal schema: %w", err)
	}
	if err := schema.Validate(instance); err != nil {
		return nil, fmt.Errorf("%w: schema validation failed", ErrInvalidProposal)
	}
	if err := rejectProposalSecretValues(instance); err != nil {
		return nil, err
	}
	var proposal ChangeProposal
	if err := decodeStrict(raw, &proposal); err != nil {
		return nil, fmt.Errorf("%w: unknown or invalid field", ErrInvalidProposal)
	}
	if err := proposal.validateSemantic(now); err != nil {
		return nil, err
	}
	return &proposal, nil
}

func ParseChangeProposalForLEVEE(raw []byte, now time.Time) (*ChangeProposal, error) {
	proposal, err := ParseChangeProposal(raw, now)
	if err != nil {
		return nil, err
	}
	if proposal.RoutingContext.Route != ProposalRouteLEVEE {
		return nil, fmt.Errorf("%w: LEVEE only accepts route=levee", ErrProposalSemantic)
	}
	return proposal, nil
}
