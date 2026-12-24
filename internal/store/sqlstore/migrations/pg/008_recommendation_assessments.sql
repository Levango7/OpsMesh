-- 008_recommendation_assessments.sql：对应 MySQL 047，OPS-ASSESS-P1-01 人工建议评估（append-only）。

CREATE TABLE IF NOT EXISTS "recommendation_assessments" (
  "tenant_id" varchar(128) NOT NULL,
  "assessment_id" varchar(128) NOT NULL,
  "alert_id" varchar(128) NOT NULL,
  "proposal_id" varchar(128) NOT NULL,
  "disposition" varchar(16) NOT NULL,
  "reason" text NOT NULL,
  "edit_summary" text NULL,
  "model_version" varchar(128) NOT NULL DEFAULT '',
  "provider" varchar(128) NOT NULL DEFAULT '',
  "confidence_source" varchar(64) NOT NULL DEFAULT '',
  "evidence_refs" text NULL,
  "assessed_by" varchar(128) NOT NULL,
  "supersedes_id" varchar(128) NOT NULL DEFAULT '',
  "idempotency_key" varchar(128) NOT NULL,
  "payload" text NOT NULL,
  "created_at" timestamp NOT NULL,
  PRIMARY KEY ("tenant_id", "assessment_id"),
  CONSTRAINT "uq_recommendation_assessments_idem" UNIQUE ("tenant_id", "idempotency_key")
);

CREATE INDEX IF NOT EXISTS "idx_recommendation_assessments_alert"
  ON "recommendation_assessments" ("tenant_id", "alert_id", "created_at");
