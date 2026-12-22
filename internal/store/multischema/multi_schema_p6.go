// multi_schema_p6.go MultiSchemaStore 对 Phase 6 四个新接口（TenantStore / APIKeyStore /
// PluginStore / BillingStore）的委托实现。
//
// 设计要点（与 multi_schema_p5.go 风格一致）：
//   - 带 tenantID 参数的方法用 storeFor(tenantID) 路由；
//   - 不带 tenantID 参数的方法（如 ListTenants/ListPlugins/ListBillingPlans）遍历全部租户 store 聚合；
//   - 路由失败返回零值（nil/false），与现有方法风格一致。
package multischema

import (
	"context"
	"strings"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

// ============================================================================
// TenantStore 实现（5 方法）
// ============================================================================

// CreateTenant 创建租户：用 tenant.ID 路由。
// M4：ID 为空时先预生成随机 ID 再按新 ID 路由——原实现把空 ID 归一为 default，
// 会把新租户的数据错落进 default schema。路由层负责预生成后，底层
// MemoryStore.CreateTenant 对非空 ID 不再改写，两侧职责无重叠；
// 返回值携带分配后的 ID，调用方无感知（与 Memory 后端行为对齐）。
// 注意：randTenantID 生成 "tenant-" + hex（含连字符），但 DefaultSchemaNamer 的
// validateIdent 只允许 [a-zA-Z0-9_]，故把 "-" 替换为 "_" 以通过 schema 名校验。
func (m *MultiSchemaStore) CreateTenant(ctx context.Context, tenant *Tenant) *Tenant {
	if tenant == nil {
		return nil
	}
	if tenant.ID == "" {
		tenant.ID = strings.ReplaceAll(model.RandTenantID(), "-", "_")
	}
	s, err := m.storeFor(tenant.ID)
	if err != nil {
		return nil
	}
	return s.CreateTenant(ctx, tenant)
}

// GetTenant 按 ID 返回单个租户：用 ID 路由。
func (m *MultiSchemaStore) GetTenant(ctx context.Context, id string) (*Tenant, bool) {
	s, err := m.storeFor(id)
	if err != nil {
		return nil, false
	}
	return s.GetTenant(ctx, id)
}

// UpdateTenant 更新租户：用 tenant.ID 路由。
func (m *MultiSchemaStore) UpdateTenant(ctx context.Context, tenant *Tenant) (*Tenant, bool) {
	if tenant == nil {
		return nil, false
	}
	s, err := m.storeFor(tenant.ID)
	if err != nil {
		return nil, false
	}
	return s.UpdateTenant(ctx, tenant)
}

// ListTenants 返回全部租户：遍历全部租户 store 聚合。
func (m *MultiSchemaStore) ListTenants(ctx context.Context) []*Tenant {
	out := make([]*Tenant, 0)
	for _, s := range m.allStores() {
		out = append(out, s.ListTenants(ctx)...)
	}
	return out
}

// DeleteTenant 按 ID 删除租户：用 ID 路由。
func (m *MultiSchemaStore) DeleteTenant(ctx context.Context, id string) bool {
	s, err := m.storeFor(id)
	if err != nil {
		return false
	}
	return s.DeleteTenant(ctx, id)
}

// ============================================================================
// APIKeyStore 实现（5 方法）
// ============================================================================

// CreateAPIKey 创建 API Key：用 tenantID 路由。
func (m *MultiSchemaStore) CreateAPIKey(ctx context.Context, tenantID string, key *APIKey) *APIKey {
	if key == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateAPIKey(ctx, tenantID, key)
}

// GetAPIKey 按 (tenantID, id) 返回单个 API Key：用 tenantID 路由。
func (m *MultiSchemaStore) GetAPIKey(ctx context.Context, tenantID, id string) (*APIKey, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.GetAPIKey(ctx, tenantID, id)
}

// UpdateAPIKey 更新 API Key：用 tenantID 路由。
func (m *MultiSchemaStore) UpdateAPIKey(ctx context.Context, tenantID string, key *APIKey) (*APIKey, bool) {
	if key == nil {
		return nil, false
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.UpdateAPIKey(ctx, tenantID, key)
}

// ListAPIKeys 返回指定租户的全部 API Key：用 tenantID 路由。
// tenantID 为空串时遍历全部租户 store 聚合。
func (m *MultiSchemaStore) ListAPIKeys(ctx context.Context, tenantID string) []*APIKey {
	if tenantID != "" {
		s, err := m.storeFor(tenantID)
		if err != nil {
			return nil
		}
		return s.ListAPIKeys(ctx, tenantID)
	}
	// 空串=全部租户。
	out := make([]*APIKey, 0)
	for _, s := range m.allStores() {
		out = append(out, s.ListAPIKeys(ctx, "")...)
	}
	return out
}

// DeleteAPIKey 删除 API Key：用 tenantID 路由。
func (m *MultiSchemaStore) DeleteAPIKey(ctx context.Context, tenantID, id string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteAPIKey(ctx, tenantID, id)
}

// ============================================================================
// PluginStore 实现（5 方法）
// ============================================================================

// CreatePlugin 创建插件：插件为全局资源，用 default 租户 store。
func (m *MultiSchemaStore) CreatePlugin(ctx context.Context, plugin *Plugin) *Plugin {
	if plugin == nil {
		return nil
	}
	s, err := m.storeFor("default")
	if err != nil {
		return nil
	}
	return s.CreatePlugin(ctx, plugin)
}

// GetPlugin 按 ID 返回单个插件：用 default 租户 store。
func (m *MultiSchemaStore) GetPlugin(ctx context.Context, id string) (*Plugin, bool) {
	s, err := m.storeFor("default")
	if err != nil {
		return nil, false
	}
	return s.GetPlugin(ctx, id)
}

// UpdatePlugin 更新插件：用 default 租户 store。
func (m *MultiSchemaStore) UpdatePlugin(ctx context.Context, plugin *Plugin) (*Plugin, bool) {
	if plugin == nil {
		return nil, false
	}
	s, err := m.storeFor("default")
	if err != nil {
		return nil, false
	}
	return s.UpdatePlugin(ctx, plugin)
}

// ListPlugins 返回全部插件：用 default 租户 store。
func (m *MultiSchemaStore) ListPlugins(ctx context.Context) []*Plugin {
	s, err := m.storeFor("default")
	if err != nil {
		return nil
	}
	return s.ListPlugins(ctx)
}

// DeletePlugin 按 ID 删除插件：用 default 租户 store。（插件为平台级资源，tenantID 保留用于接口兼容）
func (m *MultiSchemaStore) DeletePlugin(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor("default")
	if err != nil {
		return false
	}
	return s.DeletePlugin(ctx, id, tenantID)
}

// ============================================================================
// BillingStore 实现（13 方法）
// ============================================================================

// CreateBillingPlan 创建订阅计划：计划为全局资源，用 default 租户 store。
func (m *MultiSchemaStore) CreateBillingPlan(ctx context.Context, plan *SubscriptionPlan) *SubscriptionPlan {
	if plan == nil {
		return nil
	}
	s, err := m.storeFor("default")
	if err != nil {
		return nil
	}
	return s.CreateBillingPlan(ctx, plan)
}

// GetBillingPlan 按 ID 返回单个订阅计划：用 default 租户 store。
func (m *MultiSchemaStore) GetBillingPlan(ctx context.Context, id string) (*SubscriptionPlan, bool) {
	s, err := m.storeFor("default")
	if err != nil {
		return nil, false
	}
	return s.GetBillingPlan(ctx, id)
}

// ListBillingPlans 返回全部订阅计划：用 default 租户 store。
func (m *MultiSchemaStore) ListBillingPlans(ctx context.Context) []*SubscriptionPlan {
	s, err := m.storeFor("default")
	if err != nil {
		return nil
	}
	return s.ListBillingPlans(ctx)
}

// UpdateBillingPlan 更新订阅计划：用 default 租户 store。
func (m *MultiSchemaStore) UpdateBillingPlan(ctx context.Context, plan *SubscriptionPlan) (*SubscriptionPlan, bool) {
	if plan == nil {
		return nil, false
	}
	s, err := m.storeFor("default")
	if err != nil {
		return nil, false
	}
	return s.UpdateBillingPlan(ctx, plan)
}

// DeleteBillingPlan 按 ID 删除订阅计划：用 default 租户 store。
func (m *MultiSchemaStore) DeleteBillingPlan(ctx context.Context, id string) bool {
	s, err := m.storeFor("default")
	if err != nil {
		return false
	}
	return s.DeleteBillingPlan(ctx, id)
}

// CreateSubscription 创建订阅：用 sub.TenantID 路由。
func (m *MultiSchemaStore) CreateSubscription(ctx context.Context, sub *Subscription) *Subscription {
	if sub == nil {
		return nil
	}
	tenantID := sub.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateSubscription(ctx, sub)
}

// GetSubscription 按 ID 返回单个订阅：遍历全部租户 store 查找。
func (m *MultiSchemaStore) GetSubscription(ctx context.Context, id string) (*Subscription, bool) {
	for _, s := range m.allStores() {
		if sub, ok := s.GetSubscription(ctx, id); ok {
			return sub, true
		}
	}
	return nil, false
}

// ListSubscriptions 返回指定租户的全部订阅：用 tenantID 路由。
// M5：tenantID 为空串时遍历全部租户 store 聚合（统一"空串=跨租户聚合"语义，
// 照抄 ListAPIKeys("") 既有模式），避免空串走 storeFor("") 返回 errEmptyTenant 导致 nil。
// 仅 admin 聚合视图使用（billing:read 为 admin-only）。
func (m *MultiSchemaStore) ListSubscriptions(ctx context.Context, tenantID string) []*Subscription {
	if tenantID != "" {
		s, err := m.storeFor(tenantID)
		if err != nil {
			return nil
		}
		return s.ListSubscriptions(ctx, tenantID)
	}
	// 空串=全部租户聚合。
	out := make([]*Subscription, 0)
	for _, s := range m.allStores() {
		out = append(out, s.ListSubscriptions(ctx, "")...)
	}
	return out
}

// UpdateSubscription 更新订阅：用 sub.TenantID 路由。
func (m *MultiSchemaStore) UpdateSubscription(ctx context.Context, sub *Subscription) (*Subscription, bool) {
	if sub == nil {
		return nil, false
	}
	s, err := m.storeFor(sub.TenantID)
	if err != nil {
		return nil, false
	}
	return s.UpdateSubscription(ctx, sub)
}

// DeleteSubscription 按 ID 删除订阅：遍历全部租户 store，按 tenantID 校验归属。
func (m *MultiSchemaStore) DeleteSubscription(ctx context.Context, id, tenantID string) bool {
	for _, s := range m.allStores() {
		if s.DeleteSubscription(ctx, id, tenantID) {
			return true
		}
	}
	return false
}

// CreateInvoice 创建账单：用 inv.TenantID 路由。
func (m *MultiSchemaStore) CreateInvoice(ctx context.Context, inv *Invoice) *Invoice {
	if inv == nil {
		return nil
	}
	tenantID := inv.TenantID
	if tenantID == "" {
		tenantID = "default"
	}
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.CreateInvoice(ctx, inv)
}

// GetInvoice 按 ID 返回单个账单：遍历全部租户 store 查找。
func (m *MultiSchemaStore) GetInvoice(ctx context.Context, id string) (*Invoice, bool) {
	for _, s := range m.allStores() {
		if inv, ok := s.GetInvoice(ctx, id); ok {
			return inv, true
		}
	}
	return nil, false
}

// ListInvoices 返回指定租户的全部账单：用 tenantID 路由。
// M5：tenantID 为空串时遍历全部租户 store 聚合（统一"空串=跨租户聚合"语义，
// 照抄 ListAPIKeys("") 既有模式）。仅 admin 聚合视图使用。
func (m *MultiSchemaStore) ListInvoices(ctx context.Context, tenantID string) []*Invoice {
	if tenantID != "" {
		s, err := m.storeFor(tenantID)
		if err != nil {
			return nil
		}
		return s.ListInvoices(ctx, tenantID)
	}
	// 空串=全部租户聚合。
	out := make([]*Invoice, 0)
	for _, s := range m.allStores() {
		out = append(out, s.ListInvoices(ctx, "")...)
	}
	return out
}

// DeleteInvoice 按 ID 删除账单：遍历全部租户 store，按 tenantID 校验归属。
func (m *MultiSchemaStore) DeleteInvoice(ctx context.Context, id, tenantID string) bool {
	for _, s := range m.allStores() {
		if s.DeleteInvoice(ctx, id, tenantID) {
			return true
		}
	}
	return false
}
