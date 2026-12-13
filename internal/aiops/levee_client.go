package aiops

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

const leveeProposalPath = "/api/v1/ai-change/proposals"

// LEVEEClient submits an already-persisted outbox item to LEVEE. It never
// interprets acceptance as approval or execution success.
type LEVEEClient struct {
	endpoint string
	token    string
	http     *http.Client
	// mtls is true when a client certificate/key is configured. It lets
	// Configured() accept a deployment with no bearer token: the certificate
	// is the service identity.
	mtls bool
}

// LeveeProposalAcceptance is the subset of ai-change/v1 ProposalAcceptance the
// worker records. Unknown fields are tolerated, but identity and digest are
// verified before the delivery is marked accepted.
type LeveeProposalAcceptance struct {
	SchemaVersion  string `json:"schema_version"`
	ProposalID     string `json:"proposal_id"`
	Revision       int64  `json:"revision"`
	TenantID       string `json:"tenant_id"`
	ProposalDigest struct {
		Alg   string `json:"alg"`
		Value string `json:"value"`
	} `json:"proposal_digest"`
	State         string `json:"state"`
	ChangeID      string `json:"change_id,omitempty"`
	PlanHash      string `json:"plan_hash,omitempty"`
	ApprovalState string `json:"approval_state"`
	ReceivedAt    string `json:"received_at"`
}

// LEVEEDeliveryError separates transport/server failures (retryable) from
// contract/authentication failures (terminal).
type LEVEEDeliveryError struct {
	StatusCode int
	Retryable  bool
	RetryAfter time.Duration
	Message    string
}

func (e *LEVEEDeliveryError) Error() string {
	if e.StatusCode > 0 {
		return fmt.Sprintf("levee proposal submit: HTTP %d: %s", e.StatusCode, e.Message)
	}
	return "levee proposal submit: " + e.Message
}

func NewLEVEEClient(endpoint, token string, timeout time.Duration) *LEVEEClient {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint != "" && !strings.HasSuffix(endpoint, leveeProposalPath) {
		endpoint += leveeProposalPath
	}
	return &LEVEEClient{endpoint: endpoint, token: token, http: &http.Client{
		Timeout: timeout,
		// The bearer credential must never be replayed to a redirect target.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// NewLEVEEClientWithTLS builds a LEVEE proposal client that can authenticate
// with a client certificate instead of (or in addition to) a bearer token.
// The certificate is the production service identity; the token remains the
// laboratory alternative. certFile/keyFile must be supplied together. caFile
// optionally overrides the roots used to verify LEVEE's server certificate.
func NewLEVEEClientWithTLS(endpoint, token string, timeout time.Duration, certFile, keyFile, caFile string) (*LEVEEClient, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	certFile = strings.TrimSpace(certFile)
	keyFile = strings.TrimSpace(keyFile)
	caFile = strings.TrimSpace(caFile)
	if (certFile == "") != (keyFile == "") {
		return nil, fmt.Errorf("levee mTLS: certificate and key must both be supplied")
	}
	usesTLS := certFile != "" || caFile != ""
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint != "" && !strings.HasSuffix(endpoint, leveeProposalPath) {
		endpoint += leveeProposalPath
	}
	if usesTLS && endpoint != "" && !strings.HasPrefix(strings.ToLower(endpoint), "https://") {
		return nil, fmt.Errorf("levee mTLS: TLS credentials require an https:// endpoint")
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	mtls := false
	if certFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("levee mTLS: load client key pair: %w", err)
		}
		leaf, perr := x509.ParseCertificate(cert.Certificate[0])
		if perr != nil {
			return nil, fmt.Errorf("levee mTLS: parse client certificate: %w", perr)
		}
		cert.Leaf = leaf
		now := time.Now().UTC()
		if !leaf.NotAfter.After(now) {
			return nil, fmt.Errorf("levee mTLS: client certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
		}
		if leaf.NotAfter.Before(now.Add(30 * 24 * time.Hour)) {
			logx.Warn(context.Background(), "aiops: LEVEE client certificate expires within 30 days",
				"not_after", leaf.NotAfter.UTC().Format(time.RFC3339),
				"days_left", int(leaf.NotAfter.Sub(now).Hours()/24))
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		mtls = true
	}
	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("levee mTLS: read CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("levee mTLS: CA file %q contains no certificates", caFile)
		}
		tlsCfg.RootCAs = pool
	}
	httpClient := &http.Client{
		Timeout: timeout,
		// Neither a bearer credential nor a client certificate may be replayed
		// to a redirect target.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if usesTLS {
		httpClient.Transport = &http.Transport{TLSClientConfig: tlsCfg}
	}
	return &LEVEEClient{endpoint: endpoint, token: token, http: httpClient, mtls: mtls}, nil
}

// Configured reports whether an endpoint and a service identity (bearer token
// or client certificate) are present. The dispatcher must not drain without
// them: a missing credential is a rollout step, not a permanent failure.
func (c *LEVEEClient) Configured() bool {
	return c != nil && c.endpoint != "" && (c.token != "" || c.mtls)
}

// Submit posts one persisted outbox record and returns LEVEE's acceptance. The
// caller must only complete the attempt after this returns nil.
func (c *LEVEEClient) Submit(ctx context.Context, d *model.AIChangeOutboxRecord) (*LeveeProposalAcceptance, error) {
	if d == nil {
		return nil, &LEVEEDeliveryError{Message: "nil outbox record", Retryable: false}
	}
	if c == nil || c.endpoint == "" {
		return nil, &LEVEEDeliveryError{Message: "LEVEE endpoint is not configured", Retryable: false}
	}
	if c.token == "" && !c.mtls {
		return nil, &LEVEEDeliveryError{Message: "LEVEE service credential is not configured (neither a bearer token nor a client certificate); delivery remains queued", Retryable: true}
	}
	if len(d.Payload) == 0 || len(d.Payload) > 1<<20 {
		return nil, &LEVEEDeliveryError{Message: "proposal payload is outside LEVEE's 1 MiB bound", Retryable: false}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(d.Payload))
	if err != nil {
		return nil, &LEVEEDeliveryError{Message: err.Error(), Retryable: false}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-Tenant-ID", d.TenantID)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &LEVEEDeliveryError{Message: err.Error(), Retryable: true}
	}
	defer func() { _ = resp.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if readErr != nil {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Message: "read response: " + readErr.Error(), Retryable: true}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		lerr := &LEVEEDeliveryError{
			StatusCode: resp.StatusCode,
			Message:    truncateDeliveryMessage(strings.TrimSpace(string(body))),
			Retryable:  retryableDeliveryStatus(resp.StatusCode),
		}
		if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
			if secs, perr := strconv.Atoi(ra); perr == nil && secs > 0 {
				lerr.RetryAfter = time.Duration(secs) * time.Second
			}
		}
		return nil, lerr
	}
	var acceptance LeveeProposalAcceptance
	if err := json.Unmarshal(body, &acceptance); err != nil {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Message: "invalid acceptance JSON: " + err.Error(), Retryable: false}
	}
	if acceptance.ProposalID != proposalIDFromPayload(d.Payload) || acceptance.Revision != d.Revision || acceptance.TenantID != d.TenantID {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Retryable: false,
			Message: "acceptance identity does not match the submitted proposal revision"}
	}
	if acceptance.ProposalDigest.Alg != "sha256" || acceptance.ProposalDigest.Value != d.ContentDigest {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Retryable: false,
			Message: "acceptance digest does not match the submitted proposal"}
	}
	return &acceptance, nil
}

func proposalIDFromPayload(raw []byte) string {
	var envelope struct {
		ProposalID string `json:"proposal_id"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ""
	}
	return envelope.ProposalID
}

func retryableDeliveryStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= 500
}

func truncateDeliveryMessage(s string) string {
	const max = 1000
	if len(s) > max {
		return s[:max]
	}
	if s == "" {
		return "empty error response"
	}
	return s
}
