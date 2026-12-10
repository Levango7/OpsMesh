DROP INDEX idx_ai_change_outbox_alert ON ai_change_outbox;
ALTER TABLE ai_change_outbox DROP COLUMN alert_id;
