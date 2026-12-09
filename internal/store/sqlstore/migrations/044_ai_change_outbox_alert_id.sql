-- 044_ai_change_outbox_alert_id.sql：告警结果待回传展示所需的 alert_id 关联列。
ALTER TABLE ai_change_outbox ADD COLUMN alert_id VARCHAR(128) COLLATE utf8mb4_bin NULL;
CREATE INDEX idx_ai_change_outbox_alert ON ai_change_outbox (tenant_id, alert_id, created_at);
