-- 045_legacy_column_fixups.sql — applyLegacyColumnFixups 旁路 DDL 转正式迁移（MySQL 轨）
--
-- 背景：runMigrations step 5 的 applyLegacyColumnFixups（sql.go）/ initSchemaExtra
--（sql_legacy.go）历史上以 information_schema 判存 + 非致命 ALTER 的方式为老库
-- 补列/补索引，绕过 schema_migrations 版本记录与 checksum 校验。本迁移把这批
-- 旁路 DDL 纳入版本化迁移框架：老库升级路径（无/缺 schema_migrations 记录）
-- 会按序重放 001→045，本文件的 ALTER 在 001 建表之后执行，把老表缺的列/索引补齐。
--
-- 幂等性（照 025 先例）：MySQL 不支持 ADD COLUMN IF NOT EXISTS；新装库已由
-- 001_initial.sql 等建齐这些列，本文件的 ADD COLUMN 撞 1060（ER_DUP_FIELDNAME）/
-- CREATE INDEX 撞 1061（ER_DUP_KEYNAME）时，由迁移框架 tolerateIdempotentDDLError
-- 解析目标对象并经 information_schema 二次核实后幂等放行——可安全重放。
--
-- 与 applyLegacyColumnFixups 的分工（2026-12-18 起）：
--   - 本文件是老库补列/补索引的**权威迁移**；fixups 保留一版作为非致命兜底
--     （fixup 失败仅记日志，本迁移失败则拒绝启动——按 P0-5 语义后者才是正确行为，
--     fixup 仅覆盖迁移框架建模不到的极端老库形态），全部 no-op 化后可择期移除。
--   - 已被既有迁移覆盖的条目本文件**不再重复**（避免同名/同义对象双写漂移）：
--     devices.hostname/os/arch、agents.secret        → 017_g3_devices_hostname_os_arch
--     alert_rules.created_by                          → 005_m2_alert_governance
--     tasks.priority / idempotency_key                → 025_tasks_idempotency_priority
--     tasks.approval_required（TINYINT NOT NULL DEFAULT 0）→ 028 + 030 收敛
--     devices.environment                             → 041_devices_environment
--     idx_audit_tenant_created (tenant_id, created_at DESC) → 019_audit_chain
--     idx_tasks_agent (agent_id, status)              → 033 的 idx_tasks_agent_status
--       （列集等价；再建同名/同义索引只会留下冗余重复索引，故跳过）

-- ── tasks：先补 tenant_id（045 末尾的 idx_tasks_tenant_created 依赖它；
--    001 的 CREATE TABLE IF NOT EXISTS 对老库已存在的 tasks 不补列）──
ALTER TABLE tasks ADD COLUMN tenant_id VARCHAR(64);

-- ── tasks：重试/调度/依赖/内容族（老库 tasks 表缺列补齐；定义与 001 一致）──
ALTER TABLE tasks ADD COLUMN retry_count INT DEFAULT 0;
ALTER TABLE tasks ADD COLUMN max_retries INT DEFAULT 0;
ALTER TABLE tasks ADD COLUMN dead_letter BOOLEAN DEFAULT 0;
ALTER TABLE tasks ADD COLUMN timeout INT DEFAULT 0;
ALTER TABLE tasks ADD COLUMN retry_delay INT DEFAULT 0;
ALTER TABLE tasks ADD COLUMN schedule VARCHAR(64);
ALTER TABLE tasks ADD COLUMN parent_id VARCHAR(64);
ALTER TABLE tasks ADD COLUMN last_fired_at DATETIME;
ALTER TABLE tasks ADD COLUMN depends_on TEXT;
ALTER TABLE tasks ADD COLUMN content MEDIUMTEXT;
ALTER TABLE tasks ADD COLUMN path VARCHAR(512);
ALTER TABLE tasks ADD COLUMN approved_by VARCHAR(64);
ALTER TABLE tasks ADD COLUMN approved_at DATETIME;

-- ── devices：纳管状态族（老库 devices 表缺列补齐；定义与 001 一致）──
ALTER TABLE devices ADD COLUMN managed BOOLEAN DEFAULT 0;
ALTER TABLE devices ADD COLUMN last_result VARCHAR(16);
ALTER TABLE devices ADD COLUMN last_result_at DATETIME;
ALTER TABLE devices ADD COLUMN retired BOOLEAN DEFAULT 0;

-- ── users：弱口令首登强制改密（此前仅 fixup 兜底，MySQL 轨无迁移建过此列）──
ALTER TABLE users ADD COLUMN must_change_password BOOLEAN DEFAULT 0;

-- ── leader_lease：老库已存在但缺列的租约表补列（001 对已存在表不补列）──
ALTER TABLE leader_lease ADD COLUMN holder VARCHAR(128);
ALTER TABLE leader_lease ADD COLUMN expires_at DATETIME;
ALTER TABLE leader_lease ADD COLUMN updated_at DATETIME;

-- ── alerts：M7 ack/silence 扩展列（老库 alerts 表缺列补齐；定义与 001 一致）──
ALTER TABLE alerts ADD COLUMN alert_id VARCHAR(64);
ALTER TABLE alerts ADD COLUMN status VARCHAR(16);
ALTER TABLE alerts ADD COLUMN acknowledged_by VARCHAR(64);
ALTER TABLE alerts ADD COLUMN silenced_until DATETIME;
ALTER TABLE alerts ADD COLUMN comment TEXT;
ALTER TABLE alerts ADD COLUMN updated_at DATETIME;

-- ── ci_items：Phase-3 审批流状态列（老库缺列补齐；定义与 001 一致）──
ALTER TABLE ci_items ADD COLUMN approval_status VARCHAR(16) DEFAULT 'approved';

-- ── 租户隔离列：老库已存在的表缺 tenant_id 补列（001/003 对已存在表不补列）──
ALTER TABLE k8s_clusters ADD COLUMN tenant_id VARCHAR(64);
ALTER TABLE alert_rules ADD COLUMN tenant_id VARCHAR(64);
ALTER TABLE os_templates ADD COLUMN tenant_id VARCHAR(64);
ALTER TABLE middleware_templates ADD COLUMN tenant_id VARCHAR(64);
ALTER TABLE refresh_tokens ADD COLUMN tenant_id VARCHAR(64);

-- ── 补索引（对应 fixups 的 createIndexIfMissing；idx_audit_tenant_created 已由
--    019 覆盖、idx_tasks_agent 的列集已由 033 的 idx_tasks_agent_status 覆盖，均跳过）──
CREATE INDEX idx_tasks_tenant_created ON tasks (tenant_id, created_at DESC);
CREATE INDEX idx_refresh_tokens_user ON refresh_tokens (user_id);
CREATE INDEX idx_refresh_tokens_expires ON refresh_tokens (expires_at);
