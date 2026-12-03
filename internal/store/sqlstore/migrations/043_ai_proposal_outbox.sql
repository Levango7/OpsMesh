-- 043_ai_proposal_outbox.sql：OpsMesh→LEVEE 高危提案持久投递队列。
-- 主键保证同一提案 revision 至多一条；唯一幂等键与 fencing epoch 防止重复提交与过期 worker 回写。

CREATE TABLE IF NOT EXISTS ai_proposal_outbox (
  tenant_id        VARCHAR(128) NOT NULL,
  proposal_id      VARCHAR(128) NOT NULL,
  revision         INT          NOT NULL,
  id               VARCHAR(64)  NOT NULL,
  idempotency_key  VARCHAR(128) NOT NULL,
  proposal_digest  CHAR(64)     NOT NULL,
  payload          MEDIUMTEXT   NOT NULL,
  state            VARCHAR(16)  NOT NULL,
  attempts         INT          NOT NULL DEFAULT 0,
  next_attempt_at  DATETIME(6)  NOT NULL,
  lease_owner      VARCHAR(128) NOT NULL DEFAULT '',
  lease_until      DATETIME(6)  NULL,
  fencing_epoch    BIGINT       NOT NULL DEFAULT 0,
  last_error       TEXT         NOT NULL,
  acceptance_json  MEDIUMTEXT   NOT NULL,
  acceptance_state VARCHAR(32)  NOT NULL DEFAULT '',
  change_id        VARCHAR(128) NOT NULL DEFAULT '',
  plan_hash        CHAR(64)     NOT NULL DEFAULT '',
  created_at       DATETIME(6)  NOT NULL,
  updated_at       DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, proposal_id, revision),
  UNIQUE KEY uq_ai_proposal_outbox_id (id),
  UNIQUE KEY uq_ai_proposal_outbox_key (tenant_id, idempotency_key),
  KEY idx_ai_proposal_outbox_due (state, next_attempt_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
