-- 040_rag_documents.sql RAG 向量文档持久化（issue #151）。
-- 向量以 JSON 数组保存，检索按租户候选集在应用侧做精确余弦，避免全表扫描。

CREATE TABLE IF NOT EXISTS rag_documents (
  tenant_id   VARCHAR(128) NOT NULL,
  id          VARCHAR(128) NOT NULL,
  content     MEDIUMTEXT   NOT NULL,
  embedding   TEXT         NULL,
  metadata    TEXT         NULL,
  created_at  DATETIME(6)  NOT NULL,
  PRIMARY KEY (tenant_id, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
