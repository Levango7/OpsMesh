// config_discovery_test.go 服务发现配置测试。
package config

import (
	"testing"
)

// TestConfig_DiscoveryFields 验证 服务发现相关字段存在且默认值合理。
func TestConfig_DiscoveryFields(t *testing.T) {
	c := &Config{}
	// 默认值：空字符串（未配置多控制面，回退到 ControlAddr）
	if c.ControlplaneEndpoints != "" {
		t.Fatalf("ControlplaneEndpoints 默认应为空，得到 %q", c.ControlplaneEndpoints)
	}
	if c.LBStrategy != "" {
		t.Fatalf("LBStrategy 默认应为空，得到 %q", c.LBStrategy)
	}
}

// TestConfig_LBStrategyValidate 验证 LBStrategy 字段在 Validate 中不强制校验
// （Load 中已做回退处理，Validate 不重复校验，保持启动友好）。
func TestConfig_LBStrategyValidate(t *testing.T) {
	c := base()
	c.LBStrategy = "round-robin"
	if err := c.Validate(); err != nil {
		t.Fatalf("LBStrategy=round-robin 应通过 Validate: %v", err)
	}
	c.LBStrategy = "failover"
	if err := c.Validate(); err != nil {
		t.Fatalf("LBStrategy=failover 应通过 Validate: %v", err)
	}
}

// TestConfig_ControlplaneEndpointsBackwardCompat 验证 ControlplaneEndpoints 为空时
// 不影响现有 ControlAddr/ControlAddrs 行为（向后兼容）。
func TestConfig_ControlplaneEndpointsBackwardCompat(t *testing.T) {
	c := base()
	c.Mode = "agent"
	c.ControlAddr = "http://127.0.0.1:8080"
	c.ControlplaneEndpoints = "" // 未配置多控制面
	c.ControlAddrs = ""          // 未配置多控制面
	if err := c.Validate(); err != nil {
		t.Fatalf("向后兼容配置应通过 Validate: %v", err)
	}
}

// TestConfig_DiscoveryBackendValidate 验证发现后端枚举：合法值通过，未知值被拒绝，
// file 后端缺少 --discovery-file 时 fail-fast。
func TestConfig_DiscoveryBackendValidate(t *testing.T) {
	for _, backend := range []string{"", "memory", "static"} {
		c := base()
		c.DiscoveryBackend = backend
		if err := c.Validate(); err != nil {
			t.Fatalf("backend=%q 应通过 Validate: %v", backend, err)
		}
	}

	c := base()
	c.DiscoveryBackend = "file"
	c.DiscoveryFile = "/tmp/opsmesh-discovery.json"
	if err := c.Validate(); err != nil {
		t.Fatalf("backend=file + 路径应通过 Validate: %v", err)
	}

	c = base()
	c.DiscoveryBackend = "file"
	c.DiscoveryFile = ""
	if err := c.Validate(); err == nil {
		t.Fatal("backend=file 缺 --discovery-file 应被拒绝")
	}

	c = base()
	c.DiscoveryBackend = "bogus"
	if err := c.Validate(); err == nil {
		t.Fatal("未知 backend 应被 Validate 拒绝")
	}
}

// TestConfig_DiscoveryEtcdConsulValidate 验证 etcd / consul 后端：缺地址 fail-fast，给全参数通过。
func TestConfig_DiscoveryEtcdConsulValidate(t *testing.T) {
	// etcd：给了 endpoints 通过；缺 endpoints 拒绝。
	c := base()
	c.DiscoveryBackend = "etcd"
	c.DiscoveryEtcdEndpoints = "127.0.0.1:2379,127.0.0.2:2379"
	if err := c.Validate(); err != nil {
		t.Fatalf("backend=etcd + endpoints 应通过 Validate: %v", err)
	}
	c = base()
	c.DiscoveryBackend = "etcd"
	if err := c.Validate(); err == nil {
		t.Fatal("backend=etcd 缺 --discovery-etcd-endpoints 应被拒绝")
	}

	// consul：给了 addr 通过；缺 addr 拒绝；token 可选。
	c = base()
	c.DiscoveryBackend = "consul"
	c.DiscoveryConsulAddr = "127.0.0.1:8500"
	if err := c.Validate(); err != nil {
		t.Fatalf("backend=consul + addr 应通过 Validate: %v", err)
	}
	c = base()
	c.DiscoveryBackend = "consul"
	if err := c.Validate(); err == nil {
		t.Fatal("backend=consul 缺 --discovery-consul-addr 应被拒绝")
	}
}
