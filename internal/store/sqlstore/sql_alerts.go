// sql_alerts.go 实现 SQLStore 的 AlertStore 子接口（告警 + 告警规则 CRUD）。
//
// 涵盖：Alerts/AddAlert/Alert/AckAlert/SilenceAlert/addAlert helper +
// 新增的 CreateAlertRule/ListAlertRules/DeleteAlertRule/scanAlertRule。
//
// 表结构：alerts（告警事件）、alert_rules（sql.go initSchema 中幂等建表）。
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
	"github.com/Levango7/OpsMesh/internal/store/storekit"
)

// scanAlertRule 从一行扫描出 *AlertRule。
func scanAlertRule(row rowScanner) *AlertRule {
	var r AlertRule
	// alert_rules 除 id 外全部可空（migrations/001 未声明 NOT NULL），
	// created_by 更是 M2 补列。裸目标扫描遇 NULL 会让整行读不出来——
	// 告警规则凭空消失，规则引擎随之失效。
	var tenantID, metric, op sql.NullString
	var threshold sql.NullFloat64
	var forDuration sql.NullInt64
	var severity, message sql.NullString
	var enabled sql.NullBool
	var createdAt sql.NullTime
	var createdBy sql.NullString
	if err := row.Scan(&r.ID, &tenantID, &metric, &op, &threshold,
		&forDuration, &severity, &message, &enabled, &createdAt, &createdBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return nil
	}
	r.TenantID, r.Metric, r.Op = tenantID.String, metric.String, op.String
	r.Threshold = threshold.Float64
	r.ForDuration = int(forDuration.Int64)
	r.Severity, r.Message = severity.String, message.String
	r.Enabled = enabled.Bool
	r.CreatedAt = createdAt.Time
	r.CreatedBy = createdBy.String
	return &r
}

// alertRuleColumns alert_rules 表查询的列列表（含 created_by，M2 持久化）。
const alertRuleColumns = `id, tenant_id, metric, op, threshold, for_duration, severity, message, enabled, created_at, created_by`

// CreateAlertRule 创建告警规则：ID 为空时由 store 分配随机 ID；
// TenantID 为空时归一为 default。返回持久化后的规则（含分配的 ID）。
func (s *SQLStore) CreateAlertRule(ctx context.Context, r *AlertRule) *AlertRule {
	if r == nil {
		return nil
	}
	if r.TenantID == "" {
		r.TenantID = "default"
	}
	if r.ID == "" {
		r.ID = storekit.RandAlertRuleID()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	query := s.dialect.Upsert(
		"alert_rules",
		[]string{"id", "tenant_id", "metric", "op", "threshold", "for_duration", "severity", "message", "enabled", "created_at", "created_by"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"id"},
		[]string{"tenant_id", "metric", "op", "threshold", "for_duration", "severity", "message", "enabled", "created_by"},
	)
	if _, err := s.db.ExecContext(ctx, query,
		r.ID, r.TenantID, r.Metric, r.Op, r.Threshold, r.ForDuration, r.Severity, r.Message,
		boolToInt(r.Enabled), r.CreatedAt, nullString(r.CreatedBy)); err != nil {
		storefail.RecordCtx(ctx, "[store] CreateAlertRule 失败: %v", err)
		return nil
	}
	cp := *r
	return &cp
}

// ListAlertRules 返回告警规则；tenantID 非空时按租户过滤。按创建时间升序返回。
func (s *SQLStore) ListAlertRules(ctx context.Context, tenantID string) []*AlertRule {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := `SELECT ` + alertRuleColumns + ` FROM alert_rules`
	var args []interface{}
	if tenantID != "" {
		q += ` WHERE tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] ListAlertRules 失败: %v", err)
		return nil
	}
	defer rows.Close()
	out := make([]*AlertRule, 0)
	for rows.Next() {
		if r := scanAlertRule(rows); r != nil {
			out = append(out, r)
		}
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] ListAlertRules 遍历失败: %v", err)
	}
	return out
}

// DeleteAlertRule 删除告警规则，按 tenantID 校验归属，不存在或越权返回 false。
func (s *SQLStore) DeleteAlertRule(ctx context.Context, id, tenantID string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id=? AND tenant_id=?`, id, tenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] DeleteAlertRule 失败 %s: %v", id, err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false
	}
	return n > 0
}

func (s *SQLStore) addAlert(ctx context.Context, a *proto.Alert) {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.Status == "" {
		a.Status = proto.AlertStatusFiring
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO alerts (tenant_id, device_id, agent_id, severity, message, created_at, alert_id, status, acknowledged_by, silenced_until, comment, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nullString(a.TenantID), nullString(a.DeviceID), nullString(a.AgentID),
		nullString(a.Severity), nullString(a.Message), nullTime(a.CreatedAt),
		nullString(a.AlertID), nullString(a.Status), nullString(a.AcknowledgedBy),
		nullTime(a.SilencedUntil), nullString(a.Comment), nullTime(a.UpdatedAt)); err != nil {
		storefail.RecordCtx(ctx, "[store] addAlert 失败: %v", err)
	}
}

// Snapshot 返回 segment -> 设备列表（SELECT devices GROUP BY segment 在应用层分组）。

func (s *SQLStore) Alerts(ctx context.Context, tenantID string) []*proto.Alert {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	q := `SELECT tenant_id, device_id, agent_id, severity, message, created_at, alert_id, status, acknowledged_by, silenced_until, comment, updated_at FROM alerts`
	var args []interface{}
	if tenantID != "" {
		q += ` WHERE tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] Alerts 查询失败: %v", err)
		return nil
	}
	defer rows.Close()
	var out []*proto.Alert
	for rows.Next() {
		var a proto.Alert
		// 表里**每一列**都可空（migrations/001_initial.sql:134-148 没有一列带 NOT NULL），
		// 写入侧又统一走 nullString()/nullTime()（零值 ⇒ NULL）。silenced_until 尤其如此——
		// 没被静默过的告警它就是 NULL。用值类型直接扫 NULL 会让整行 Scan 失败，而本函数对
		// 失败行是 `continue`，所以症状不是报错而是"告警列表凭空变空"：
		// 真机 MySQL 实测 1844 次 `Alerts 扫描失败`、接口返回 0 条（v0.11.0，2026-10-02）。
		var tenantID, deviceID, agentID, severity, message sql.NullString
		var createdAt, silencedUntil, updatedAt sql.NullTime
		var alertID, status, ackBy, comment sql.NullString
		if err := rows.Scan(&tenantID, &deviceID, &agentID, &severity, &message, &createdAt,
			&alertID, &status, &ackBy, &silencedUntil, &comment, &updatedAt); err != nil {
			storefail.RecordCtx(ctx, "[store] Alerts 扫描失败: %v", err)
			continue
		}
		a.TenantID = tenantID.String
		a.DeviceID = deviceID.String
		a.AgentID = agentID.String
		a.Severity = severity.String
		a.Message = message.String
		a.CreatedAt = createdAt.Time
		a.AlertID = alertID.String
		a.Status = status.String
		a.AcknowledgedBy = ackBy.String
		a.SilencedUntil = silencedUntil.Time
		a.Comment = comment.String
		a.UpdatedAt = updatedAt.Time
		out = append(out, &a)
	}
	if err := rows.Err(); err != nil {
		storefail.RecordCtx(ctx, "[store] Alerts 遍历失败: %v", err)
	}
	return out
}

// AddAlert 记录一条告警（M7）。

func (s *SQLStore) AddAlert(ctx context.Context, a *proto.Alert) {
	s.addAlert(context.Background(), a)
}

// Alert 按 alertID 返回单条告警（M7；供 ack/silence 定位）。

func (s *SQLStore) Alert(ctx context.Context, id string) *proto.Alert {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx,
		`SELECT tenant_id, device_id, agent_id, severity, message, created_at, alert_id, status, acknowledged_by, silenced_until, comment, updated_at FROM alerts WHERE alert_id=?`,
		id)
	var a proto.Alert
	// 同 Alerts()：alerts 全列可空，读侧必须逐列用 Null*，否则单条查询在 NULL 上行上
	// 直接返回 nil（表现是"确认/静默告警点了没反应"）。
	var tenantID, deviceID, agentID, severity, message sql.NullString
	var createdAt, silencedUntil, updatedAt sql.NullTime
	var alertID, status, ackBy, comment sql.NullString
	if err := row.Scan(&tenantID, &deviceID, &agentID, &severity, &message, &createdAt,
		&alertID, &status, &ackBy, &silencedUntil, &comment, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = model.ErrNotFound
		}
		if !errors.Is(err, model.ErrNotFound) {
			storefail.RecordCtx(ctx, "[store] Alert 查询失败: %v", err)
		}
		return nil
	}
	a.TenantID = tenantID.String
	a.DeviceID = deviceID.String
	a.AgentID = agentID.String
	a.Severity = severity.String
	a.Message = message.String
	a.CreatedAt = createdAt.Time
	a.AlertID = alertID.String
	a.Status = status.String
	a.AcknowledgedBy = ackBy.String
	a.SilencedUntil = silencedUntil.Time
	a.Comment = comment.String
	a.UpdatedAt = updatedAt.Time
	return &a
}

// AckAlert 确认告警（M7）；tenantID 非空时校验归属，越权返回 false。

func (s *SQLStore) AckAlert(ctx context.Context, id, tenantID, by string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx,
		`UPDATE alerts SET status=?, acknowledged_by=?, updated_at=? WHERE alert_id=? AND (tenant_id=? OR ?='')`,
		proto.AlertStatusAcknowledged, by, time.Now().UTC(), id, tenantID, tenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] AckAlert 失败: %v", err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false
	}
	return n > 0
}

// SilenceAlert 静默告警（M7）；until 为零值默认静默 24h；tenantID 非空时校验归属，越权返回 false。

func (s *SQLStore) SilenceAlert(ctx context.Context, id, tenantID, by string, until time.Time, comment string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if until.IsZero() {
		until = time.Now().UTC().Add(24 * time.Hour)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE alerts SET status=?, acknowledged_by=?, silenced_until=?, comment=?, updated_at=? WHERE alert_id=? AND (tenant_id=? OR ?='')`,
		proto.AlertStatusSilenced, by, until, comment, time.Now().UTC(), id, tenantID, tenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[store] SilenceAlert 失败: %v", err)
		return false
	}
	n, rowsErr := res.RowsAffected()
	if rowsErr != nil {
		return false
	}
	return n > 0
}

// Audit 记录一条审计事件（等保三级：操作 100% 留痕）。
