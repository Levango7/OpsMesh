package node

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/models"
)

// fakeStore 是 node.Store 的内存实现，用于断言写穿透与启动恢复。
type fakeStore struct {
	nodes   map[string]*models.GPUNode
	upserts int
	deletes int
}

func newFakeStore() *fakeStore {
	return &fakeStore{nodes: map[string]*models.GPUNode{}}
}

func (f *fakeStore) UpsertNode(n *models.GPUNode) error {
	cp := *n
	f.nodes[n.ID] = &cp
	f.upserts++
	return nil
}

func (f *fakeStore) ListNodes(status string) []*models.GPUNode {
	out := make([]*models.GPUNode, 0, len(f.nodes))
	for _, n := range f.nodes {
		out = append(out, n)
	}
	return out
}

func (f *fakeStore) DeleteNode(id string) bool {
	if _, ok := f.nodes[id]; ok {
		delete(f.nodes, id)
		f.deletes++
		return true
	}
	return false
}

func TestRegisterPersistsToStore(t *testing.T) {
	fs := newFakeStore()
	mgr := NewManager(nil)
	mgr.SetStore(fs)

	n := sampleNode()
	if err := mgr.Register(n); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if fs.upserts != 1 {
		t.Errorf("expected 1 upsert after register, got %d", fs.upserts)
	}
	if _, ok := fs.nodes[n.ID]; !ok {
		t.Errorf("registered node %q not persisted", n.ID)
	}
}

func TestHydrateRestoresNodes(t *testing.T) {
	fs := newFakeStore()
	// 预置两条历史节点，模拟上一个进程已落库。
	_ = fs.UpsertNode(&models.GPUNode{ID: "n1", Name: "node-1"})
	_ = fs.UpsertNode(&models.GPUNode{ID: "n2", Name: "node-2"})

	mgr := NewManager(nil)
	mgr.SetStore(fs)
	n, err := mgr.Hydrate()
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if n != 2 {
		t.Errorf("expected 2 restored nodes, got %d", n)
	}
	if _, err := mgr.Get("n1"); err != nil {
		t.Errorf("n1 not restored into manager: %v", err)
	}
}

func TestHydrateNilStoreIsNoop(t *testing.T) {
	mgr := NewManager(nil)
	n, err := mgr.Hydrate()
	if err != nil || n != 0 {
		t.Errorf("hydrate without store should be noop, got n=%d err=%v", n, err)
	}
}
