package k8slifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeInventoryFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "k8s-nodes.json")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatalf("write inventory: %v", err)
	}
	return p
}

func TestLoadNodeInventory_ValidAndClusterInfo(t *testing.T) {
	p := writeInventoryFile(t, `{
  "clusters": {
    "c1": {
      "currentVersion": "v1.34.0",
      "cpNodes": [
        {"id":"cp1","host":"10.0.0.1","port":2201,"user":"root","sshKey":"/keys/cp1"},
        {"host":"10.0.0.2","user":"ops","password":"pw2"}
      ],
      "workers": ["10.0.0.11","10.0.0.12"]
    }
  }
}`)
	inv, err := LoadNodeInventory(p)
	if err != nil {
		t.Fatalf("LoadNodeInventory: %v", err)
	}
	info := inv.ClusterInfo("c1")
	if info == nil {
		t.Fatal("ClusterInfo(c1) = nil")
	}
	if info.ClusterID != "c1" || info.CurrentVersion != "v1.34.0" {
		t.Fatalf("ClusterInfo 头部不符: %+v", info)
	}
	if len(info.CPNodes) != 2 || len(info.WorkerNodes) != 2 {
		t.Fatalf("节点数量不符: cp=%d workers=%d", len(info.CPNodes), len(info.WorkerNodes))
	}
	// 缺省 ID 应回落 host。
	if info.CPNodes[1].ID != "10.0.0.2" {
		t.Errorf("缺省 ID 应回落 host，got %q", info.CPNodes[1].ID)
	}
	if info.CPNodes[0].Port != 2201 || info.CPNodes[0].SSHKey != "/keys/cp1" {
		t.Errorf("cp1 逐节点凭证丢失: %+v", info.CPNodes[0])
	}
	if info.WorkerNodes[0] != "10.0.0.11" || info.WorkerNodes[1] != "10.0.0.12" {
		t.Errorf("workers 不符: %+v", info.WorkerNodes)
	}
	if got := inv.ClusterInfo("missing"); got != nil {
		t.Errorf("不存在的集群应返回 nil，got %+v", got)
	}
}

func TestLoadNodeInventory_ValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"invalid json", `{not-json`, "parse node inventory"},
		{"no clusters", `{"clusters":{}}`, "has no clusters"},
		{"empty cpNodes", `{"clusters":{"c1":{"cpNodes":[]}}}`, "cpNodes is empty"},
		{"empty host", `{"clusters":{"c1":{"cpNodes":[{"user":"root"}]}}}`, "empty host"},
		{"duplicate host", `{"clusters":{"c1":{"cpNodes":[{"host":"10.0.0.1"},{"host":"10.0.0.1"}]}}}`, "duplicate cp host"},
	}
	for _, tc := range cases {
		p := writeInventoryFile(t, tc.content)
		_, err := LoadNodeInventory(p)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: err = %v, want contains %q", tc.name, err, tc.wantErr)
		}
	}
	if _, err := LoadNodeInventory(filepath.Join(t.TempDir(), "nope.json")); err == nil || !strings.Contains(err.Error(), "read node inventory") {
		t.Errorf("缺失文件应报 read node inventory，got %v", err)
	}
}

// TestNodeInventory_HandlerCredsAndFallback：清单里的 CP 节点自带凭证优先，worker 回落 sshDefaults。
func TestNodeInventory_HandlerCredsAndFallback(t *testing.T) {
	p := writeInventoryFile(t, `{
  "clusters": {
    "c1": {
      "cpNodes": [
        {"host":"10.0.0.1","port":2201,"user":"root","sshKey":"/keys/cp1"},
        {"host":"10.0.0.2","user":"ops","password":"pw2"}
      ],
      "workers": ["10.0.0.11"]
    }
  }
}`)
	inv, err := LoadNodeInventory(p)
	if err != nil {
		t.Fatalf("LoadNodeInventory: %v", err)
	}
	h := NewK8sLifecycleHandler(nil)
	h.SetSSHDefaults("default-user", "/keys/default", "", 2222)
	h.SetClusterInfoSource(func(ctx context.Context, clusterID string) (*ClusterInfo, error) {
		if info := inv.ClusterInfo(clusterID); info != nil {
			return info, nil
		}
		return nil, errors.New("not found")
	})
	if _, err := h.getClusterInfo(context.Background(), "c1"); err != nil {
		t.Fatalf("getClusterInfo: %v", err)
	}
	// cp2 未写 port/sshKey：port 回落 defaults(2222)，sshKey 回落 defaults，user 为节点自带。
	if spec := h.resolveSSHNodeSpec("10.0.0.2"); spec.User != "ops" || spec.Password != "pw2" || spec.Port != 2222 || spec.SSHKey != "/keys/default" {
		t.Errorf("cp2 凭证解析不符: %+v", spec)
	}
	// cp1 自带 port/sshKey 覆盖 defaults。
	if spec := h.resolveSSHNodeSpec("10.0.0.1"); spec.Port != 2201 || spec.SSHKey != "/keys/cp1" || spec.User != "root" {
		t.Errorf("cp1 凭证解析不符: %+v", spec)
	}
	// worker 不在 CP 缓存：全部回落 defaults。
	if spec := h.resolveSSHNodeSpec("10.0.0.11"); spec.User != "default-user" || spec.Port != 2222 || spec.SSHKey != "/keys/default" {
		t.Errorf("worker 应回落 sshDefaults: %+v", spec)
	}
}
