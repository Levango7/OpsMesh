// sql_quota.go 多租户资源配额 SQL 持久化：quota_configs 表。
//
// 替换原内存 map 实现，改为基于 MySQL 的持久化：
//   - quota_configs：租户级资源配额配置（MaxDevices/MaxTasks/MaxAlerts）。
//
// 设计要点（与 sql_m2.go 风格一致）：
//   - 参数化查询防 SQL 注入；
//   - 租户隔离：tenant_id 为主键，按租户 upsert；
//   - DB 不可用时返回零值（nil/error），不 panic，与 SQLStore 其他方法一致；
//   - 持久化失败仅日志提示，不向上抛（与 sql_alerts.go CreateAlertRule 范式一致）。
//
// 表结构由 migrations/006_quota_configs.sql 创建（幂等 CREATE TABLE IF NOT EXISTS）。
// 所有方法线程安全（database/sql 内部连接池保护，无需额外锁）。
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// GetQuota 返回租户配额配置（不存在返回 nil + nil error，由调用方回退默认配额）。
// DB 不可用或查询失败时返回 nil + nil error（与 MemoryStore 行为一致，避免阻断配额检查）。
func (s *SQLStore) GetQuota(ctx context.Context, tenantID string) (*QuotaConfig, error) {
	if tenantID == "" {
		return nil, nil
	}
	if s.db == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var cfg QuotaConfig
	var updatedAt sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT max_devices, max_tasks, max_alerts, updated_at FROM quota_configs WHERE tenant_id=?`,
		tenantID).Scan(&cfg.MaxDevices, &cfg.MaxTasks, &cfg.MaxAlerts, &updatedAt)
	if err != nil {
		// sql.ErrNoRows 表示该租户未设置配额，返回 nil + nil error（回退默认配额）。
		if errors.Is(err, sql.ErrNoRows) {
			err = model.ErrNotFound
		}
		if errors.Is(err, model.ErrNotFound) {
			return nil, nil
		}
		storefail.RecordCtx(ctx, "[store] GetQuota 查询失败 (tenant=%s): %v", tenantID, err)
		return nil, nil
	}
	return &cfg, nil
}

// ListQuotas 返回所有租户的配额配置（管理端用，跨租户视图）。
func (s *SQLStore) ListQuotas(ctx context.Context) ([]*QuotaConfig, error) {
	if s.db == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		`SELECT tenant_id, max_devices, max_tasks, max_alerts FROM quota_configs`)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListQuotas 查询失败: %v", err)
		return nil, nil
	}
	defer rows.Close()
	out := make([]*QuotaConfig, 0)
	for rows.Next() {
		var cfg QuotaConfig
		if err := rows.Scan(&cfg.TenantID, &cfg.MaxDevices, &cfg.MaxTasks, &cfg.MaxAlerts); err != nil {
			storefail.RecordCtx(ctx, "[store] ListQuotas 扫描失败: %v", err)
			continue
		}
		cp := cfg
		out = append(out, &cp)
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListQuotas 迭代失败: %v", err)
	}
	return out, nil
}

// SetQuota 设置或更新租户配额（按 tenantID 幂等 upsert）。cfg 为 nil 时删除该租户配额。
func (s *SQLStore) SetQuota(ctx context.Context, tenantID string, cfg *QuotaConfig) error {
	if tenantID == "" {
		return fmt.Errorf("tenantID must not be empty")
	}
	if s.db == nil {
		return fmt.Errorf("database not available")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// nil cfg = 删除该租户配额（回退到默认配额）。
	if cfg == nil {
		if _, err := s.db.ExecContext(ctx,
			`DELETE FROM quota_configs WHERE tenant_id=?`, tenantID); err != nil {
			storefail.RecordCtx(ctx, "[store] SetQuota 删除失败 (tenant=%s): %v", tenantID, err)
			return err
		}
		return nil
	}
	now := time.Now().UTC()
	cfg.TenantID = tenantID
	query := s.dialect.Upsert(
		"quota_configs",
		[]string{"tenant_id", "max_devices", "max_tasks", "max_alerts", "updated_at"},
		[]string{"?", "?", "?", "?", "?"},
		[]string{"tenant_id"},
		[]string{"max_devices", "max_tasks", "max_alerts", "updated_at"},
	)
	if _, err := s.db.ExecContext(ctx, query,
		tenantID, cfg.MaxDevices, cfg.MaxTasks, cfg.MaxAlerts, now); err != nil {
		storefail.RecordCtx(ctx, "[store] SetQuota upsert 失败 (tenant=%s): %v", tenantID, err)
		return err
	}
	return nil
}
