package sqlstore

// 守的是「applyLegacyColumnFixups 旁路 DDL → 正式迁移 045」这次转换的两条不变式：
//
//  1. 覆盖完整性（纯逻辑，无需 DB）：045 必须包含 fixups 独有对象（既有 001-044
//     未建过的列/索引）的补齐 DDL，且**不得**重复已被既有迁移覆盖的条目——
//     重复会让同名对象出现两处定义（sql_legacy.go 注释警告过的双写漂移病）。
//  2. 老库升级收敛（集成，需真实 MySQL，默认跳过）：模拟老库形态（045 未应用 +
//     fixups 独有对象缺失），跑 runMigrations 后列/索引必须补齐、版本 45 必须入账。
//
// 执行方：CI integration job 的 `go test ./internal/store/...`（OPSMESH_TEST_MYSQL_DSN）。

import (
	"strings"
	"testing"
)

// migration045 读取版本 45 的迁移文件内容；未找到时Fatal。
func migration045(t *testing.T) (string, int) {
	t.Helper()
	files, err := migrationFiles()
	if err != nil {
		t.Fatalf("migrationFiles: %v", err)
	}
	for _, mf := range files {
		if mf.version == 45 {
			return mf.content, mf.version
		}
	}
	t.Fatal("迁移链中不存在版本 45（045_legacy_column_fixups.sql 缺失或被移走）")
	return "", 0
}

// migration045SQL 返回 045 的可执行语句文本（剔除 `--` 注释行与空行）。
// 覆盖/反漂移断言只看语句，不看说明性注释（注释里引用被跳过迁移的版本号属正常）。
func migration045SQL(t *testing.T) string {
	t.Helper()
	content, _ := migration045(t)
	var b strings.Builder
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// TestMigration045_CoversLegacyFixups 钉住 045 对 fixups 独有对象的覆盖清单，
// 以及「已被既有迁移覆盖的条目不得重复」这条反漂移约束。
func TestMigration045_CoversLegacyFixups(t *testing.T) {
	content := migration045SQL(t)

	// —— 必须包含：fixups 独有、且无任何迁移建过的列（含 tasks.tenant_id 前置，
	//    否则 045 末尾的 idx_tasks_tenant_created 在缺列老库上会 1054 拒启）——
	required := []string{
		"ALTER TABLE tasks ADD COLUMN tenant_id VARCHAR(64)",
		"ALTER TABLE tasks ADD COLUMN retry_count INT DEFAULT 0",
		"ALTER TABLE tasks ADD COLUMN max_retries INT DEFAULT 0",
		"ALTER TABLE tasks ADD COLUMN dead_letter BOOLEAN DEFAULT 0",
		"ALTER TABLE tasks ADD COLUMN timeout INT DEFAULT 0",
		"ALTER TABLE tasks ADD COLUMN retry_delay INT DEFAULT 0",
		"ALTER TABLE tasks ADD COLUMN schedule VARCHAR(64)",
		"ALTER TABLE tasks ADD COLUMN parent_id VARCHAR(64)",
		"ALTER TABLE tasks ADD COLUMN last_fired_at DATETIME",
		"ALTER TABLE tasks ADD COLUMN depends_on TEXT",
		"ALTER TABLE tasks ADD COLUMN content MEDIUMTEXT",
		"ALTER TABLE tasks ADD COLUMN path VARCHAR(512)",
		"ALTER TABLE tasks ADD COLUMN approved_by VARCHAR(64)",
		"ALTER TABLE tasks ADD COLUMN approved_at DATETIME",
		"ALTER TABLE devices ADD COLUMN managed BOOLEAN DEFAULT 0",
		"ALTER TABLE devices ADD COLUMN last_result VARCHAR(16)",
		"ALTER TABLE devices ADD COLUMN last_result_at DATETIME",
		"ALTER TABLE devices ADD COLUMN retired BOOLEAN DEFAULT 0",
		"ALTER TABLE users ADD COLUMN must_change_password BOOLEAN DEFAULT 0",
		"ALTER TABLE leader_lease ADD COLUMN holder VARCHAR(128)",
		"ALTER TABLE leader_lease ADD COLUMN expires_at DATETIME",
		"ALTER TABLE leader_lease ADD COLUMN updated_at DATETIME",
		"ALTER TABLE alerts ADD COLUMN alert_id VARCHAR(64)",
		"ALTER TABLE alerts ADD COLUMN status VARCHAR(16)",
		"ALTER TABLE alerts ADD COLUMN acknowledged_by VARCHAR(64)",
		"ALTER TABLE alerts ADD COLUMN silenced_until DATETIME",
		"ALTER TABLE alerts ADD COLUMN comment TEXT",
		"ALTER TABLE alerts ADD COLUMN updated_at DATETIME",
		"ALTER TABLE ci_items ADD COLUMN approval_status VARCHAR(16) DEFAULT 'approved'",
		"ALTER TABLE k8s_clusters ADD COLUMN tenant_id VARCHAR(64)",
		"ALTER TABLE alert_rules ADD COLUMN tenant_id VARCHAR(64)",
		"ALTER TABLE os_templates ADD COLUMN tenant_id VARCHAR(64)",
		"ALTER TABLE middleware_templates ADD COLUMN tenant_id VARCHAR(64)",
		"ALTER TABLE refresh_tokens ADD COLUMN tenant_id VARCHAR(64)",
		"CREATE INDEX idx_tasks_tenant_created ON tasks (tenant_id, created_at DESC)",
		"CREATE INDEX idx_refresh_tokens_user ON refresh_tokens (user_id)",
		"CREATE INDEX idx_refresh_tokens_expires ON refresh_tokens (expires_at)",
	}
	for _, needle := range required {
		if !strings.Contains(content, needle) {
			t.Errorf("045 缺少 fixup 承接 DDL: %q", needle)
		}
	}

	// —— 不得包含：已被既有迁移覆盖的条目（重复=同名对象两处定义，漂移病）。
	//    注意 MUST 前缀匹配完整语句首段，避免误伤（如 idx_tasks_tenant_created
	//    含 "idx_tasks_tenant" 但不含 "idx_tasks_agent"）——
	duplicated := []struct {
		needle string
		owner  string
	}{
		{"ALTER TABLE devices ADD COLUMN hostname", "017"},
		{"ALTER TABLE devices ADD COLUMN os", "017"},
		{"ALTER TABLE devices ADD COLUMN arch", "017"},
		{"ALTER TABLE agents ADD COLUMN secret", "017"},
		{"ALTER TABLE devices ADD COLUMN environment", "041"},
		{"ALTER TABLE alert_rules ADD COLUMN created_by", "005"},
		{"ALTER TABLE tasks ADD COLUMN priority", "025"},
		{"ALTER TABLE tasks ADD COLUMN idempotency_key", "025"},
		{"ALTER TABLE tasks ADD COLUMN approval_required", "028+030"},
		{"idx_audit_tenant_created", "019"},
		{"idx_tasks_agent", "033 (idx_tasks_agent_status)"},
	}
	for _, d := range duplicated {
		if strings.Contains(content, d.needle) {
			t.Errorf("045 重复了迁移 %s 已覆盖的对象: %q（双写漂移）", d.owner, d.needle)
		}
	}
}

// TestMigration045_TenantIdPrecedesIndex 钉住语句顺序约束：
// tasks.tenant_id 的 ADD COLUMN 必须出现在 idx_tasks_tenant_created 的 CREATE INDEX
// 之前——老库 tasks 缺 tenant_id 时，先建索引会 1054 拒启（迁移失败=fail-fast），
// 而 fixup 时代这是非致命日志。顺序错了升级路径直接 brick。
func TestMigration045_TenantIdPrecedesIndex(t *testing.T) {
	content := migration045SQL(t)
	addIdx := strings.Index(content, "ALTER TABLE tasks ADD COLUMN tenant_id")
	createIdx := strings.Index(content, "CREATE INDEX idx_tasks_tenant_created")
	if addIdx < 0 || createIdx < 0 {
		t.Fatal("045 应同时包含 tasks.tenant_id 补列与 idx_tasks_tenant_created 建索引")
	}
	if addIdx > createIdx {
		t.Fatal("045 中 tasks.tenant_id 补列必须先于 idx_tasks_tenant_created 建索引（否则缺列老库 1054 拒启）")
	}
}

// TestRunMigrations045_LegacySchemaUpgrade_MySQL 集成：模拟老库升级路径——
// 抹掉 045 版本记录 + 删掉 fixups 独有对象（列/索引），重跑 runMigrations 后
// 对象必须全部补齐、版本 45 重新入账（等价于「迁移框架前的老库首次升级」里
// 045 承接 fixups 的那一段）。
func TestRunMigrations045_LegacySchemaUpgrade_MySQL(t *testing.T) {
	s, cleanup := newTestSQLStore(t)
	defer cleanup()

	if !appliedVersions(s)[45] {
		t.Skip("当前迁移链未包含版本 45，跳过 045 老库升级用例")
	}

	// 1. 模拟老库：删 045 独有对象 + 抹版本记录。
	//    （tasks.tenant_id 也删：顺带验证「先补列后建索引」的顺序约束在真实
	//    MySQL 上成立；DROP COLUMN 会连带收缩 033 的同列索引，属测试副作用，
	//    不影响 045 自身对象的断言。）
	dropCols := []struct{ table, column string }{
		{"tasks", "tenant_id"},
		{"tasks", "retry_count"},
		{"tasks", "approved_by"},
		{"tasks", "approved_at"},
		{"devices", "managed"},
		{"devices", "last_result"},
		{"users", "must_change_password"},
		{"leader_lease", "holder"},
		{"alerts", "status"},
		{"alerts", "updated_at"},
		{"ci_items", "approval_status"},
		{"k8s_clusters", "tenant_id"},
		{"alert_rules", "tenant_id"},
		{"os_templates", "tenant_id"},
		{"middleware_templates", "tenant_id"},
		{"refresh_tokens", "tenant_id"},
	}
	// 先删索引再删列：MySQL 的 DROP COLUMN 会连带收缩/删除引用该列的索引
	// （组合索引失去该列，仅剩该列的索引被整体删除）。先显式删掉 045 的三个索引，
	// 再删列，避免 DROP INDEX 落在已被连带删除的索引上报 1091 使注入中断。
	dropIndexes := []struct{ table, index string }{
		{"tasks", "idx_tasks_tenant_created"},
		{"refresh_tokens", "idx_refresh_tokens_user"},
		{"refresh_tokens", "idx_refresh_tokens_expires"},
	}
	for _, di := range dropIndexes {
		if _, err := s.db.Exec("DROP INDEX " + di.index + " ON " + di.table); err != nil {
			t.Fatalf("注入老库形态：DROP INDEX %s ON %s 失败: %v", di.index, di.table, err)
		}
	}
	for _, dc := range dropCols {
		if _, err := s.db.Exec("ALTER TABLE " + dc.table + " DROP COLUMN " + dc.column); err != nil {
			t.Fatalf("注入老库形态：DROP %s.%s 失败: %v", dc.table, dc.column, err)
		}
	}
	if _, err := s.db.Exec(`DELETE FROM schema_migrations WHERE version=?`, 45); err != nil {
		t.Fatalf("抹掉 045 版本记录: %v", err)
	}
	for _, dc := range dropCols {
		if columnExistsTest(s, dc.table, dc.column) {
			t.Fatalf("注入老库形态未生效：%s.%s 仍存在", dc.table, dc.column)
		}
	}

	// 2. 升级那一刻：runMigrations 重放 045（幂等 ALTER + 核实放行）。
	if err := s.runMigrations(); err != nil {
		t.Fatalf("老库升级 runMigrations 失败: %v", err)
	}

	// 3. 断言：列/索引全部补齐，版本 45 重新入账。
	for _, dc := range dropCols {
		if !columnExistsTest(s, dc.table, dc.column) {
			t.Errorf("升级后 %s.%s 应存在（045 承接 fixup 补列失败）", dc.table, dc.column)
		}
	}
	for _, di := range dropIndexes {
		if !indexExistsTest(s, di.table, di.index) {
			t.Errorf("升级后索引 %s.%s 应存在（045 承接 fixup 建索引失败）", di.table, di.index)
		}
	}
	if !appliedVersions(s)[45] {
		t.Error("045 应用后应写回版本记录")
	}
}

// indexExistsTest 查询指定表的索引是否存在（测试辅助，information_schema.statistics）。
func indexExistsTest(s *SQLStore, table, index string) bool {
	var cnt int
	err := s.db.QueryRow(
		`SELECT COUNT(*) FROM information_schema.statistics
		 WHERE table_schema=DATABASE() AND table_name=? AND index_name=?`,
		table, index).Scan(&cnt)
	return err == nil && cnt > 0
}
