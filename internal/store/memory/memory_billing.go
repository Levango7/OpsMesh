// memory_billing.go 实现 MemoryStore 的 BillingStore 子接口（Phase 6 计费）。
package memory

import (
	"context"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

// CreateBillingPlan 创建订阅计划（按 ID 幂等；ID 为空时分配随机 ID）。
func (m *MemoryStore) CreateBillingPlan(ctx context.Context, plan *SubscriptionPlan) *SubscriptionPlan {
	if plan == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if plan.ID == "" {
		plan.ID = model.RandBillingID("plan")
	}
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = time.Now()
	}
	m.billingPlans[plan.ID] = plan
	return model.CloneBillingPlan(plan)
}

// GetBillingPlan 按 ID 返回单个订阅计划。
func (m *MemoryStore) GetBillingPlan(ctx context.Context, id string) (*SubscriptionPlan, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.billingPlans[id]
	if !ok {
		return nil, false
	}
	return model.CloneBillingPlan(p), true
}

// ListBillingPlans 返回全部订阅计划（按创建时间升序）。
func (m *MemoryStore) ListBillingPlans(ctx context.Context) []*SubscriptionPlan {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*SubscriptionPlan, 0, len(m.billingPlans))
	for _, p := range m.billingPlans {
		out = append(out, model.CloneBillingPlan(p))
	}
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j].CreatedAt.Before(out[j-1].CreatedAt) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

// UpdateBillingPlan 更新订阅计划。
func (m *MemoryStore) UpdateBillingPlan(ctx context.Context, plan *SubscriptionPlan) (*SubscriptionPlan, bool) {
	if plan == nil || plan.ID == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.billingPlans[plan.ID]
	if !ok {
		return nil, false
	}
	plan.ID = existing.ID
	plan.CreatedAt = existing.CreatedAt
	m.billingPlans[plan.ID] = plan
	return model.CloneBillingPlan(plan), true
}

// DeleteBillingPlan 按 ID 删除订阅计划。
func (m *MemoryStore) DeleteBillingPlan(ctx context.Context, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.billingPlans[id]; !ok {
		return false
	}
	delete(m.billingPlans, id)
	return true
}

// CreateSubscription 创建订阅。
func (m *MemoryStore) CreateSubscription(ctx context.Context, sub *Subscription) *Subscription {
	if sub == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if sub.ID == "" {
		sub.ID = model.RandBillingID("sub")
	}
	if sub.CreatedAt.IsZero() {
		sub.CreatedAt = time.Now()
	}
	if sub.Status == "" {
		sub.Status = "active"
	}
	m.subscriptions[sub.ID] = sub
	return model.CloneSubscription(sub)
}

// GetSubscription 按 ID 返回单个订阅。
func (m *MemoryStore) GetSubscription(ctx context.Context, id string) (*Subscription, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.subscriptions[id]
	if !ok {
		return nil, false
	}
	return model.CloneSubscription(s), true
}

// ListSubscriptions 返回指定租户的全部订阅（按创建时间降序）。
func (m *MemoryStore) ListSubscriptions(ctx context.Context, tenantID string) []*Subscription {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Subscription, 0, len(m.subscriptions))
	for _, s := range m.subscriptions {
		if tenantID != "" && s.TenantID != tenantID {
			continue
		}
		out = append(out, model.CloneSubscription(s))
	}
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j].CreatedAt.After(out[j-1].CreatedAt) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

// UpdateSubscription 更新订阅。
func (m *MemoryStore) UpdateSubscription(ctx context.Context, sub *Subscription) (*Subscription, bool) {
	if sub == nil || sub.ID == "" {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.subscriptions[sub.ID]
	if !ok {
		return nil, false
	}
	sub.ID = existing.ID
	sub.TenantID = existing.TenantID
	sub.CreatedAt = existing.CreatedAt
	m.subscriptions[sub.ID] = sub
	return model.CloneSubscription(sub), true
}

// DeleteSubscription 按 ID 删除订阅，按 tenantID 校验归属，不存在或越权返回 false。
func (m *MemoryStore) DeleteSubscription(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subscriptions[id]
	if !ok {
		return false
	}
	if s.TenantID != tenantID {
		return false
	}
	delete(m.subscriptions, id)
	return true
}

// CreateInvoice 创建账单。
func (m *MemoryStore) CreateInvoice(ctx context.Context, inv *Invoice) *Invoice {
	if inv == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inv.ID == "" {
		inv.ID = model.RandBillingID("inv")
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now()
	}
	if inv.Status == "" {
		inv.Status = "pending"
	}
	m.invoices[inv.ID] = inv
	return model.CloneInvoice(inv)
}

// GetInvoice 按 ID 返回单个账单。
func (m *MemoryStore) GetInvoice(ctx context.Context, id string) (*Invoice, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	i, ok := m.invoices[id]
	if !ok {
		return nil, false
	}
	return model.CloneInvoice(i), true
}

// ListInvoices 返回指定租户的全部账单（按创建时间降序）。
func (m *MemoryStore) ListInvoices(ctx context.Context, tenantID string) []*Invoice {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Invoice, 0, len(m.invoices))
	for _, i := range m.invoices {
		if tenantID != "" && i.TenantID != tenantID {
			continue
		}
		out = append(out, model.CloneInvoice(i))
	}
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && out[j].CreatedAt.After(out[j-1].CreatedAt) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

// DeleteInvoice 按 ID 删除账单，按 tenantID 校验归属，不存在或越权返回 false。
func (m *MemoryStore) DeleteInvoice(ctx context.Context, id, tenantID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invoices[id]
	if !ok {
		return false
	}
	if inv.TenantID != tenantID {
		return false
	}
	delete(m.invoices, id)
	return true
}

// CalculateUsage 计算指定租户的资源用量统计。
func (m *MemoryStore) CalculateUsage(ctx context.Context, tenantID string) (*Usage, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	usage := &Usage{
		TenantID:     tenantID,
		CalculatedAt: time.Now(),
	}

	for _, devices := range m.segments {
		for _, d := range devices {
			if tenantID == "" || d.TenantID == tenantID {
				usage.DeviceCount++
			}
		}
	}

	for _, taskList := range m.tasks {
		for _, t := range taskList {
			if tenantID == "" || t.TenantID == tenantID {
				usage.TaskCount++
			}
		}
	}

	for _, a := range m.alerts {
		if tenantID == "" || a.TenantID == tenantID {
			usage.AlertCount++
		}
	}

	return usage, true
}
