package workload

import (
	"testing"

	"github.com/Levango7/OpsMesh/services/gpu-svc/internal/models"
)

// fakeStore 是 workload.Store 的内存实现，用于断言写穿透与启动恢复。
type fakeStore struct {
	items   map[string]*models.Workload
	upserts int
	updates int
}

func newFakeStore() *fakeStore {
	return &fakeStore{items: map[string]*models.Workload{}}
}

func (f *fakeStore) CreateWorkload(w *models.Workload) (*models.Workload, error) {
	cp := *w
	f.items[w.ID] = &cp
	f.upserts++
	return &cp, nil
}

func (f *fakeStore) UpdateWorkload(w *models.Workload) error {
	cp := *w
	f.items[w.ID] = &cp
	f.updates++
	return nil
}

func (f *fakeStore) ListWorkloads(status string) []*models.Workload {
	out := make([]*models.Workload, 0, len(f.items))
	for _, w := range f.items {
		out = append(out, w)
	}
	return out
}

func TestSubmitPersistsToStore(t *testing.T) {
	fs := newFakeStore()
	mgr := NewManager(nil)
	mgr.SetStore(fs)

	wl := sampleWorkload()
	if err := mgr.Submit(wl); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if fs.upserts != 1 {
		t.Errorf("expected 1 upsert after submit, got %d", fs.upserts)
	}
	if _, ok := fs.items[wl.ID]; !ok {
		t.Errorf("submitted workload %q not persisted", wl.ID)
	}
}

func TestCancelPersistsStatusChange(t *testing.T) {
	fs := newFakeStore()
	mgr := NewManager(nil)
	mgr.SetStore(fs)

	wl := sampleWorkload()
	if err := mgr.Submit(wl); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	if err := mgr.Cancel(wl.ID); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	// 写穿透走 CreateWorkload(upsert)：提交 1 次 + 取消 1 次。
	if fs.upserts != 2 {
		t.Errorf("expected 2 upserts after cancel, got %d", fs.upserts)
	}
	if got := fs.items[wl.ID].Status; got != models.WorkloadStatusCancelled {
		t.Errorf("persisted status = %s, want cancelled", got)
	}
}

func TestHydrateRestoresWorkloads(t *testing.T) {
	fs := newFakeStore()
	_, _ = fs.CreateWorkload(&models.Workload{ID: "w1", Name: "w-1", TenantID: "t1"})
	_, _ = fs.CreateWorkload(&models.Workload{ID: "w2", Name: "w-2", TenantID: "t1"})

	mgr := NewManager(nil)
	mgr.SetStore(fs)
	n, err := mgr.Hydrate()
	if err != nil {
		t.Fatalf("Hydrate failed: %v", err)
	}
	if n != 2 {
		t.Errorf("expected 2 restored workloads, got %d", n)
	}
	if _, err := mgr.Get("w1"); err != nil {
		t.Errorf("w1 not restored: %v", err)
	}
}
