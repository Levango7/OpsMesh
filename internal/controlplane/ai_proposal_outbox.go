package controlplane

import (
	"context"
	"errors"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/store/model"
)

const (
	proposalOutboxLease      = 2 * time.Minute
	proposalOutboxBatch      = 20
	proposalOutboxMaxBackoff = 10 * time.Minute
	// proposalOutboxRetention bounds how long terminal (delivered/failed)
	// outbox records are kept before cleanup. Terminal records are delivery
	// facts; once the window passes they are pruned so the outbox does not
	// grow without bound.
	proposalOutboxRetention = 7 * 24 * time.Hour
)

// startProposalOutboxLoop drains persisted high-risk proposals to LEVEE. The
// outbox store owns the lease + fencing epoch; multiple control-plane replicas
// may run this loop safely.
func (s *Server) startProposalOutboxLoop(ctx context.Context) {
	if s.proposalOutbox == nil {
		return
	}
	if s.cfg != nil && s.cfg.MultiSchema {
		logx.Warn(ctx, "AI 高危提案 outbox 派发在 multi-schema 模式未启用：当前 LEVEE 客户端只有一个租户绑定令牌，跨租户领取会把其他租户记录打成失败",
			"hint", "需要按租户配置各自的 service:opsmesh 令牌后再开启；记录保持 pending，不会丢")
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
		record, err := s.proposalOutbox.ClaimNextAIChange(ctx, owner, now, now.Add(proposalOutboxLease))
		if errors.Is(err, model.ErrAIChangeLeaseConflict) {
			continue
		}
		if err != nil {
			logx.Error(ctx, "claim AI proposal outbox record failed", err)
			return
		}
		if record == nil {
			return
		}
		acceptance, submitErr := s.leveeClient.Submit(ctx, record)
		if submitErr == nil {
			outcome := model.AIChangeOutcome{Status: model.AIChangeStatusDelivered}
			done, derr := s.proposalOutbox.CompleteAIChangeAttempt(ctx, record.TenantID, record.Kind,
				record.IdempotencyKey, owner, record.LeaseEpoch, outcome)
			if derr != nil {
				logx.Error(ctx, "persist AI proposal delivery acceptance failed", derr,
					"key", record.IdempotencyKey)
				return
			}
			logx.Info(ctx, "AI proposal delivered to LEVEE",
				"key", record.IdempotencyKey, "levEE_state", acceptance.State,
				"change_id", acceptance.ChangeID, "approval_state", acceptance.ApprovalState,
				"epoch", done.LeaseEpoch)
			s.cleanupTerminalAIChange(ctx, record.TenantID)
			continue
		}
		if ctx.Err() != nil {
			// Shutdown is not a delivery failure. The lease expires and the next
			// process reclaims the same payload.
			return
		}
		s.completeProposalFailure(ctx, record, owner, submitErr)
	}
}

func (s *Server) completeProposalFailure(ctx context.Context, record *model.AIChangeOutboxRecord, owner string, submitErr error) {
	retryable := true
	var retryAfter time.Duration
	var deliveryErr *aiops.LEVEEDeliveryError
	if errors.As(submitErr, &deliveryErr) {
		retryable = deliveryErr.Retryable
		retryAfter = deliveryErr.RetryAfter
	}
	maxAttempts := s.leveeMaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 8
	}
	now := time.Now().UTC()
	outcome := model.AIChangeOutcome{
		Status:    model.AIChangeStatusFailed,
		LastError: truncateOutboxError(submitErr.Error()),
	}
	next := time.Time{}
	if retryable && record.AttemptCount+1 < maxAttempts {
		next = now.Add(proposalOutboxBackoff(record.AttemptCount + 1))
		if retryAfter > 0 && retryAfter > next.Sub(now) {
			next = now.Add(retryAfter)
		}
		outcome.Status = model.AIChangeStatusRetry
		outcome.NextAttemptAt = next
	}
	if _, err := s.proposalOutbox.CompleteAIChangeAttempt(ctx, record.TenantID, record.Kind,
		record.IdempotencyKey, owner, record.LeaseEpoch, outcome); err != nil {
		if errors.Is(err, model.ErrAIChangeLeaseConflict) {
			logx.Warn(ctx, "AI proposal outbox lease was superseded; failure not recorded",
				"key", record.IdempotencyKey, "epoch", record.LeaseEpoch)
			return
		}
		logx.Error(ctx, "persist AI proposal delivery failure failed", err, "key", record.IdempotencyKey)
		return
	}
	if outcome.Status == model.AIChangeStatusFailed {
		logx.Error(ctx, "AI proposal delivery moved to failed", submitErr,
			"key", record.IdempotencyKey, "attempts", record.AttemptCount+1)
		s.cleanupTerminalAIChange(ctx, record.TenantID)
		return
	}
	logx.Warn(ctx, "AI proposal delivery failed; retry scheduled",
		"key", record.IdempotencyKey, "attempts", record.AttemptCount+1, "next_attempt", next,
		"err", outcome.LastError)
}

// cleanupTerminalAIChange prunes a tenant's terminal (delivered/failed)
// outbox records older than the retention window. It is a bounded best-effort
// maintenance call: a cleanup failure is logged and never fails delivery.
func (s *Server) cleanupTerminalAIChange(ctx context.Context, tenantID string) {
	if s.proposalOutbox == nil {
		return
	}
	cutoff := time.Now().UTC().Add(-proposalOutboxRetention)
	if _, err := s.proposalOutbox.DeleteTerminalAIChangeBefore(ctx, tenantID, cutoff); err != nil {
		logx.Warn(ctx, "AI proposal outbox terminal cleanup failed", err, "tenant", tenantID)
	}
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

func truncateOutboxError(message string) string {
	const max = 2000
	if len(message) > max {
		return message[:max]
	}
	if message == "" {
		return "proposal delivery failed without an error message"
	}
	return message
}
