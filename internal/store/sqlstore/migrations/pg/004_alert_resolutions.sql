-- 004_alert_resolutions.sql：在 003_devices_environment 之后，对应 MySQL 042 的 ai-change/v1 回执历史。

CREATE TABLE IF NOT EXISTS "alert_resolutions" (
  "tenant_id" varchar(128) NOT NULL,
  "resolution_id" varchar(128) NOT NULL,
  "idempotency_key" varchar(128) NOT NULL,
  "alert_id" varchar(128) NOT NULL,
  "change_id" varchar(128) NOT NULL,
  "proposal_id" varchar(128) NOT NULL,
  "sequence" bigint NOT NULL,
  "final_state" varchar(32) NOT NULL,
  "alert_resolution" varchar(32) NOT NULL,
  "verification_status" varchar(32) NOT NULL,
  "rollback_status" varchar(32) NOT NULL,
  "learning_eligible" boolean NOT NULL DEFAULT false,
  "content_digest" char(64) NOT NULL,
  "payload" text NOT NULL,
  "accepted" boolean NOT NULL,
  "stale" boolean NOT NULL,
  "started_at" timestamp NOT NULL,
  "completed_at" timestamp NOT NULL,
  "created_at" timestamp NOT NULL,
  "updated_at" timestamp NOT NULL,
  PRIMARY KEY ("tenant_id", "resolution_id"),
  CONSTRAINT "uq_alert_resolutions_idempotency" UNIQUE ("tenant_id", "idempotency_key"),
  CONSTRAINT "uq_alert_resolutions_change_sequence" UNIQUE ("tenant_id", "alert_id", "change_id", "sequence")
);

CREATE INDEX IF NOT EXISTS "idx_alert_resolutions_current"
  ON "alert_resolutions" ("tenant_id", "alert_id", "change_id", "sequence");
