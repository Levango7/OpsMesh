package aiops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

const leveeProposalPath = "/api/v1/ai-change/proposals"

// LEVEEClient submits an already-persisted outbox item to LEVEE. It never
// interprets acceptance as approval or execution success.
type LEVEEClient struct {
	endpoint string
	token    string
	http     *http.Client
}

// LeveeProposalAcceptance is the subset of ai-change/v1 ProposalAcceptance the
// outbox records. Unknown fields are tolerated (the server may add lifecycle
// detail), but identity and digest are verified before the delivery is marked
// accepted.
type LeveeProposalAcceptance struct {
	SchemaVersion  string `json:"schema_version"`
	ProposalID     string `json:"proposal_id"`
	Revision       int    `json:"revision"`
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
// contract/authentication failures (terminal). Retrying a 4xx forever turns a
// misconfiguration into an unbounded queue, while treating a 5xx as terminal
// loses a proposal during a LEVEE rollout.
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
		// Refusing redirects also keeps the outbox from treating a proxy/login
		// page as LEVEE.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Configured reports whether both the endpoint and the service token are set.
// The dispatcher must not drain the queue without them: a missing token is an
// operator rollout step, not a permanent delivery failure that should
// dead-letter every queued proposal.
func (c *LEVEEClient) Configured() bool {
	return c != nil && c.endpoint != "" && c.token != ""
}

// Submit posts one persisted delivery and returns LEVEE's acceptance. The
// caller must only mark the outbox accepted after this returns nil.
func (c *LEVEEClient) Submit(ctx context.Context, d *model.ProposalDelivery) (*LeveeProposalAcceptance, error) {
	if d == nil {
		return nil, &LEVEEDeliveryError{Message: "nil proposal delivery", Retryable: false}
	}
	if c == nil || c.endpoint == "" {
		return nil, &LEVEEDeliveryError{Message: "LEVEE endpoint is not configured", Retryable: false}
	}
	if c.token == "" {
		return nil, &LEVEEDeliveryError{Message: "LEVEE service token is not configured; delivery remains queued", Retryable: true}
	}
	if len(d.Payload) > 1<<20 {
		return nil, &LEVEEDeliveryError{Message: "proposal payload exceeds LEVEE 1 MiB limit", Retryable: false}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader([]byte(d.Payload)))
	if err != nil {
		return nil, &LEVEEDeliveryError{Message: err.Error(), Retryable: false}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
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
	if acceptance.ProposalID != d.ProposalID || acceptance.Revision != d.Revision || acceptance.TenantID != d.TenantID {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Retryable: false,
			Message: "acceptance identity does not match the submitted proposal revision"}
	}
	if acceptance.ProposalDigest.Alg != "sha256" || acceptance.ProposalDigest.Value != d.ProposalDigest {
		return nil, &LEVEEDeliveryError{StatusCode: resp.StatusCode, Retryable: false,
			Message: "acceptance digest does not match the submitted proposal"}
	}
	return &acceptance, nil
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
