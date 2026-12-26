package proto

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// RecommendationAssessment 是人对 AI 建议（ChangeProposal）的最终评估。
// 裁决口径（2026-12-25，OPS-ASSESS-P1-01 四问全选 A）：
//   - append-only：一次评估一条记录，改主意通过 SupersedesID 追加新记录，不原地改写；
//   - Disposition 词表沿用 internal/aiops/p1_eval.go 的 P1Disposition（adopted/edited/rejected）；
//   - 与 AlertResolution 物理分离：rejected 的提案永远不会有 Resolution；
//   - 模型只能读，不可写最终评估；本记录不参与 learning_eligible 推导（该不变量只由经校验的 Resolution 给出）。
const (
	RecommendationAssessmentSchemaVersionV1 = "ai-change/v1"

	DispositionAdopted  = "adopted"
	DispositionEdited   = "edited"
	DispositionRejected = "rejected"
)

var ErrAssessmentConflict = errors.New("recommendation assessment conflict")

// RecommendationAssessment 是评估记录的唯一正本；payload 列保存其 JSON 以保证可重放。
type RecommendationAssessment struct {
	SchemaVersion    string    `json:"schema_version"`
	AssessmentID     string    `json:"assessment_id"`
	TenantID         string    `json:"tenant_id"`
	AlertID          string    `json:"alert_id"`
	ProposalID       string    `json:"proposal_id"`
	Disposition      string    `json:"disposition"`
	Reason           string    `json:"reason"`
	EditSummary      string    `json:"edit_summary,omitempty"`
	ModelVersion     string    `json:"model_version,omitempty"`
	Provider         string    `json:"provider,omitempty"`
	ConfidenceSource string    `json:"confidence_source,omitempty"`
	EvidenceRefs     []string  `json:"evidence_refs,omitempty"`
	AssessedBy       string    `json:"assessed_by"`
	SupersedesID     string    `json:"supersedes_id,omitempty"`
	IdempotencyKey   string    `json:"idempotency_key"`
	CreatedAt        time.Time `json:"created_at,omitempty"`
}

// ValidateForWrite 校验评估记录的写入不变量。服务端不修补非法字段，直接拒绝。
func (a *RecommendationAssessment) ValidateForWrite() error {
	if a == nil {
		return fmt.Errorf("assessment is required")
	}
	if a.SchemaVersion != "" && a.SchemaVersion != RecommendationAssessmentSchemaVersionV1 {
		return fmt.Errorf("unsupported schema_version: %s", a.SchemaVersion)
	}
	if strings.TrimSpace(a.AssessmentID) == "" {
		return fmt.Errorf("assessment_id is required")
	}
	if strings.TrimSpace(a.TenantID) == "" {
		return fmt.Errorf("tenant_id is required")
	}
	if strings.TrimSpace(a.AlertID) == "" {
		return fmt.Errorf("alert_id is required")
	}
	if strings.TrimSpace(a.ProposalID) == "" {
		return fmt.Errorf("proposal_id is required")
	}
	if strings.TrimSpace(a.AssessedBy) == "" {
		return fmt.Errorf("assessed_by is required")
	}
	if strings.TrimSpace(a.IdempotencyKey) == "" {
		return fmt.Errorf("idempotency_key is required")
	}
	switch a.Disposition {
	case DispositionAdopted, DispositionEdited, DispositionRejected:
	default:
		return fmt.Errorf("invalid disposition: %s", a.Disposition)
	}
	if (a.Disposition == DispositionEdited || a.Disposition == DispositionRejected) && strings.TrimSpace(a.Reason) == "" {
		return fmt.Errorf("reason is required for %s", a.Disposition)
	}
	if a.SupersedesID != "" && a.SupersedesID == a.AssessmentID {
		return fmt.Errorf("supersedes_id must not equal assessment_id")
	}
	if len(a.EvidenceRefs) > 128 {
		return fmt.Errorf("evidence_refs exceeds maximum of 128")
	}
	return nil
}

// ParseRecommendationAssessment 解析评估请求体并校验。
func ParseRecommendationAssessment(raw []byte) (*RecommendationAssessment, error) {
	var a RecommendationAssessment
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("invalid assessment JSON: %w", err)
	}
	if a.SchemaVersion == "" {
		a.SchemaVersion = RecommendationAssessmentSchemaVersionV1
	}
	if err := a.ValidateForWrite(); err != nil {
		return nil, err
	}
	return &a, nil
}

// CloneRecommendationAssessment 返回深拷贝，避免存储层与外部共享可变切片。
func CloneRecommendationAssessment(a *RecommendationAssessment) *RecommendationAssessment {
	if a == nil {
		return nil
	}
	cp := *a
	if a.EvidenceRefs != nil {
		cp.EvidenceRefs = append([]string(nil), a.EvidenceRefs...)
	}
	return &cp
}
