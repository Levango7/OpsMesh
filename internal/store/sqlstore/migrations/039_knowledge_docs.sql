-- 039_knowledge_docs.sql 知识库文档持久化（issue #151）。
-- embedding/metadata/citation 以 JSON 文本保存，TopK 由应用侧按租户候选集计算。

CREATE TABLE IF NOT EXISTS knowledge_docs (
  tenant_id   VARCHAR(128) NOT NULL,
  id          VARCHAR(128) NOT NULL,
  source      VARCHAR(128) NOT NULL DEFAULT '',
  title       VARCHAR(512) NOT NULL DEFAULT '',
  content     MEDIUMTEXT   NOT NULL,
  embedding   TEXT         NULL,
  metadata    TEXT         NULL,
  citation    TEXT         NULL,
  created_at  DATETIME(6)  NOT NULL,
  updated_at  DATETIME(6)  NULL,
  PRIMARY KEY (tenant_id, id),
  KEY idx_knowledge_docs_tenant_source (tenant_id, source)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
