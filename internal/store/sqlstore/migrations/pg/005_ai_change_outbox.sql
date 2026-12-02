-- 005_ai_change_outbox.sql：AI 提案持久化 outbox，含幂等身份与 fencing epoch 租约。

CREATE TABLE IF NOT EXISTS "ai_change_outbox" (
  "tenant_id" varchar(128) NOT NULL,
  "kind" varchar(64) NOT NULL,
  "idempotency_key" varchar(128) NOT NULL,
  "revision" bigint NOT NULL,
  "content_digest" char(64) NOT NULL,
  "payload" text NOT NULL,
  "status" varchar(32) NOT NULL DEFAULT 'pending',
  "attempt_count" integer NOT NULL DEFAULT 0,
  "next_attempt_at" timestamp NULL,
  "lease_owner" varchar(128) NULL,
  "lease_epoch" bigint NOT NULL DEFAULT 0,
  "lease_expires_at" timestamp NULL,
  "last_error" text NULL,
  "created_at" timestamp NOT NULL,
  "updated_at" timestamp NOT NULL,
  PRIMARY KEY ("tenant_id", "kind", "idempotency_key")
);

CREATE INDEX IF NOT EXISTS "idx_ai_change_outbox_delivery"
  ON "ai_change_outbox" ("status", "next_attempt_at", "lease_expires_at");
CREATE INDEX IF NOT EXISTS "idx_ai_change_outbox_tenant_created"
  ON "ai_change_outbox" ("tenant_id", "created_at");
