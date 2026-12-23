package k8slifecycle

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// NodeInventory 是运维提供的集群拓扑清单（`--k8s-node-inventory` 指向的 JSON 文件）。
//
// 作用：弥补 ClusterInfoSource 只从 K8sCluster.kubeconfig/server 推导**单个 CP** 的不足，
// 支持多 CP + worker 列表 + 逐 CP 节点 SSH 凭证。不改数据库 schema / 集群注册 API：
// 纯运维配置注入；清单里没有的集群仍回落 kubeconfig 单 CP 推导。
//
// JSON 形态：
//
//	{
//	  "clusters": {
//	    "<clusterID>": {
//	      "currentVersion": "v1.34.0",           // 可选
//	      "cpNodes": [                           // 至少 1 个；字段同 NodeSpec，host 必填
//	        {"id":"cp1","host":"10.0.0.1","port":22,"user":"root","sshKey":"/keys/cp1"},
//	        {"id":"cp2","host":"10.0.0.2","user":"root","password":"..."}
//	      ],
//	      "workers": ["10.0.0.11", "10.0.0.12"]  // 可选；worker 仅 host，SSH 凭证走全局 --k8s-ssh-*
//	    }
//	  }
//	}
//
// 约定：条目里留空的 user/port/sshKey/password 由 handler 的 sshDefaults 回落
// （resolveSSHNodeSpec），因此清单可只写 host + 差异字段。
type NodeInventory struct {
	Clusters map[string]ClusterNodeSet `json:"clusters"`
}

// ClusterNodeSet 单个集群的节点拓扑（来自运维清单）。
type ClusterNodeSet struct {
	CurrentVersion string     `json:"currentVersion,omitempty"`
	CPNodes        []NodeSpec `json:"cpNodes"`
	Workers        []string   `json:"workers,omitempty"`
}

// LoadNodeInventory 读取并校验节点清单 JSON 文件。
// 校验：至少 1 个集群；每集群至少 1 个 cpNode 且 host 非空、host 不重复。
func LoadNodeInventory(path string) (*NodeInventory, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read node inventory %q: %w", path, err)
	}
	var inv NodeInventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		return nil, fmt.Errorf("parse node inventory %q: %w", path, err)
	}
	if len(inv.Clusters) == 0 {
		return nil, fmt.Errorf("node inventory %q has no clusters", path)
	}
	for id, cs := range inv.Clusters {
		if len(cs.CPNodes) == 0 {
			return nil, fmt.Errorf("node inventory cluster %q: cpNodes is empty", id)
		}
		seen := make(map[string]bool, len(cs.CPNodes))
		for i := range cs.CPNodes {
			n := &cs.CPNodes[i]
			n.Host = strings.TrimSpace(n.Host)
			if n.Host == "" {
				return nil, fmt.Errorf("node inventory cluster %q: cpNodes[%d] has empty host", id, i)
			}
			if n.ID == "" {
				n.ID = n.Host
			}
			if seen[n.Host] {
				return nil, fmt.Errorf("node inventory cluster %q: duplicate cp host %q", id, n.Host)
			}
			seen[n.Host] = true
		}
		// cpNodes 是切片，修改已共享底层数组；写回避免结构体拷贝丢失（防御性）。
		inv.Clusters[id] = cs
	}
	return &inv, nil
}

// ClusterInfo 返回指定集群的拓扑拷贝；不存在返回 nil（调用方可回落 kubeconfig 派生）。
func (inv *NodeInventory) ClusterInfo(clusterID string) *ClusterInfo {
	if inv == nil {
		return nil
	}
	cs, ok := inv.Clusters[clusterID]
	if !ok || len(cs.CPNodes) == 0 {
		return nil
	}
	cp := make([]NodeSpec, len(cs.CPNodes))
	copy(cp, cs.CPNodes)
	workers := append([]string(nil), cs.Workers...)
	return &ClusterInfo{
		ClusterID:      clusterID,
		CurrentVersion: cs.CurrentVersion,
		CPNodes:        cp,
		WorkerNodes:    workers,
	}
}
