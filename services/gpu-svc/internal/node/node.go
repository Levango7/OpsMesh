package node

import (
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/gpu"
	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/models"
)

// ErrNodeNotFound is returned when a node does not exist.
var ErrNodeNotFound = errors.New("gpu node not found")

// ErrNodeAlreadyExists is returned when registering a duplicate node.
var ErrNodeAlreadyExists = errors.New("gpu node already exists")

// ErrNodeInvalid is returned when node data is invalid.
var ErrNodeInvalid = errors.New("gpu node invalid")

// Store 是节点持久化接口。生产实现见 services/gpu-svc/internal/store（GPUStore
// 的节点子集）。nil = 纯内存模式（历史行为）。
type Store interface {
	UpsertNode(node *models.GPUNode) error
	ListNodes(status string) []*models.GPUNode
	DeleteNode(id string) bool
}

// Manager handles GPU node registration and lifecycle.
type Manager struct {
	mu    sync.RWMutex
	nodes map[string]*models.GPUNode
	store Store // nil = 纯内存模式（历史行为）
	now   func() time.Time
}

// NewManager creates a new Manager.
func NewManager(now func() time.Time) *Manager {
	if now == nil {
		now = time.Now
	}
	return &Manager{
		nodes: make(map[string]*models.GPUNode),
		now:   now,
	}
}

// SetStore 接入 MySQL 持久化。启用后所有状态变更写穿透到数据库，
// 并在启动时通过 Hydrate 恢复。nil 保持纯内存模式。
func (m *Manager) SetStore(s Store) {
	m.mu.Lock()
	m.store = s
	m.mu.Unlock()
}

// Hydrate 从数据库恢复历史节点到内存。幂等：已存在的节点不覆盖
// （注册流程仍会拒绝重复 ID）。返回恢复条数。
func (m *Manager) Hydrate() (int, error) {
	m.mu.RLock()
	s := m.store
	m.mu.RUnlock()
	if s == nil {
		return 0, nil
	}
	nodes := s.ListNodes("")
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, nd := range nodes {
		if nd == nil || nd.ID == "" {
			continue
		}
		if _, exists := m.nodes[nd.ID]; exists {
			continue
		}
		cp := *nd
		m.nodes[nd.ID] = &cp
		n++
	}
	return n, nil
}

// RealGPUs detects real GPUs on the machine using nvidia-smi.
// Falls back to simulated data if nvidia-smi is not available.
func RealGPUs() []models.GPUInfo {
	gpus, detector, err := gpu.AutoDetect()
	if err != nil {
		return simulatedGPUs()
	}

	result := make([]models.GPUInfo, 0, len(gpus))
	for i, g := range gpus {
		result = append(result, models.GPUInfo{
			Index:             i,
			Model:             g.Name,
			VRAMMB:            g.MemoryTotalMB,
			ComputeCapability: g.ComputeCapability,
			DriverVersion:     g.DriverVersion,
			Vendor:            models.GPUVendorNVIDIA,
		})
	}

	_ = detector // used for detection, result already obtained
	return result
}

// simulatedGPUs returns simulated GPU data for non-GPU machines.
func simulatedGPUs() []models.GPUInfo {
	return []models.GPUInfo{
		{
			Index:             0,
			Model:             "NVIDIA A100-SXM4-80GB (simulated)",
			VRAMMB:            81920,
			ComputeCapability: "8.0",
			DriverVersion:     "535.104.05",
			Vendor:            models.GPUVendorNVIDIA,
		},
		{
			Index:             1,
			Model:             "NVIDIA A100-SXM4-80GB (simulated)",
			VRAMMB:            81920,
			ComputeCapability: "8.0",
			DriverVersion:     "535.104.05",
			Vendor:            models.GPUVendorNVIDIA,
		},
	}
}

// Register adds a new GPU node.
func (m *Manager) Register(node *models.GPUNode) error {
	if node == nil || node.Name == "" {
		return ErrNodeInvalid
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.nodes[node.ID]; exists {
		return ErrNodeAlreadyExists
	}

	now := m.now()
	if node.ID == "" {
		node.ID = uuid.New().String()
	}
	node.Status = models.NodeStatusOnline
	node.CreatedAt = now
	node.UpdatedAt = now
	node.LastHeartbeat = now
	node.TotalVRAMMB = computeTotalVRAM(node.GPUs)

	cp := *node
	m.nodes[node.ID] = &cp
	if err := m.persistLocked(&cp); err != nil {
		return err
	}
	return nil
}

// persistLocked 在已持有写锁时写穿透。UpsertNode 是 upsert，新注册与后续更新都能落库。
func (m *Manager) persistLocked(n *models.GPUNode) error {
	if m.store == nil || n == nil {
		return nil
	}
	return m.store.UpsertNode(n)
}

// Get retrieves a node by ID.
func (m *Manager) Get(id string) (*models.GPUNode, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	node, exists := m.nodes[id]
	if !exists {
		return nil, ErrNodeNotFound
	}
	cp := *node
	return &cp, nil
}

// List returns all registered nodes.
func (m *Manager) List() []*models.GPUNode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.GPUNode, 0, len(m.nodes))
	for _, n := range m.nodes {
		cp := *n
		out = append(out, &cp)
	}
	return out
}

// Update updates an existing node.
func (m *Manager) Update(node *models.GPUNode) error {
	if node == nil || node.ID == "" {
		return ErrNodeInvalid
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	old, exists := m.nodes[node.ID]
	if !exists {
		return ErrNodeNotFound
	}

	node.CreatedAt = old.CreatedAt
	node.UpdatedAt = m.now()
	node.TotalVRAMMB = computeTotalVRAM(node.GPUs)

	cp := *node
	m.nodes[node.ID] = &cp
	if err := m.persistLocked(&cp); err != nil {
		return err
	}
	return nil
}

// Unregister removes a node.
func (m *Manager) Unregister(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.nodes[id]; !exists {
		return ErrNodeNotFound
	}
	delete(m.nodes, id)
	if m.store != nil {
		m.store.DeleteNode(id)
	}
	return nil
}

// UpdateHeartbeat updates the node's heartbeat timestamp.
func (m *Manager) UpdateHeartbeat(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, exists := m.nodes[id]
	if !exists {
		return ErrNodeNotFound
	}
	node.LastHeartbeat = m.now()
	return m.persistLocked(node)
}

// GetHealth returns the health status of a node.
func (m *Manager) GetHealth(id string) (*models.NodeHealth, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	node, exists := m.nodes[id]
	if !exists {
		return nil, ErrNodeNotFound
	}

	health := &models.NodeHealth{
		NodeID:    id,
		Status:    node.Status,
		ECCErrors: node.GPUErrors,
		Issues:    make([]string, 0),
	}

	if node.Status == models.NodeStatusOffline {
		health.Issues = append(health.Issues, "node is offline")
	}

	sinceHeartbeat := m.now().Sub(node.LastHeartbeat)
	if sinceHeartbeat > 2*time.Minute {
		health.Issues = append(health.Issues, "heartbeat timeout")
	}

	if node.GPUErrors > 0 {
		health.Issues = append(health.Issues, "GPU errors detected")
	}

	return health, nil
}

// SetNodeStatus updates the status of a node.
func (m *Manager) SetNodeStatus(id string, status models.NodeStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	node, exists := m.nodes[id]
	if !exists {
		return ErrNodeNotFound
	}
	node.Status = status
	node.UpdatedAt = m.now()
	return m.persistLocked(node)
}

// GetOnlineNodes returns all online nodes.
func (m *Manager) GetOnlineNodes() []*models.GPUNode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*models.GPUNode, 0)
	for _, n := range m.nodes {
		if n.Status == models.NodeStatusOnline {
			cp := *n
			out = append(out, &cp)
		}
	}
	return out
}

func computeTotalVRAM(gpus []models.GPUInfo) int {
	total := 0
	for _, g := range gpus {
		total += g.VRAMMB
	}
	return total
}
