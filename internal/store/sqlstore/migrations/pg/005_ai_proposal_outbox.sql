-- 005_ai_proposal_outbox.sql：OpsMesh→LEVEE 高危提案持久投递队列（PostgreSQL）。
-- 与 MySQL 043 同语义：主键按提案 revision 去重，fencing epoch 防止过期 worker 回写。

CREATE TABLE IF NOT EXISTS ai_proposal_outbox (
  tenant_id        TEXT        NOT NULL,
  proposal_id      TEXT        NOT NULL,
  revision         INTEGER     NOT NULL,
  id               TEXT        NOT NULL,
  idempotency_key  TEXT        NOT NULL,
  proposal_digest  CHAR(64)    NOT NULL,
  payload          TEXT        NOT NULL,
  state            TEXT        NOT NULL,
  attempts         INTEGER     NOT NULL DEFAULT 0,
  next_attempt_at  TIMESTAMPTZ NOT NULL,
  lease_owner      TEXT        NOT NULL DEFAULT '',
  lease_until      TIMESTAMPTZ NULL,
  fencing_epoch    BIGINT      NOT NULL DEFAULT 0,
  last_error       TEXT        NOT NULL,
  acceptance_json  TEXT        NOT NULL,
  acceptance_state TEXT        NOT NULL DEFAULT '',
  change_id        TEXT        NOT NULL DEFAULT '',
  plan_hash        CHAR(64)    NOT NULL DEFAULT '',
  created_at       TIMESTAMPTZ NOT NULL,
  updated_at       TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, proposal_id, revision),
  UNIQUE (id),
  UNIQUE (tenant_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_ai_proposal_outbox_due ON ai_proposal_outbox (state, next_attempt_at);
