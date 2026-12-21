package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/secrets"
	"github.com/Levango7/OpsMesh/internal/store/model"
	"github.com/Levango7/OpsMesh/pkg/secretcrypto"
)

// memory_secret.go MemoryStore 对 SecretStore 接口的实现。
// 密钥管理领域：Get/Set/Delete/List + 轮换 + 版本历史。
// 复用 MemoryStore.mu（sync.RWMutex）保护并发安全。
//
// 设计要点：
//   - 按 (tenantID, key) 唯一当前版本；secretVersions 保留全部历史版本元信息。
//   - SetSecret 已存在则 Version+1；不存在则 Version=1。每次写入都把新版本元信息追加到 secretVersions。
//   - GetSecret 返回明文 SecretItem（仅在内部流转；API 须脱敏为 SecretMeta）。
//   - ListSecrets / SecretVersions 返回脱敏元信息（不含 Value）。
//   - RotateSecret 等价于用新值 SetSecret，语义上强调"产生新版本"。

// secretKey 拼装复合键。
func secretKey(tenantID, key string) string { return tenantID + "|" + key }

// cloneSecretItem 返回 item 的深拷贝。
// SecretItem 字段均为值类型，浅拷贝即可；nil 返回 nil。
// 用于读路径返回副本、写路径入 map 前拷贝，隔离外部修改对内部状态的影响。
func cloneSecretItem(item *SecretItem) *SecretItem {
	if item == nil {
		return nil
	}
	cp := *item
	return &cp
}

// cloneSecretMeta 返回 meta 的深拷贝。
// SecretMeta 字段均为值类型，浅拷贝即可；nil 返回 nil。
func cloneSecretMeta(meta *SecretMeta) *SecretMeta {
	if meta == nil {
		return nil
	}
	cp := *meta
	return &cp
}

// GetSecret 按 (tenantID, key) 返回当前版本密钥明文项；不存在返回 (nil, false)。
// 返回内部数据的深拷贝副本，外部修改不影响内部状态。
// 若存储值为 enc:v1: 前缀密文，自动解密返回明文。
func (m *MemoryStore) GetSecret(tenantID, key string) (*SecretItem, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	item, ok := m.secrets[secretKey(tenantID, key)]
	if !ok {
		return nil, false
	}
	// 解密：enc:v1: 前缀为密文，其余（引用/明文）原样返回。
	value := item.Value
	if secretcrypto.HasPrefix(item.Value) {
		plain, _, err := secretcrypto.Decrypt(m.secretKey, item.Value)
		if err != nil {
			logx.Error(context.Background(), "memory: GetSecret 解密失败", err, "tenantID", tenantID, "key", key)
			return nil, false
		}
		value = plain
	}
	return &SecretItem{Key: item.Key, Value: value, KeyType: item.KeyType}, true
}

// SetSecret 写入/轮换密钥（按 key 幂等）。已存在则 Version+1；不存在则 Version=1。
// tenantID 从参数显式传入（与 SecretItem 无 TenantID 字段对应）。
// 返回更新后的密钥元信息（脱敏视图，不含 Value；深拷贝副本，外部修改不影响内部）。
func (m *MemoryStore) SetSecret(item *SecretItem, tenantID string) *SecretMeta {
	if item == nil {
		return nil
	}
	if tenantID == "" {
		tenantID = "default"
	}
	if item.KeyType == "" {
		item.KeyType = "passphrase"
	}
	// TD-88：secrets 表接受 ${provider:key} 引用或 enc:v1: 加密密文（明文拒绝；契约见 model.RequireSecretReference）。
	if err := model.RequireSecretReference(item.Value); err != nil {
		logx.Warn(context.Background(), "store: SetSecret 拒绝非引用/非加密值", "tenantID", tenantID, "key", item.Key, "err", err)
		return nil
	}
	// 加密：引用原样存储；已加密(enc:v1:)原样存储；明文加密存储。
	valueToStore := item.Value
	if !secrets.IsReference(item.Value) && !secretcrypto.HasPrefix(item.Value) {
		encrypted, err := secretcrypto.Encrypt(m.secretKey, item.Value)
		if err != nil {
			logx.Error(context.Background(), "memory: SetSecret 加密失败", err, "tenantID", tenantID, "key", item.Key)
			return nil
		}
		valueToStore = encrypted
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sk := secretKey(tenantID, item.Key)
	now := time.Now()
	if oldMeta, ok := m.secretMetas[sk]; ok {
		// 轮换：版本+1，更新元信息时间。
		oldMeta.Version++
		oldMeta.KeyType = item.KeyType
		oldMeta.UpdatedAt = now
		// 更新加密后的值（入 map 前拷贝，隔离外部修改对内部状态的影响）。
		m.secrets[sk] = &SecretItem{Key: item.Key, Value: valueToStore, KeyType: item.KeyType}
		// 追加新版本元信息到历史（深拷贝）。
		metaCopy := *oldMeta
		m.secretVersions[sk] = append(m.secretVersions[sk], &metaCopy)
		return cloneSecretMeta(oldMeta)
	}
	// 新建。
	meta := &SecretMeta{
		Key:       item.Key,
		KeyType:   item.KeyType,
		Version:   1,
		TenantID:  tenantID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	m.secrets[sk] = &SecretItem{Key: item.Key, Value: valueToStore, KeyType: item.KeyType}
	m.secretMetas[sk] = meta
	metaCopy := *meta
	m.secretVersions[sk] = append(m.secretVersions[sk], &metaCopy)
	return cloneSecretMeta(meta)
}

// DeleteSecret 删除密钥（按 tenantID + key，含全部历史版本）。返回是否删除成功。
func (m *MemoryStore) DeleteSecret(tenantID, key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	sk := secretKey(tenantID, key)
	if _, ok := m.secrets[sk]; !ok {
		return false
	}
	delete(m.secrets, sk)
	delete(m.secretMetas, sk)
	delete(m.secretVersions, sk)
	return true
}

// ListSecrets 列出指定租户的全部密钥元信息（脱敏视图，按 key 升序）。
// 返回深拷贝副本，外部修改不影响内部状态。
func (m *MemoryStore) ListSecrets(tenantID string) []*SecretMeta {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*SecretMeta
	for _, meta := range m.secretMetas {
		if meta.TenantID != tenantID {
			continue
		}
		out = append(out, cloneSecretMeta(meta))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// RotateSecret 轮换密钥：用新值产生新版本，版本号+1，保留历史版本供审计。
// keyType 为空时沿用已有 KeyType（不存在则 passphrase）。rotatedBy 记入访问日志。
// 不存在则等价于 SetSecret（Version=1）。返回新版本元信息；失败返回 error。
func (m *MemoryStore) RotateSecret(tenantID, key, newValue, keyType, rotatedBy string) (*SecretMeta, error) {
	if tenantID == "" {
		tenantID = "default"
	}
	if keyType == "" {
		m.mu.RLock()
		if existing, ok := m.secrets[secretKey(tenantID, key)]; ok {
			keyType = existing.KeyType
		}
		m.mu.RUnlock()
		if keyType == "" {
			keyType = "passphrase"
		}
	}
	item := &SecretItem{Key: key, Value: newValue, KeyType: keyType}
	meta := m.SetSecret(item, tenantID)
	if meta == nil {
		return nil, fmt.Errorf("rotate secret refused (tenant=%s key=%s)", tenantID, key)
	}
	m.addSecretAccessLogLocked(tenantID, key, rotatedBy, "rotate")
	return meta, nil
}

// AddSecretAccessLog 记录一次密钥访问审计（get/rotate/delete）。
func (m *MemoryStore) AddSecretAccessLog(tenantID, key, accessedBy, action string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addSecretAccessLogLocked(tenantID, key, accessedBy, action)
	return nil
}

// addSecretAccessLogLocked 在持锁下追加一条访问日志，超 auditCap 时截断最旧。
func (m *MemoryStore) addSecretAccessLogLocked(tenantID, key, accessedBy, action string) {
	m.secretAccessLogs = append(m.secretAccessLogs, &SecretAccessLog{
		Key:        key,
		TenantID:   tenantID,
		AccessedBy: accessedBy,
		Action:     action,
		AccessedAt: time.Now(),
	})
	if len(m.secretAccessLogs) > auditCap {
		m.secretAccessLogs = m.secretAccessLogs[len(m.secretAccessLogs)-auditCap:]
	}
}

// GetSecretAccessLog 查询指定密钥的访问审计日志（按租户隔离，accessed_at 降序，分页）。
// key 为空时返回该租户全部密钥的访问日志；limit<=0 表示不限制。
func (m *MemoryStore) GetSecretAccessLog(tenantID, key string, offset, limit int) ([]*SecretAccessLog, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var filtered []*SecretAccessLog
	for _, l := range m.secretAccessLogs {
		if l.TenantID != tenantID {
			continue
		}
		if key != "" && l.Key != key {
			continue
		}
		filtered = append(filtered, l)
	}
	total := len(filtered)
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].AccessedAt.After(filtered[j].AccessedAt) })
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := total
	if limit > 0 {
		end = offset + limit
		if end > total {
			end = total
		}
	}
	out := make([]*SecretAccessLog, 0, end-offset)
	for _, l := range filtered[offset:end] {
		cp := *l
		out = append(out, &cp)
	}
	return out, total, nil
}

// SecretVersions 返回指定密钥的全部版本元信息（按 version 升序）。
// 返回深拷贝副本，外部修改不影响内部状态。
func (m *MemoryStore) SecretVersions(tenantID, key string) []*SecretMeta {
	m.mu.RLock()
	defer m.mu.RUnlock()
	versions := m.secretVersions[secretKey(tenantID, key)]
	if len(versions) == 0 {
		return nil
	}
	out := make([]*SecretMeta, len(versions))
	for i, v := range versions {
		out[i] = cloneSecretMeta(v)
	}
	return out
}
