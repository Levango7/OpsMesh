-- 042_alert_resolutions.sql：LEVEE ai-change/v1 完整回执历史（在 041_devices_environment 之后）。
-- 每个 resolution_id 独立留痕；每个 Change 的 sequence 不得竞争复用。

CREATE TABLE IF NOT EXISTS alert_resolutions (
  tenant_id          VARCHAR(128) NOT NULL,
  resolution_id      VARCHAR(128) NOT NULL,
  idempotency_key    VARCHAR(128) NOT NULL,
  alert_id           VARCHAR(128) NOT NULL,
  change_id          VARCHAR(128) NOT NULL,
  proposal_id        VARCHAR(128) NOT NULL,
  sequence           BIGINT       NOT NULL,
  final_state        VARCHAR(32)  NOT NULL,
  alert_resolution   VARCHAR(32)  NOT NULL,
  verification_status VARCHAR(32) NOT NULL,
  rollback_status    VARCHAR(32)  NOT NULL,
  learning_eligible  BOOLEAN      NOT NULL DEFAULT FALSE,
  content_digest     CHAR(64)     NOT NULL,
  payload            MEDIUMTEXT   NOT NULL,
  accepted           BOOLEAN      NOT NULL,
  stale              BOOLEAN      NOT NULL,
  started_at         DATETIME(6)  NOT NULL,
  completed_at       DATETIME(6)  NOT NULL,
  created_at         DATETIME(6)  NOT NULL,
  updated_at         DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, resolution_id),
  UNIQUE KEY uq_alert_resolutions_idempotency (tenant_id, idempotency_key),
  UNIQUE KEY uq_alert_resolutions_change_sequence (tenant_id, alert_id, change_id, sequence),
  KEY idx_alert_resolutions_current (tenant_id, alert_id, change_id, sequence)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
