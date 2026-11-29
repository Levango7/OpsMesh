-- 002_ai_stores.sql：RAG / 提示词 / 知识库持久化（issue #151）。
-- PG 迁移序号与 MySQL 轨独立；对应 MySQL 038–040。

CREATE TABLE IF NOT EXISTS "prompt_templates" (
  "tenant_id" varchar(128) NOT NULL,
  "id" varchar(128) NOT NULL,
  "name" varchar(255) NOT NULL DEFAULT '',
  "description" text,
  "category" varchar(64) NOT NULL DEFAULT '',
  "content" text NOT NULL,
  "variables_json" text,
  "version" int NOT NULL DEFAULT 1,
  "metadata_json" text,
  "created_at" timestamp NOT NULL,
  "updated_at" timestamp NOT NULL,
  PRIMARY KEY ("tenant_id", "id")
);

CREATE INDEX IF NOT EXISTS "idx_prompt_templates_tenant_category"
  ON "prompt_templates" ("tenant_id", "category");

CREATE TABLE IF NOT EXISTS "knowledge_docs" (
  "tenant_id" varchar(128) NOT NULL,
  "id" varchar(128) NOT NULL,
  "source" varchar(128) NOT NULL DEFAULT '',
  "title" varchar(512) NOT NULL DEFAULT '',
  "content" text NOT NULL,
  "embedding" text,
  "metadata" text,
  "citation" text,
  "created_at" timestamp NOT NULL,
  "updated_at" timestamp,
  PRIMARY KEY ("tenant_id", "id")
);

CREATE INDEX IF NOT EXISTS "idx_knowledge_docs_tenant_source"
  ON "knowledge_docs" ("tenant_id", "source");

CREATE TABLE IF NOT EXISTS "rag_documents" (
  "tenant_id" varchar(128) NOT NULL,
  "id" varchar(128) NOT NULL,
  "content" text NOT NULL,
  "embedding" text,
  "metadata" text,
  "created_at" timestamp NOT NULL,
  PRIMARY KEY ("tenant_id", "id")
);
