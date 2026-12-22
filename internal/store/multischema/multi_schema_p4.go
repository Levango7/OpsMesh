package multischema

import "context"

// multi_schema_p4.go MultiSchemaStore 对 Phase 4 两个新接口（NetworkStore / AutomationStore）的委托实现。
//
// MultiSchemaStore 按 tenantID 路由到 per-tenant Store（SQLStore 或测试 mock），
// 各方法委托给底层 store。新接口方法签名与 MemoryStore/SQLStore 一致，
// 仅在路由层做租户隔离分发。
//
// 设计要点（与 multi_schema_p2.go 风格一致）：
//   - 带 tenantID 参数的方法直接用 storeFor(tenantID) 路由。
//   - 路由失败返回零值（nil/false），与现有方法风格一致。

// ============================================================================
// NetworkStore 实现（8 方法）
// ============================================================================

// CreateNetworkDevice 创建网络设备：用参数 tenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) CreateNetworkDevice(ctx context.Context, tenantID string, d *NetworkDevice) *NetworkDevice {
	if d == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateNetworkDevice(ctx, tenantID, d)
}

// GetNetworkDevice 按 (tenantID, id) 返回单个网络设备：用 tenantID 路由。
func (m *MultiSchemaStore) GetNetworkDevice(ctx context.Context, tenantID, id string) (*NetworkDevice, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetNetworkDevice(ctx, tenantID, id)
}

// ListNetworkDevices 返回指定租户的全部网络设备：用 tenantID 路由。
func (m *MultiSchemaStore) ListNetworkDevices(ctx context.Context, tenantID string) []*NetworkDevice {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListNetworkDevices(ctx, tenantID)
}

// UpdateNetworkDevice 更新网络设备：用 tenantID 路由。
func (m *MultiSchemaStore) UpdateNetworkDevice(ctx context.Context, tenantID string, d *NetworkDevice) (*NetworkDevice, bool) {
	if d == nil {
		return nil, false
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.UpdateNetworkDevice(ctx, tenantID, d)
}

// DeleteNetworkDevice 删除网络设备：用 tenantID 路由。
func (m *MultiSchemaStore) DeleteNetworkDevice(ctx context.Context, tenantID, id string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteNetworkDevice(ctx, tenantID, id)
}

// StoreNetworkMetrics 存储网络设备监控指标：按 deviceID 查找所属租户后路由。
func (m *MultiSchemaStore) StoreNetworkMetrics(ctx context.Context, deviceID string, metrics *NetworkMetrics) {
	if deviceID == "" || metrics == nil {
		return
	}
	tenant := m.lookupDeviceTenant(deviceID)
	s, err := m.storeFor(tenant)
	if err != nil {
		return
	}
	s.StoreNetworkMetrics(ctx, deviceID, metrics)
}

// GetNetworkMetrics 返回网络设备最近一次监控指标：按 deviceID 查找所属租户后路由。
func (m *MultiSchemaStore) GetNetworkMetrics(ctx context.Context, deviceID string) *NetworkMetrics {
	tenant := m.lookupDeviceTenant(deviceID)
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.GetNetworkMetrics(ctx, deviceID)
}

// UpdateNetworkConfig 下发网络配置：用 tenantID 路由。
func (m *MultiSchemaStore) UpdateNetworkConfig(ctx context.Context, tenantID, id, config string) (*NetworkDevice, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.UpdateNetworkConfig(ctx, tenantID, id, config)
}

// ============================================================================
// AutomationStore 实现（10 方法）
// ============================================================================

// CreateAutomationRule 创建自动化规则：用参数 tenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) CreateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) *AutomationRule {
	if r == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateAutomationRule(ctx, tenantID, r)
}

// GetAutomationRule 按 (tenantID, id) 返回单个规则：用 tenantID 路由。
func (m *MultiSchemaStore) GetAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetAutomationRule(ctx, tenantID, id)
}

// ListAutomationRules 返回指定租户的全部规则：用 tenantID 路由。
func (m *MultiSchemaStore) ListAutomationRules(ctx context.Context, tenantID string) []*AutomationRule {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListAutomationRules(ctx, tenantID)
}

// UpdateAutomationRule 更新规则：用 tenantID 路由。
func (m *MultiSchemaStore) UpdateAutomationRule(ctx context.Context, tenantID string, r *AutomationRule) (*AutomationRule, bool) {
	if r == nil {
		return nil, false
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.UpdateAutomationRule(ctx, tenantID, r)
}

// DeleteAutomationRule 删除规则：用 tenantID 路由。
func (m *MultiSchemaStore) DeleteAutomationRule(ctx context.Context, tenantID, id string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteAutomationRule(ctx, tenantID, id)
}

// EnableAutomationRule 启用规则：用 tenantID 路由。
func (m *MultiSchemaStore) EnableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.EnableAutomationRule(ctx, tenantID, id)
}

// DisableAutomationRule 禁用规则：用 tenantID 路由。
func (m *MultiSchemaStore) DisableAutomationRule(ctx context.Context, tenantID, id string) (*AutomationRule, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.DisableAutomationRule(ctx, tenantID, id)
}

// CreateAutomationExecution 创建执行记录：用参数 tenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) CreateAutomationExecution(ctx context.Context, tenantID string, e *AutomationExecution) *AutomationExecution {
	if e == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateAutomationExecution(ctx, tenantID, e)
}

// GetAutomationExecution 按 (tenantID, id) 返回单条执行记录：用 tenantID 路由。
func (m *MultiSchemaStore) GetAutomationExecution(ctx context.Context, tenantID, id string) (*AutomationExecution, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetAutomationExecution(ctx, tenantID, id)
}

// ListAutomationExecutions 返回指定租户的执行记录列表：用 tenantID 路由。
func (m *MultiSchemaStore) ListAutomationExecutions(ctx context.Context, tenantID string, limit int) []*AutomationExecution {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListAutomationExecutions(ctx, tenantID, limit)
}
