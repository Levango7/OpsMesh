-- 048_apikey_empty_scopes_wildcard.sql：API Key 空 scopes 收紧配套迁移。
-- 背景：platform.HasScope 此前把空 scopes 视为全权限（向后兼容老 key），与 scope
-- 最小权限承诺冲突。自 2026-12-27 起 HasScope 对空 scopes 返回 false（fail-closed），
-- 并支持显式 "*" 通配表示全权限；HTTP 创建/更新 API Key 已禁止空 scopes（400）。
-- 本迁移把存量空 scopes key 改写为 ["*"]：行为保真（老 key 仍全权）且显式可见、可回收。
-- 匹配空串/空白/[]/null 等历史序列化形态（sqlstore marshalAPIKeyScopes 空切片存空串）。
UPDATE api_keys
SET scopes = '["*"]'
WHERE scopes IS NULL
   OR TRIM(scopes) IN ('', '[]', 'null');
