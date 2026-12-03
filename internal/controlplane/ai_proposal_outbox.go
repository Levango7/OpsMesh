package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

const (
	proposalOutboxLease      = 2 * time.Minute
	proposalOutboxBatch      = 20
	proposalOutboxMaxBackoff = 10 * time.Minute
)

// startProposalOutboxLoop drains persisted high-risk proposals to LEVEE.
// Multiple control-plane replicas may run this loop: the store's lease +
// fencing epoch ensures only one may claim an item, and a stale worker's
// completion is rejected rather than overwriting a newer attempt.
func (s *Server) startProposalOutboxLoop(ctx context.Context) {
	if s.proposalOutbox == nil {
		return
	}
	if s.leveeClient == nil || !s.leveeClient.Configured() {
		logx.Warn(ctx, "AI 高危提案 outbox 已持久化，但 LEVEE 端点或服务令牌未配置；提案会保持 pending，不会丢",
			"hint", "设置 OPSMESH_AIOPS_LEVEE_ENDPOINT 与 OPSMESH_AIOPS_LEVEE_API_TOKEN 后重启即可续投")
		return
	}
	interval := s.leveeOutboxInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		s.drainProposalOutbox(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) drainProposalOutbox(ctx context.Context) {
	owner := s.haInstanceID() + "-proposal-outbox"
	for i := 0; i < proposalOutboxBatch; i++ {
		if ctx.Err() != nil {
			return
		}
		now := time.Now().UTC()
		d, err := s.proposalOutbox.ClaimProposalDelivery(ctx, owner, now, now.Add(proposalOutboxLease))
		if err != nil {
			logx.Error(ctx, "claim AI proposal delivery failed", err)
			return
		}
		if d == nil {
			return
		}
		acceptance, submitErr := s.leveeClient.Submit(ctx, d)
		if submitErr == nil {
			raw, merr := json.Marshal(acceptance)
			if merr != nil {
				submitErr = fmt.Errorf("encode acceptance: %w", merr)
			} else {
				done, derr := s.proposalOutbox.CompleteProposalDelivery(ctx, d.ID, owner, d.FencingEpoch,
					string(raw), acceptance.State, acceptance.ChangeID, acceptance.PlanHash, time.Now().UTC())
				if derr != nil {
					logx.Error(ctx, "persist AI proposal acceptance failed", derr, "delivery_id", d.ID)
					return
				}
				if !done {
					logx.Warn(ctx, "AI proposal delivery lease was superseded; result not recorded",
						"delivery_id", d.ID, "epoch", d.FencingEpoch)
				}
				continue
			}
		}
		if ctx.Err() != nil {
			// Shutdown is not a delivery failure. Leave the lease to expire so
			// the next process can reclaim the same payload and fencing epoch.
			return
		}
		s.failProposalDelivery(ctx, d, owner, submitErr)
	}
}

func (s *Server) failProposalDelivery(ctx context.Context, d *model.ProposalDelivery, owner string, err error) {
	retryable := true
	var retryAfter time.Duration
	var deliveryErr *aiops.LEVEEDeliveryError
	if errors.As(err, &deliveryErr) {
		retryable = deliveryErr.Retryable
		retryAfter = deliveryErr.RetryAfter
	}
	maxAttempts := s.leveeMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	now := time.Now().UTC()
	next := time.Time{}
	if retryable && d.Attempts < maxAttempts {
		next = now.Add(proposalOutboxBackoff(d.Attempts))
		if retryAfter > 0 && retryAfter > next.Sub(now) {
			next = now.Add(retryAfter)
		}
	}
	message := err.Error()
	if len(message) > 2000 {
		message = message[:2000]
	}
	done, ferr := s.proposalOutbox.FailProposalDelivery(ctx, d.ID, owner, d.FencingEpoch, message, next, now)
	if ferr != nil {
		logx.Error(ctx, "persist AI proposal delivery failure failed", ferr, "delivery_id", d.ID)
		return
	}
	if !done {
		logx.Warn(ctx, "AI proposal delivery lease was superseded; failure not recorded",
			"delivery_id", d.ID, "epoch", d.FencingEpoch)
		return
	}
	if next.IsZero() {
		logx.Error(ctx, "AI proposal delivery moved to dead letter", err, "delivery_id", d.ID, "attempts", d.Attempts)
		return
	}
	logx.Warn(ctx, "AI proposal delivery failed; retry scheduled",
		"delivery_id", d.ID, "attempts", d.Attempts, "next_attempt", next, "err", message)
}

func proposalOutboxBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := 5 * time.Second
	for i := 1; i < attempt && d < proposalOutboxMaxBackoff; i++ {
		d *= 2
	}
	if d > proposalOutboxMaxBackoff {
		d = proposalOutboxMaxBackoff
	}
	return d
}
