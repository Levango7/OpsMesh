package k8slifecycle

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

// 本文件覆盖 P0 修复：k8slifecycle 执行链的 SSH 凭证解析与命令序列。
// 修复前 execSSHOnce 硬编码 Get(host, 22, "root", "", "")，dial 必报
// "no auth method provided"；且生产从未装配 SetClusterInfoSource。

func TestResolveSSHNodeSpec_DefaultsAndNodeOverride(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	// 无任何默认值：user 默认 root、port 默认 22、无密钥/密码。
	if spec := h.resolveSSHNodeSpec("10.0.0.9"); spec.User != "root" || spec.Port != 22 || spec.SSHKey != "" || spec.Password != "" {
		t.Fatalf("空 handler 默认解析不符: %+v", spec)
	}
	h.SetSSHDefaults("ops", "/keys/default", "", 2222)
	if spec := h.resolveSSHNodeSpec("10.0.0.9"); spec.User != "ops" || spec.Port != 2222 || spec.SSHKey != "/keys/default" {
		t.Fatalf("应回落 sshDefaults: %+v", spec)
	}
	// 节点自带凭证优先于默认值。
	h.rememberNodes([]NodeSpec{{ID: "cp1", Host: "10.0.0.1", Port: 2200, User: "kube", SSHKey: "/keys/cp1"}})
	if spec := h.resolveSSHNodeSpec("10.0.0.1"); spec.User != "kube" || spec.Port != 2200 || spec.SSHKey != "/keys/cp1" {
		t.Fatalf("节点凭证应优先: %+v", spec)
	}
	// 后续只带部分字段的 ClusterInfo 不得冲掉旧凭证。
	h.rememberNodes([]NodeSpec{{Host: "10.0.0.1", User: "kube2"}})
	if spec := h.resolveSSHNodeSpec("10.0.0.1"); spec.User != "kube2" || spec.Port != 2200 || spec.SSHKey != "/keys/cp1" {
		t.Fatalf("部分更新不应丢凭证: %+v", spec)
	}
}

func TestExecSSHOnce_MissingCredentialExplicitError(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	_, _, _, err := h.execSSHOnce(context.Background(), "10.0.0.1", "true")
	if err == nil || !strings.Contains(err.Error(), "SSH credentials not configured") {
		t.Fatalf("缺凭证应显式报错，got %v", err)
	}
}

func TestGetClusterInfo_CachesNodeCreds(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	cluster := &ClusterInfo{
		ClusterID: "c1",
		CPNodes: []NodeSpec{{
			ID: "cp1", Host: "10.0.0.1", Port: 2200, User: "kube", SSHKey: "/keys/cp1",
		}},
	}
	h.SetClusterInfoSource(func(ctx context.Context, clusterID string) (*ClusterInfo, error) {
		if clusterID == "c1" {
			return cluster, nil
		}
		return nil, errors.New("not found")
	})
	if _, err := h.getClusterInfo(context.Background(), "c1"); err != nil {
		t.Fatalf("getClusterInfo: %v", err)
	}
	if spec := h.resolveSSHNodeSpec("10.0.0.1"); spec.Port != 2200 || spec.User != "kube" || spec.SSHKey != "/keys/cp1" {
		t.Fatalf("getClusterInfo 后应缓存 CP 节点凭证: %+v", spec)
	}
}

func TestRotateAllCerts_CommandSequence(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	cluster := &ClusterInfo{
		ClusterID: "c1",
		CPNodes: []NodeSpec{
			{ID: "cp1", Host: "10.0.0.1", Port: 22, User: "root", SSHKey: "/k1"},
			{ID: "cp2", Host: "10.0.0.2", Port: 2222, User: "root", SSHKey: "/k2"},
			{ID: "cp3", Host: "10.0.0.3", Port: 22, User: "root", SSHKey: "/k3"},
		},
	}
	h.SetClusterInfoSource(func(ctx context.Context, clusterID string) (*ClusterInfo, error) {
		return cluster, nil
	})
	var mu sync.Mutex
	type call struct{ host, cmd string }
	var calls []call
	h.execSSHOverride = func(ctx context.Context, host, cmd string) (string, string, int, error) {
		mu.Lock()
		calls = append(calls, call{host: host, cmd: cmd})
		mu.Unlock()
		return "ok", "", 0, nil
	}
	if err := h.rotateAllCerts(context.Background(), "job-1", CertRotationSpec{ClusterID: "c1"}, cluster); err != nil {
		t.Fatalf("rotateAllCerts: %v", err)
	}
	wantHosts := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
	if len(calls) != len(wantHosts) {
		t.Fatalf("应逐 CP 节点下发 %d 条命令，got %d: %+v", len(wantHosts), len(calls), calls)
	}
	for i, c := range calls {
		if c.host != wantHosts[i] || c.cmd != "kubeadm certs renew all" {
			t.Errorf("call[%d] = %+v, want host=%s cmd=kubeadm certs renew all", i, c, wantHosts[i])
		}
	}
}

func TestExecSSHWithRetry_ZeroRetriesPropagatesError(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	calls := 0
	h.execSSHOverride = func(ctx context.Context, host, cmd string) (string, string, int, error) {
		calls++
		return "", "boom", 1, errors.New("exit 1")
	}
	_, _, code, err := h.execSSHWithRetry(context.Background(), "10.0.0.2", "x", 0)
	if err == nil || code != -1 || calls != 1 || !strings.Contains(err.Error(), "exit 1") {
		t.Fatalf("maxRetries=0 应单次调用并封装错误，got err=%v code=%d calls=%d", err, code, calls)
	}
}

func TestHostFromKubeconfig(t *testing.T) {
	cases := []struct {
		name       string
		kubeconfig string
		server     string
		want       string
	}{
		{"kubeconfig server url", "apiVersion: v1\nclusters:\n- cluster:\n    server: https://10.1.2.3:6443\n", "", "10.1.2.3"},
		{"fallback server field", "", "https://k8s.example.com:6443", "k8s.example.com"},
		{"quoted server", "    server: \"https://10.9.8.7:6443\"\n", "", "10.9.8.7"},
		{"garbage", "not-a-kubeconfig", "", ""},
		{"garbage server", "x", "not-a-url", ""},
	}
	for _, tc := range cases {
		if got := HostFromKubeconfig(tc.kubeconfig, tc.server); got != tc.want {
			t.Errorf("%s: HostFromKubeconfig = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestDistributeCertsViaSCP_ChmodFailureReturnsError 钉死修复：目标节点 chmod 失败不再
// 静默返回 nil（此前只记 warn，rotateAllCerts 会当成 SCP 兜底成功 = 假成功）。
func TestDistributeCertsViaSCP_ChmodFailureReturnsError(t *testing.T) {
	h := NewK8sLifecycleHandler(nil)
	h.execSSHOverride = func(ctx context.Context, host, cmd string) (string, string, int, error) {
		if host == "10.0.0.2" {
			return "", "chmod: permission denied", 1, errors.New("exit status 1")
		}
		return "ok", "", 0, nil
	}
	// 已取消的 ctx：首次失败后重试循环立即返回 ctx.Err，避免测试等待退避。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := h.distributeCertsViaSCP(ctx, "10.0.0.1", "10.0.0.2")
	if err == nil || !strings.Contains(err.Error(), "fix cert permissions") {
		t.Fatalf("目标节点 chmod 失败应返回 error，got %v", err)
	}
}
