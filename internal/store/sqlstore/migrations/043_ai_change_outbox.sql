-- 043_ai_change_outbox.sql：AI 提案持久化 outbox，含幂等身份与 fencing epoch 租约。

CREATE TABLE IF NOT EXISTS ai_change_outbox (
  tenant_id          VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  kind               VARCHAR(64)  NOT NULL,
  idempotency_key    VARCHAR(128) COLLATE utf8mb4_bin NOT NULL,
  revision           BIGINT       NOT NULL,
  content_digest     CHAR(64)     NOT NULL,
  payload            MEDIUMTEXT   NOT NULL,
  status             VARCHAR(32)  NOT NULL DEFAULT 'pending',
  attempt_count      INT          NOT NULL DEFAULT 0,
  next_attempt_at    DATETIME(6)  NULL,
  lease_owner        VARCHAR(128) COLLATE utf8mb4_bin NULL,
  lease_epoch        BIGINT       NOT NULL DEFAULT 0,
  lease_expires_at   DATETIME(6)  NULL,
  last_error         TEXT         NULL,
  created_at         DATETIME(6)  NOT NULL,
  updated_at         DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, kind, idempotency_key),
  KEY idx_ai_change_outbox_delivery (status, next_attempt_at, lease_expires_at),
  KEY idx_ai_change_outbox_tenant_created (tenant_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
