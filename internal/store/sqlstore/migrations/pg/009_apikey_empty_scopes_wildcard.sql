-- 009_apikey_empty_scopes_wildcard.sql：对应 MySQL 048，存量空 scopes API Key 改写为显式 ["*"]。
-- HasScope 自 2026-12-27 起对空 scopes fail-closed；本迁移让存量老 key 行为保真且显式可见。
UPDATE "api_keys"
SET "scopes" = '["*"]'
WHERE "scopes" IS NULL
   OR TRIM("scopes") IN ('', '[]', 'null');
