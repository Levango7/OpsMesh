-- 038_prompt_templates.sql 提示词模板持久化（issue #151）。
-- SQL 为唯一权威源；按 tenant_id 分区，空租户由上层归一为 default。

CREATE TABLE IF NOT EXISTS prompt_templates (
  tenant_id   VARCHAR(128) NOT NULL,
  id          VARCHAR(128) NOT NULL,
  name        VARCHAR(255) NOT NULL DEFAULT '',
  description TEXT         NULL,
  category    VARCHAR(64)  NOT NULL DEFAULT '',
  content     MEDIUMTEXT   NOT NULL,
  variables_json TEXT      NULL,
  version     INT          NOT NULL DEFAULT 1,
  metadata_json TEXT       NULL,
  created_at  DATETIME(6)  NOT NULL,
  updated_at  DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, id),
  KEY idx_prompt_templates_tenant_category (tenant_id, category)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
