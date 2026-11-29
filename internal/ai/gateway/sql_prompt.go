package aigateway

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/aiutil"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// SQLPromptTemplateStore 是提示词模板的 SQL 实现，所有读取错误均可向调用方传播。
type SQLPromptTemplateStore struct {
	db      *sql.DB
	dialect sqlstore.Dialect
}

func NewSQLPromptTemplateStore(s *sqlstore.SQLStore) *SQLPromptTemplateStore {
	if s == nil {
		return &SQLPromptTemplateStore{}
	}
	return &SQLPromptTemplateStore{db: s.DB(), dialect: s.Dialect()}
}

var _ PromptStore = (*SQLPromptTemplateStore)(nil)

func promptStoreError(tenant, op string, err error) error {
	storefail.Record("[store] Prompt %s 失败 (tenant=%s): %v", op, tenant, err)
	return err
}

func scanPromptTemplate(scanner interface{ Scan(...interface{}) error }, tenant string) (*PromptTemplate, error) {
	var t PromptTemplate
	var description, category, variablesJSON, metadataJSON sql.NullString
	var createdAt, updatedAt time.Time
	err := scanner.Scan(&t.ID, &t.Name, &description, &category, &t.Content, &variablesJSON,
		&t.Version, &metadataJSON, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	t.TenantID = tenant
	t.Description = description.String
	t.Category = category.String
	if err := aiutil.JSONUnmarshal(variablesJSON.String, &t.Variables); err != nil {
		return nil, err
	}
	if err := aiutil.JSONUnmarshal(metadataJSON.String, &t.Metadata); err != nil {
		return nil, err
	}
	t.CreatedAt = createdAt
	t.UpdatedAt = updatedAt
	return &t, nil
}

func (s *SQLPromptTemplateStore) Create(ctx context.Context, tmpl *PromptTemplate) (*PromptTemplate, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	if tmpl == nil || tmpl.ID == "" {
		return nil, ErrPromptTemplateRequired
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var exists int
	if err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM prompt_templates WHERE tenant_id=? AND id=?`), tenant, tmpl.ID).Scan(&exists); err != nil {
		return nil, promptStoreError(tenant, "Create", err)
	}
	if exists > 0 {
		return nil, fmt.Errorf("template %s already exists: %w", tmpl.ID, ErrPromptTemplateExists)
	}
	cp := *tmpl
	cp.Variables = append([]string(nil), tmpl.Variables...)
	if tmpl.Metadata != nil {
		cp.Metadata = make(map[string]string, len(tmpl.Metadata))
		for k, v := range tmpl.Metadata {
			cp.Metadata[k] = v
		}
	}
	variables, err := aiutil.JSONMarshal(cp.Variables)
	if err != nil {
		return nil, err
	}
	metadata, err := aiutil.JSONMarshal(cp.Metadata)
	if err != nil {
		return nil, err
	}
	now := aiutil.NowUTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	cp.Version = 1
	cp.TenantID = tenant
	if _, err := s.db.ExecContext(ctx, aiutil.SQL(s.dialect,
		`INSERT INTO prompt_templates (tenant_id, id, name, description, category, content, variables_json, version, metadata_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		tenant, cp.ID, cp.Name, cp.Description, cp.Category, cp.Content, variables, cp.Version, metadata, now, now); err != nil {
		// 预检与插入之间的并发重复也映射为稳定的存在错误；其他 DB 故障原样上抛。
		if checkErr := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM prompt_templates WHERE tenant_id=? AND id=?`), tenant, cp.ID).Scan(&exists); checkErr == nil && exists > 0 {
			return nil, fmt.Errorf("template %s already exists: %w", cp.ID, ErrPromptTemplateExists)
		}
		return nil, promptStoreError(tenant, "Create", err)
	}
	return &cp, nil
}

func (s *SQLPromptTemplateStore) Get(ctx context.Context, id string) (*PromptTemplate, bool, error) {
	if s.db == nil {
		return nil, false, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	t, err := scanPromptTemplate(s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect,
		`SELECT id, name, description, category, content, variables_json, version, metadata_json, created_at, updated_at FROM prompt_templates WHERE tenant_id=? AND id=?`),
		tenant, id), tenant)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, promptStoreError(tenant, "Get", err)
	}
	return t, true, nil
}

func (s *SQLPromptTemplateStore) List(ctx context.Context, category string) ([]*PromptTemplate, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := `SELECT id, name, description, category, content, variables_json, version, metadata_json, created_at, updated_at FROM prompt_templates WHERE tenant_id=?`
	args := []interface{}{tenant}
	if category != "" {
		query += ` AND category=?`
		args = append(args, category)
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.QueryContext(ctx, aiutil.SQL(s.dialect, query), args...) //nolint:gosec // 固定 SQL 片段，所有业务值均参数化
	if err != nil {
		return nil, promptStoreError(tenant, "List", err)
	}
	defer rows.Close()
	out := make([]*PromptTemplate, 0)
	for rows.Next() {
		t, err := scanPromptTemplate(rows, tenant)
		if err != nil {
			return nil, promptStoreError(tenant, "List", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, promptStoreError(tenant, "List", err)
	}
	return out, nil
}

func (s *SQLPromptTemplateStore) Update(ctx context.Context, id string, content string, variables []string) (*PromptTemplate, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	variablesJSON, err := aiutil.JSONMarshal(variables)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, aiutil.SQL(s.dialect,
		`UPDATE prompt_templates SET content=?, variables_json=?, version=version+1, updated_at=? WHERE tenant_id=? AND id=?`),
		content, variablesJSON, aiutil.NowUTC(), tenant, id)
	if err != nil {
		return nil, promptStoreError(tenant, "Update", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, promptStoreError(tenant, "Update", err)
	}
	if n == 0 {
		return nil, fmt.Errorf("template %s not found: %w", id, ErrPromptTemplateNotFound)
	}
	t, ok, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("template %s not found: %w", id, ErrPromptTemplateNotFound)
	}
	return t, nil
}

func (s *SQLPromptTemplateStore) Delete(ctx context.Context, id string) (bool, error) {
	if s.db == nil {
		return false, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, aiutil.SQL(s.dialect, `DELETE FROM prompt_templates WHERE tenant_id=? AND id=?`), tenant, id)
	if err != nil {
		return false, promptStoreError(tenant, "Delete", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, promptStoreError(tenant, "Delete", err)
	}
	return n > 0, nil
}
