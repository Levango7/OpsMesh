package multischema

import (
	"context"
	"time"
)

// multi_schema_p03.go MultiSchemaStore 对 P0.3 三个新接口的委托实现。
//
// MultiSchemaStore 按 tenantID 路由到 per-tenant Store（SQLStore 或测试 mock），
// 各方法委托给底层 store。新接口方法签名与 MemoryStore/SQLStore 一致，
// 仅在路由层做租户隔离分发。
//
// 设计要点：
//   - 带 tenantID 参数的方法直接用 storeFor(tenantID) 路由。
//   - RegisterService(inst) 用 inst.TenantID 路由（空串归一为 default）。
//   - SetConfig(item) 用 item.TenantID 路由（空串归一为 default）。
//   - SetSecret(item, tenantID) 用参数 tenantID 路由。
//   - 路由失败返回零值（nil/false），与现有方法风格一致。

// ============================================================================
// ServiceDiscoveryStore 实现（6 方法）
// ============================================================================

// RegisterService 注册服务实例：用 inst.TenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) RegisterService(ctx context.Context, inst *ServiceInstance) *ServiceInstance {
	if inst == nil {
		return nil
	}
	if inst.TenantID == "" {
		inst.TenantID = "default"
	}
	s, err := m.storeFor(inst.TenantID)
	if err != nil {
		return nil
	}
	return s.RegisterService(ctx, inst)
}

// DeregisterService 反注册服务实例：用 tenantID 路由。
func (m *MultiSchemaStore) DeregisterService(ctx context.Context, tenantID, serviceID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeregisterService(ctx, tenantID, serviceID)
}

// ServiceInstances 返回指定服务名下的全部实例：用 tenantID 路由。
func (m *MultiSchemaStore) ServiceInstances(ctx context.Context, tenantID, serviceName string) []*ServiceInstance {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ServiceInstances(ctx, tenantID, serviceName)
}

// AllServices 返回全部服务实例：用 tenantID 路由。
func (m *MultiSchemaStore) AllServices(ctx context.Context, tenantID string) []*ServiceInstance {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.AllServices(ctx, tenantID)
}

// HeartbeatService 服务实例心跳：用 tenantID 路由。
func (m *MultiSchemaStore) HeartbeatService(ctx context.Context, tenantID, serviceID, status string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.HeartbeatService(ctx, tenantID, serviceID, status)
}

// StaleServices 返回过期实例：用 tenantID 路由。
func (m *MultiSchemaStore) StaleServices(ctx context.Context, tenantID string, maxAge time.Duration) []*ServiceInstance {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.StaleServices(ctx, tenantID, maxAge)
}

// ============================================================================
// ConfigStore 实现（6 方法）
// ============================================================================

// GetConfig 按 (tenantID, key) 返回配置项：用 tenantID 路由。
func (m *MultiSchemaStore) GetConfig(ctx context.Context, tenantID, key string) (*ConfigItem, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetConfig(ctx, tenantID, key)
}

// SetConfig 写入/更新配置：用 item.TenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) SetConfig(ctx context.Context, item *ConfigItem) *ConfigItem {
	if item == nil {
		return nil
	}
	if item.TenantID == "" {
		item.TenantID = "default"
	}
	s, err := m.storeFor(item.TenantID)
	if err != nil {
		return nil
	}
	return s.SetConfig(ctx, item)
}

// DeleteConfig 删除配置：用 tenantID 路由。
func (m *MultiSchemaStore) DeleteConfig(ctx context.Context, tenantID, key string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteConfig(ctx, tenantID, key)
}

// ListConfigs 列出指定租户的全部配置：用 tenantID 路由。
func (m *MultiSchemaStore) ListConfigs(ctx context.Context, tenantID string) []*ConfigItem {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListConfigs(ctx, tenantID)
}

// ConfigHistory 返回版本历史：用 tenantID 路由。
func (m *MultiSchemaStore) ConfigHistory(ctx context.Context, tenantID, key string) []*ConfigItem {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ConfigHistory(ctx, tenantID, key)
}

// PublishConfig 发布配置变更：用 tenantID 路由。
func (m *MultiSchemaStore) PublishConfig(ctx context.Context, tenantID, key string) (*ConfigItem, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.PublishConfig(ctx, tenantID, key)
}

// ============================================================================
// SecretStore 实现（6 方法）
// ============================================================================

// GetSecret 按 (tenantID, key) 返回密钥明文：用 tenantID 路由。
func (m *MultiSchemaStore) GetSecret(ctx context.Context, tenantID, key string) (*SecretItem, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetSecret(ctx, tenantID, key)
}

// SetSecret 写入/轮换密钥：用参数 tenantID 路由（空串归一为 default）。
func (m *MultiSchemaStore) SetSecret(ctx context.Context, item *SecretItem, tenantID string) *SecretMeta {
	if item == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.SetSecret(ctx, item, tenantID)
}

// DeleteSecret 删除密钥：用 tenantID 路由。
func (m *MultiSchemaStore) DeleteSecret(ctx context.Context, tenantID, key string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteSecret(ctx, tenantID, key)
}

// ListSecrets 列出指定租户的全部密钥元信息：用 tenantID 路由。
func (m *MultiSchemaStore) ListSecrets(ctx context.Context, tenantID string) []*SecretMeta {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListSecrets(ctx, tenantID)
}

// RotateSecret 轮换密钥：用 tenantID 路由。
func (m *MultiSchemaStore) RotateSecret(ctx context.Context, tenantID, key, newValue, keyType, rotatedBy string) (*SecretMeta, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.RotateSecret(ctx, tenantID, key, newValue, keyType, rotatedBy)
}

// AddSecretAccessLog 记录访问审计：用 tenantID 路由。
func (m *MultiSchemaStore) AddSecretAccessLog(ctx context.Context, tenantID, key, accessedBy, action string) error {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return err
	}
	return s.AddSecretAccessLog(ctx, tenantID, key, accessedBy, action)
}

// GetSecretAccessLog 查询访问审计日志：用 tenantID 路由。
func (m *MultiSchemaStore) GetSecretAccessLog(ctx context.Context, tenantID, key string, offset, limit int) ([]*SecretAccessLog, int, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, 0, err
	}
	return s.GetSecretAccessLog(ctx, tenantID, key, offset, limit)
}

// SecretVersions 返回密钥全部版本元信息：用 tenantID 路由。
func (m *MultiSchemaStore) SecretVersions(ctx context.Context, tenantID, key string) []*SecretMeta {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.SecretVersions(ctx, tenantID, key)
}
