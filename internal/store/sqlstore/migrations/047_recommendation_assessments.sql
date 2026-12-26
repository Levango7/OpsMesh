-- 047_recommendation_assessments.sql：OPS-ASSESS-P1-01 人工建议评估（append-only）。
-- 一次评估一条记录；改主意用 supersedes_id 追加新记录，不原地改写。
-- 与 alert_resolutions 物理分离：rejected 的提案永远不会有 Resolution，故评估不得绑定 Resolution。
-- 本表不参与 learning_eligible 推导（该不变量只由经校验的 Resolution 给出）。

CREATE TABLE IF NOT EXISTS recommendation_assessments (
  tenant_id        VARCHAR(128) NOT NULL,
  assessment_id    VARCHAR(128) NOT NULL,
  alert_id         VARCHAR(128) NOT NULL,
  proposal_id      VARCHAR(128) NOT NULL,
  disposition      VARCHAR(16)  NOT NULL,
  reason           TEXT         NOT NULL,
  edit_summary     TEXT         NULL,
  model_version    VARCHAR(128) NOT NULL DEFAULT '',
  provider         VARCHAR(128) NOT NULL DEFAULT '',
  confidence_source VARCHAR(64) NOT NULL DEFAULT '',
  evidence_refs    TEXT         NULL,
  assessed_by      VARCHAR(128) NOT NULL,
  supersedes_id    VARCHAR(128) NOT NULL DEFAULT '',
  idempotency_key  VARCHAR(128) NOT NULL,
  payload          MEDIUMTEXT   NOT NULL,
  created_at       DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, assessment_id),
  UNIQUE KEY uq_recommendation_assessments_idem (tenant_id, idempotency_key),
  KEY idx_recommendation_assessments_alert (tenant_id, alert_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
