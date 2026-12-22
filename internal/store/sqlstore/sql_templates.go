// sql_templates.go 实现 SQLStore 的 TemplateStore 子接口（OS/中间件部署模板领域 ，生产就绪）。
//
// 涵盖：OSTemplate CRUD（kickstart/preseed 安装模板，自动纳管裸机→OS→agent 链路）、
// MiddlewareTemplate CRUD（MySQL/Redis/Kafka/... 标准化部署配置，应用编排复用）。
//
// 设计要点（与 sql_k8s.go 风格一致）：
//   - 按 ID 幂等（INSERT ... ON DUPLICATE KEY UPDATE）；
//   - TenantID 为空时归一为 default；CreatedAt 为空时填当前时间；UpdatedAt 始终刷新；
//   - Config 为敏感内容（含 root 密码/连接串等），API 层负责脱敏后返回前端；
//   - DB 不可用时返回零值（nil/false/error），不 panic，与 SQLStore 其他方法一致；
//   - 持久化失败上抛错误（范式：DB 失败不再假装成功）。
//
// 表结构：os_templates / middleware_templates；initSchema 中幂等建表 + alterColumnIfMissing 兼容旧库。
package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// ============================================================================
// OS 安装模板：SaveOSTemplate / ListOSTemplates / GetOSTemplate / DeleteOSTemplate
// ============================================================================

// scanOSTemplate 从一行扫描出 *OSTemplate。
func scanOSTemplate(row rowScanner) *OSTemplate {
	var t OSTemplate
	// os_templates 除 id/name 外全部可空（migrations/003），
	// 且 tenant_id 是逐版本补齐的列。裸目标扫描遇 NULL 会让整行读不出来。
	var tenantID, osName, version, arch, installURL, config sql.NullString
	var createdAt, updatedAt sql.NullTime
	if err := row.Scan(&t.ID, &tenantID, &t.Name, &osName, &version, &arch,
		&installURL, &config, &createdAt, &updatedAt); err != nil {
		return nil
	}
	t.TenantID, t.OS, t.Version, t.Arch = tenantID.String, osName.String, version.String, arch.String
	t.InstallURL, t.Config = installURL.String, config.String
	t.CreatedAt, t.UpdatedAt = createdAt.Time, updatedAt.Time
	return &t
}

// osTemplateColumns os_templates 表查询的列列表。
const osTemplateColumns = `id, tenant_id, name, os, version, arch, install_url, config, created_at, updated_at`

// SaveOSTemplate 创建或更新 OS 安装模板（按 ID 幂等）。
// ID 为空时分配随机 ID；TenantID 为空时归一为 default；
// CreatedAt 为空时填当前时间；UpdatedAt 始终刷新。
func (s *SQLStore) SaveOSTemplate(ctx context.Context, t *OSTemplate) error {
	if t == nil {
		return nil
	}
	if t.TenantID == "" {
		t.TenantID = "default"
	}
	now := time.Now().UTC()
	if t.ID == "" {
		t.ID = model.RandOSTemplateID()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := s.dialect.Upsert(
		"os_templates",
		[]string{"id", "tenant_id", "name", "os", "version", "arch", "install_url", "config", "created_at", "updated_at"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"id"},
		[]string{"name", "os", "version", "arch", "install_url", "config", "updated_at"},
	)
	if _, err := s.db.ExecContext(ctx, query,
		t.ID, t.TenantID, t.Name, t.OS, t.Version, t.Arch, t.InstallURL, t.Config, t.CreatedAt, t.UpdatedAt); err != nil {
		storefail.RecordCtx(ctx, "[store] SaveOSTemplate 失败: %v", err)
		return fmt.Errorf("os template: save: %w", err)
	}
	return nil
}

// ListOSTemplates 返回 OS 安装模板（按创建时间升序）；tenantID 非空时按租户过滤。
func (s *SQLStore) ListOSTemplates(ctx context.Context, tenantID string) []*OSTemplate {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := `SELECT ` + osTemplateColumns + ` FROM os_templates`
	var args []interface{}
	if tenantID != "" {
		q += ` WHERE tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListOSTemplates 失败: %v", err)
		return nil
	}
	defer rows.Close()
	out := make([]*OSTemplate, 0)
	for rows.Next() {
		if t := scanOSTemplate(rows); t != nil {
			out = append(out, t)
		}
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListOSTemplates 遍历失败: %v", err)
	}
	return out
}

// GetOSTemplate 按 ID 返回单个 OS 安装模板（不存在返回 nil）。
func (s *SQLStore) GetOSTemplate(ctx context.Context, id string) *OSTemplate {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx, `SELECT `+osTemplateColumns+` FROM os_templates WHERE id=?`, id)
	return scanOSTemplate(row)
}

// DeleteOSTemplate 删除 OS 安装模板，返回是否删除成功（不存在返回 false）。
func (s *SQLStore) DeleteOSTemplate(ctx context.Context, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `DELETE FROM os_templates WHERE id=?`, id)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] DeleteOSTemplate 失败 %s: %v", id, err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false
	}
	return n > 0
}

// ============================================================================
// 中间件部署模板：SaveMiddlewareTemplate / ListMiddlewareTemplates / GetMiddlewareTemplate / DeleteMiddlewareTemplate
// ============================================================================

// scanMiddlewareTemplate 从一行扫描出 *MiddlewareTemplate。
func scanMiddlewareTemplate(row rowScanner) *MiddlewareTemplate {
	var t MiddlewareTemplate
	// middleware_templates 除 id/name 外全部可空（migrations/003），tenant_id 为补列。
	// 裸目标扫描遇 NULL 会让整行读不出来——中间件模板清单漏条目。
	var tenantID, typ, version, config sql.NullString
	var createdAt, updatedAt sql.NullTime
	if err := row.Scan(&t.ID, &tenantID, &t.Name, &typ, &version, &config, &createdAt, &updatedAt); err != nil {
		return nil
	}
	t.TenantID, t.Type, t.Version, t.Config = tenantID.String, typ.String, version.String, config.String
	t.CreatedAt, t.UpdatedAt = createdAt.Time, updatedAt.Time
	return &t
}

// middlewareTemplateColumns middleware_templates 表查询的列列表。
const middlewareTemplateColumns = `id, tenant_id, name, type, version, config, created_at, updated_at`

// SaveMiddlewareTemplate 创建或更新中间件部署模板（按 ID 幂等）。
// ID 为空时分配随机 ID；TenantID 为空时归一为 default；
// CreatedAt 为空时填当前时间；UpdatedAt 始终刷新。
func (s *SQLStore) SaveMiddlewareTemplate(ctx context.Context, t *MiddlewareTemplate) error {
	if t == nil {
		return nil
	}
	if t.TenantID == "" {
		t.TenantID = "default"
	}
	now := time.Now().UTC()
	if t.ID == "" {
		t.ID = model.RandMiddlewareTemplateID()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := s.dialect.Upsert(
		"middleware_templates",
		[]string{"id", "tenant_id", "name", "type", "version", "config", "created_at", "updated_at"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"id"},
		[]string{"name", "type", "version", "config", "updated_at"},
	)
	if _, err := s.db.ExecContext(ctx, query,
		t.ID, t.TenantID, t.Name, t.Type, t.Version, t.Config, t.CreatedAt, t.UpdatedAt); err != nil {
		storefail.RecordCtx(ctx, "[store] SaveMiddlewareTemplate 失败: %v", err)
		return fmt.Errorf("middleware template: save: %w", err)
	}
	return nil
}

// ListMiddlewareTemplates 返回中间件部署模板（按创建时间升序）；tenantID 非空时按租户过滤。
func (s *SQLStore) ListMiddlewareTemplates(ctx context.Context, tenantID string) []*MiddlewareTemplate {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := `SELECT ` + middlewareTemplateColumns + ` FROM middleware_templates`
	var args []interface{}
	if tenantID != "" {
		q += ` WHERE tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListMiddlewareTemplates 失败: %v", err)
		return nil
	}
	defer rows.Close()
	out := make([]*MiddlewareTemplate, 0)
	for rows.Next() {
		if t := scanMiddlewareTemplate(rows); t != nil {
			out = append(out, t)
		}
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListMiddlewareTemplates 遍历失败: %v", err)
	}
	return out
}

// GetMiddlewareTemplate 按 ID 返回单个中间件部署模板（不存在返回 nil）。
func (s *SQLStore) GetMiddlewareTemplate(ctx context.Context, id string) *MiddlewareTemplate {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx, `SELECT `+middlewareTemplateColumns+` FROM middleware_templates WHERE id=?`, id)
	return scanMiddlewareTemplate(row)
}

// DeleteMiddlewareTemplate 删除中间件部署模板，返回是否删除成功（不存在返回 false）。
func (s *SQLStore) DeleteMiddlewareTemplate(ctx context.Context, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `DELETE FROM middleware_templates WHERE id=?`, id)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] DeleteMiddlewareTemplate 失败 %s: %v", id, err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false
	}
	return n > 0
}
