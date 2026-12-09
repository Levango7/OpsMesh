DROP INDEX IF EXISTS "idx_ai_change_outbox_alert";
ALTER TABLE "ai_change_outbox" DROP COLUMN IF EXISTS "alert_id";
