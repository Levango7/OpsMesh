// multi_schema_task_record.go MultiSchemaStore 对 TaskRecordStore 的实现（TD-60 task 域 R6）。
//
// 委派模式与 multi_schema_gateway_route.go 一致：记录是**租户级**资源，
// 用记录自带的 TenantID 路由到该租户的后端实现，不引入二次语义。
package multischema

import "context"

// GetTaskRecord 按租户 + kind + ID 取记录。
func (m *MultiSchemaStore) GetTaskRecord(ctx context.Context, tenantID, kind, id string) *TaskRecord {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.GetTaskRecord(ctx, tenantID, kind, id)
}

// SaveTaskRecord 幂等 upsert（用记录自带的 TenantID 路由）。
func (m *MultiSchemaStore) SaveTaskRecord(ctx context.Context, rec *TaskRecord) error {
	if rec == nil {
		return nil
	}
	if rec.TenantID == "" {
		rec.TenantID = "default"
	}
	s, err := m.storeFor(rec.TenantID)
	if err != nil {
		return err
	}
	return s.SaveTaskRecord(ctx, rec)
}

// ListTaskRecords 返回指定 kind 的全部记录：聚合所有已创建租户后端的结果。
func (m *MultiSchemaStore) ListTaskRecords(ctx context.Context, kind string) ([]*TaskRecord, error) {
	var out []*TaskRecord
	for _, s := range m.allStores() {
		recs, err := s.ListTaskRecords(ctx, kind)
		if err != nil {
			continue
		}
		out = append(out, recs...)
	}
	return out, nil
}
