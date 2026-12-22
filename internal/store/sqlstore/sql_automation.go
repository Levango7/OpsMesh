package sqlstore

// sql_automation.go 实现 SQLStore 的 AutomationStore 子接口（Phase 4 自动化闭环，生产就绪）。
//
// 表结构：
//   - automation_rules（id PK + tenant_id + name + description + trigger_type +
//     trigger_params JSON + actions JSON + enabled TINYINT(1) + created_at + updated_at）；
//   - automation_executions（id PK + tenant_id + rule_id + rule_name + status +
//     detail + started_at + ended_at 可空）。
// 迁移文件 migrations/013_p4_automation_network.sql 幂等建表。
//
// 设计要点（与 sql_secret.go / sql_k8s.go 风格一致）：
//   - JSON 列 trigger_params（map[string]string）+ actions（[]AutomationAction）用
//     encoding/json Marshal/Unmarshal 序列化为 TEXT；空值存空串，读取时空串跳过 Unmarshal；
//   - bool 列 enabled 用 TINYINT(1)，写入 0/1，读取扫描到 int 后转换；
//   - 可空 ended_at 用 sql.NullTime 处理；
//   - 租户隔离：Get/Update/Delete/Enable/Disable 均 WHERE id=? AND tenant_id=?，
//     List 均 WHERE tenant_id=?；
//   - ID 生成复用 memory_automation.go 的 randAutomationRuleID/randAutomationExecID；
//   - 接口签名无 error 返回值，SQL 错误时 log.Printf + 返回零值（nil/false/空 slice）；
//   - 全部查询使用 context.Background() + ? 占位符。

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// scanAutomationRule 从一行扫描出 *AutomationRule。
// 列顺序：id, tenant_id, name, description, trigger_type, trigger_params, actions,
//
//	enabled, created_at, updated_at。
func scanAutomationRule(row rowScanner) *AutomationRule {
	var r AutomationRule
	// automation_rules 的 description/trigger_params/actions 均可空（migrations/013）；
	// 未配触发参数或未配动作的规则是合法状态。裸目标扫描遇 NULL 会让整行读不出来，
	// 症状是「自动化规则凭空消失」，且 enabled/时间列在其后跟着一起丢。
	var description sql.NullString
	var triggerParamsJSON, actionsJSON []byte
	var enabled int
	var createdAt, updatedAt time.Time
	if err := row.Scan(
		&r.ID, &r.TenantID, &r.Name, &description, &r.TriggerType,
		&triggerParamsJSON, &actionsJSON, &enabled, &createdAt, &updatedAt,
	); err != nil {
		return nil
	}
	r.Description = description.String
	r.Enabled = enabled != 0
	r.CreatedAt = createdAt
	r.UpdatedAt = updatedAt
	if len(triggerParamsJSON) > 0 {
		var tp map[string]string
		if err := json.Unmarshal(triggerParamsJSON, &tp); err == nil {
			r.TriggerParams = tp
		}
	}
	if len(actionsJSON) > 0 {
		var acts []AutomationAction
		if err := json.Unmarshal(actionsJSON, &acts); err == nil {
			r.Actions = acts
		}
	}
	return &r
}

// marshalTriggerParams 将 triggerParams map 序列化为 JSON 字节（nil 时返回空字串）。
func marshalTriggerParams(m map[string]string) []byte {
	if m == nil {
		return []byte{}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return []byte{}
	}
	return b
}

// marshalActions 将 actions 切片序列化为 JSON 字节（nil 时返回空字串）。
func marshalActions(acts []AutomationAction) []byte {
	if acts == nil {
		return []byte{}
	}
	b, err := json.Marshal(acts)
	if err != nil {
		return []byte{}
	}
	return b
}

// CreateAutomationRule 创建自动化规则（ID 为空时分配随机 ID）。
// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
func (s *SQLStore) CreateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) *AutomationRule {
	if r == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	r.TenantID = tenantID
	if r.ID == "" {
		r.ID = model.RandAutomationRuleID()
	}
	now := time.Now().UTC()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = now
	}
	r.UpdatedAt = now
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	query := s.dialect.Upsert(
		"automation_rules",
		[]string{"id", "tenant_id", "name", "description", "trigger_type", "trigger_params", "actions", "enabled", "created_at", "updated_at"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"id"},
		[]string{"name", "description", "trigger_type", "trigger_params", "actions", "enabled", "updated_at"},
	)
	if _, err := s.db.ExecContext(context.Background(), query,
		r.ID, r.TenantID, r.Name, r.Description, r.TriggerType,
		marshalTriggerParams(r.TriggerParams), marshalActions(r.Actions),
		enabled, r.CreatedAt, r.UpdatedAt); err != nil {
		storefail.RecordCtx(ctx, "[store] CreateAutomationRule 插入失败 (tenant=%s id=%s): %v", tenantID, r.ID, err)
		return nil
	}
	return r
}

// GetAutomationRule 按 (tenantID, id) 返回单个规则（不存在返回 (nil, false)）。
func (s *SQLStore) GetAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	row := s.db.QueryRowContext(context.Background(),
		`SELECT id, tenant_id, name, description, trigger_type, trigger_params, actions,
		         enabled, created_at, updated_at
		   FROM automation_rules WHERE id=? AND tenant_id=?`, id, tenantID)
	r := scanAutomationRule(row)
	if r == nil {
		return nil, false
	}
	return r, true
}

// ListAutomationRules 返回指定租户的全部规则（按创建时间降序）。
func (s *SQLStore) ListAutomationRules(ctx context.Context, tenantID string) []*AutomationRule {
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT id, tenant_id, name, description, trigger_type, trigger_params, actions,
		         enabled, created_at, updated_at
		   FROM automation_rules WHERE tenant_id=? ORDER BY created_at DESC`, tenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListAutomationRules 查询失败 (tenant=%s): %v", tenantID, err)
		return []*AutomationRule{}
	}
	defer rows.Close()
	out := make([]*AutomationRule, 0)
	for rows.Next() {
		if r := scanAutomationRule(rows); r != nil {
			out = append(out, r)
		}
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListAutomationRules 遍历失败: %v", err)
	}
	return out
}

// UpdateAutomationRule 更新规则（按 r.ID 定位，校验 tenantID 归属）。
// 不存在或越权返回 (nil, false)。CreatedAt 保留原值，UpdatedAt 置 now。
func (s *SQLStore) UpdateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) (*AutomationRule, bool) {
	if r == nil || r.ID == "" {
		return nil, false
	}
	existing, ok := s.GetAutomationRule(ctx, tenantID, r.ID)
	if !ok {
		return nil, false
	}
	r.TenantID = existing.TenantID
	r.CreatedAt = existing.CreatedAt
	r.UpdatedAt = time.Now().UTC()
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	if _, err := s.db.ExecContext(context.Background(),
		`UPDATE automation_rules SET
		   name=?, description=?, trigger_type=?, trigger_params=?, actions=?,
		   enabled=?, updated_at=?
		 WHERE id=? AND tenant_id=?`,
		r.Name, r.Description, r.TriggerType,
		marshalTriggerParams(r.TriggerParams), marshalActions(r.Actions),
		enabled, r.UpdatedAt, r.ID, tenantID); err != nil {
		storefail.RecordCtx(ctx, "[store] UpdateAutomationRule 更新失败 (tenant=%s id=%s): %v", tenantID, r.ID, err)
		return nil, false
	}
	return r, true
}

// DeleteAutomationRule 删除规则，返回是否删除成功（不存在或租户不匹配返回 false）。
func (s *SQLStore) DeleteAutomationRule(ctx context.Context, tenantID, id string) bool {
	res, err := s.db.ExecContext(context.Background(),
		`DELETE FROM automation_rules WHERE id=? AND tenant_id=?`, id, tenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] DeleteAutomationRule 失败 (tenant=%s id=%s): %v", tenantID, id, err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		storefail.RecordCtx(ctx, "[store] DeleteAutomationRule RowsAffected 失败 (tenant=%s id=%s): %v", tenantID, id, rowsErr)
		return false
	}
	return n > 0
}

// EnableAutomationRule 启用规则（置 enabled=1 + updated_at=now）。
// 不存在或越权返回 (nil, false)。返回更新后的规则。
func (s *SQLStore) EnableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	return s.toggleAutomationRule(tenantID, id, true)
}

// DisableAutomationRule 禁用规则（置 enabled=0 + updated_at=now）。
// 不存在或越权返回 (nil, false)。返回更新后的规则。
func (s *SQLStore) DisableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	return s.toggleAutomationRule(tenantID, id, false)
}

// toggleAutomationRule 切换规则启用状态（enabled=1/0），并返回更新后的规则。
func (s *SQLStore) toggleAutomationRule(tenantID, id string, enable bool) (*AutomationRule, bool) {
	enabled := 0
	if enable {
		enabled = 1
	}
	now := time.Now().UTC()
	if _, err := s.db.ExecContext(context.Background(),
		`UPDATE automation_rules SET enabled=?, updated_at=? WHERE id=? AND tenant_id=?`,
		enabled, now, id, tenantID); err != nil {
		storefail.Record("[store] toggleAutomationRule 更新失败 (tenant=%s id=%s enable=%v): %v",
			tenantID, id, enable, err)
		return nil, false
	}
	return s.GetAutomationRule(context.Background(), tenantID, id)
}

// scanAutomationExecution 从一行扫描出 *AutomationExecution。
// 列顺序：id, tenant_id, rule_id, rule_name, status, detail, started_at, ended_at。
func scanAutomationExecution(row rowScanner) *AutomationExecution {
	var e AutomationExecution
	var startedAt time.Time
	var endedAt sql.NullTime
	// rule_name / detail 在 013 建表时未声明 NOT NULL：NULL 扫进裸 string 会让整行读不出来，
	// 而本 helper 出错是 `return nil` —— 症状是"执行记录凭空消失"而不是报错。
	// 当前写侧原样入库（空串写成 ''），所以这是**潜伏**缺陷；但人工改数、外部导入
	// 或将来改用 nullString() 都会立刻触发，按门禁口径一并收口。
	var ruleName, detail sql.NullString
	if err := row.Scan(
		&e.ID, &e.TenantID, &e.RuleID, &ruleName, &e.Status, &detail, &startedAt, &endedAt,
	); err != nil {
		return nil
	}
	e.RuleName, e.Detail = ruleName.String, detail.String
	e.StartedAt = startedAt
	if endedAt.Valid {
		t := endedAt.Time
		e.EndedAt = &t
	}
	return &e
}

// CreateAutomationExecution 创建执行记录（ID 为空时分配随机 ID）。
// TenantID 为空时归一为 default。Status 空时默认 pending；StartedAt 零值填 now。
func (s *SQLStore) CreateAutomationExecution(ctx context.Context, tenantID string, e *AutomationExecution) *AutomationExecution {
	if e == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	e.TenantID = tenantID
	if e.ID == "" {
		e.ID = model.RandAutomationExecID()
	}
	if e.Status == "" {
		e.Status = "pending"
	}
	if e.StartedAt.IsZero() {
		e.StartedAt = time.Now().UTC()
	}
	var endedAt interface{}
	if e.EndedAt != nil {
		endedAt = *e.EndedAt
	} else {
		endedAt = nil
	}
	query := s.dialect.Upsert(
		"automation_executions",
		[]string{"id", "tenant_id", "rule_id", "rule_name", "status", "detail", "started_at", "ended_at"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"id"},
		[]string{"rule_id", "rule_name", "status", "detail", "started_at", "ended_at"},
	)
	if _, err := s.db.ExecContext(context.Background(), query,
		e.ID, e.TenantID, e.RuleID, e.RuleName, e.Status, e.Detail, e.StartedAt, endedAt); err != nil {
		storefail.RecordCtx(ctx, "[store] CreateAutomationExecution 插入失败 (tenant=%s id=%s): %v", tenantID, e.ID, err)
		return nil
	}
	return e
}

// GetAutomationExecution 按 (tenantID, id) 返回单条执行记录（不存在返回 (nil, false)）。
func (s *SQLStore) GetAutomationExecution(ctx context.Context, tenantID, id string) (*AutomationExecution, bool) {
	row := s.db.QueryRowContext(context.Background(),
		`SELECT id, tenant_id, rule_id, rule_name, status, detail, started_at, ended_at
		   FROM automation_executions WHERE id=? AND tenant_id=?`, id, tenantID)
	e := scanAutomationExecution(row)
	if e == nil {
		return nil, false
	}
	return e, true
}

// ListAutomationExecutions 返回指定租户的执行记录列表（按 started_at DESC）。
// limit > 0 时加 LIMIT ?；limit <= 0 时返回全部。
func (s *SQLStore) ListAutomationExecutions(ctx context.Context, tenantID string, limit int) []*AutomationExecution {
	var (
		rows *sql.Rows
		err  error
	)
	if limit > 0 {
		rows, err = s.db.QueryContext(context.Background(),
			`SELECT id, tenant_id, rule_id, rule_name, status, detail, started_at, ended_at
			   FROM automation_executions WHERE tenant_id=? ORDER BY started_at DESC LIMIT ?`,
			tenantID, limit)
	} else {
		rows, err = s.db.QueryContext(context.Background(),
			`SELECT id, tenant_id, rule_id, rule_name, status, detail, started_at, ended_at
			   FROM automation_executions WHERE tenant_id=? ORDER BY started_at DESC`,
			tenantID)
	}
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListAutomationExecutions 查询失败 (tenant=%s limit=%d): %v", tenantID, limit, err)
		return []*AutomationExecution{}
	}
	defer rows.Close()
	out := make([]*AutomationExecution, 0)
	for rows.Next() {
		if e := scanAutomationExecution(rows); e != nil {
			out = append(out, e)
		}
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListAutomationExecutions 遍历失败: %v", err)
	}
	return out
}
