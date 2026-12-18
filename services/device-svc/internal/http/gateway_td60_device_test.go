// gateway_td60_device_test.go — TD-60 device 域契约 P0（D-1/D-2/D-3）字段级一致性测试。
//
// 权威依据：docs/td60-consistency-2026-11-17.md §6（§3.2 差异表 D-1/D-2/D-3）。
// 断言形式：device-svc 响应的 JSON 键集合与 controlplane 契约结构
// （internal/proto.DeviceInfo / internal/domain.Device / internal/proto.SystemInventory）
// 完全一致（=，不仅 ⊆）；字段值断言钉住 models.DeviceInfoFromModel 的映射语义。
// 排期依据：docs/projects/TD-60-cutover-schedule.md §10 P9「D-1/D-2/D-3 契约测试红转绿」。
package http

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/device-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
)

// deviceInfoContractKeys 是 controlplane GET /api/v1/devices 列表项与
// GET /api/v1/devices/{id} 详情 device 对象的契约键集（镜像
// internal/proto.DeviceInfo 与 internal/domain.Device 的 json tag，逐字一致）。
// 契约键若在 controlplane 侧增删，此处须同步——键集合断言是「=」而非「⊆」，
// 双侧任一漂移都会红（审计 §7 第 1 条的守卫意图）。
var deviceInfoContractKeys = []string{
	"deviceID", "segment", "tenantID", "ip", "agentID",
	"state", "taskState", "managed", "lastResult", "lastResultAt",
	"retired", "hostname", "os", "arch", "environment",
}

// systemInventoryContractKeys 是 GET /api/v1/devices/{id}/system 的契约键集
// （镜像 internal/proto.SystemInventory）。
var systemInventoryContractKeys = []string{
	"users", "groups", "firewall", "services", "firewallBackend", "collectedAt",
}

// assertTD60KeySet 断言对象键集合与 want 完全相等（无缺、无多）。
func assertTD60KeySet(t *testing.T, raw []byte, want []string) map[string]json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("响应解析失败: %v; body=%s", err, raw)
	}
	got := make([]string, 0, len(obj))
	for k := range obj {
		got = append(got, k)
	}
	slices.Sort(got)
	w := append([]string(nil), want...)
	slices.Sort(w)
	if !slices.Equal(got, w) {
		t.Fatalf("键集合 = %v, want %v（controlplane 契约）", got, w)
	}
	return obj
}

// seedTD60Device 注册一台字段齐全的种子设备（含派生对照：另一台无 AgentID）。
func seedTD60Device(t *testing.T) *http.ServeMux {
	t.Helper()
	ms := store.NewMemoryStore()
	ms.RegisterDevice(&models.Device{
		ID: "dev-full", TenantID: "default", Name: "web-01", IP: "10.0.0.1",
		OS: "linux", Arch: "amd64", Status: "online", AgentID: "ag-1",
		Group: "segment-a", Retired: false,
	})
	// 无 AgentID（网段发现候选）：managed 应派生为 false。
	ms.RegisterDevice(&models.Device{
		ID: "dev-cand", TenantID: "default", Name: "cand-01", IP: "10.0.0.2",
		Status: "discovered", Group: "segment-a",
	})
	g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
	mux := http.NewServeMux()
	g.RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })
	return mux
}

// TestTD60D1_DeviceListFieldContract 钉住 D-1：GET /api/v1/devices 列表项
// 键集合 == proto.DeviceInfo 契约键集，且映射值语义正确。
func TestTD60D1_DeviceListFieldContract(t *testing.T) {
	mux := seedTD60Device(t)

	rec := doReq(t, mux, http.MethodGet, "/api/v1/devices", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list devices: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var snap map[string][]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("list 响应解析失败: %v", err)
	}
	items := snap["segment-a"] // Group 作 segment 分桶键
	if len(items) != 2 {
		t.Fatalf("segment-a 桶应含 2 台设备，实际 %d: %s", len(items), rec.Body.String())
	}

	var managedItem map[string]any
	var candidateItem map[string]any
	for _, raw := range items {
		obj := assertTD60KeySet(t, raw, deviceInfoContractKeys)
		if obj["deviceID"] == nil {
			t.Fatalf("列表项缺 deviceID: %s", raw)
		}
		var id string
		if err := json.Unmarshal(obj["deviceID"], &id); err != nil {
			t.Fatalf("deviceID 解析失败: %v", err)
		}
		switch id {
		case "dev-full":
			managedItem = toAnyMap(t, obj)
		case "dev-cand":
			candidateItem = toAnyMap(t, obj)
		}
	}
	if managedItem == nil || candidateItem == nil {
		t.Fatalf("列表缺少 dev-full 或 dev-cand: %s", rec.Body.String())
	}

	// 映射值断言（models.DeviceInfoFromModel 语义）。
	if managedItem["segment"] != "segment-a" { // ← Group
		t.Fatalf("segment ← Group 失真: %v", managedItem["segment"])
	}
	if managedItem["state"] != "online" { // ← Status（词表一致）
		t.Fatalf("state ← Status 失真: %v", managedItem["state"])
	}
	if managedItem["hostname"] != "web-01" { // ← Name
		t.Fatalf("hostname ← Name 失真: %v", managedItem["hostname"])
	}
	if managedItem["managed"] != true { // 派生：AgentID != ""
		t.Fatalf("有绑定 agent 的设备 managed 应为 true: %v", managedItem["managed"])
	}
	if candidateItem["managed"] != false {
		t.Fatalf("发现候选（无 AgentID）managed 应为 false: %v", candidateItem["managed"])
	}
	if candidateItem["state"] != "discovered" {
		t.Fatalf("候选设备 state 应为 discovered: %v", candidateItem["state"])
	}
	// 薄客户端无任务面/环境盖章数据：置零值而非缺键（键集合断言已保证键在）。
	if managedItem["taskState"] != "" || managedItem["lastResult"] != "" {
		t.Fatalf("taskState/lastResult 应为零值（遗留差异见 DeviceInfoFromModel 注释）: %v / %v",
			managedItem["taskState"], managedItem["lastResult"])
	}
	if managedItem["environment"] != "" {
		t.Fatalf("environment 应为零值（controlplane --environment 盖章字段）: %v", managedItem["environment"])
	}
}

// TestTD60D2_DeviceDetailFieldContract 钉住 D-2：GET /api/v1/devices/{id} 聚合响应
// 顶层键 {device,tasks,results}，device 对象键集合 == domain.Device 契约键集。
func TestTD60D2_DeviceDetailFieldContract(t *testing.T) {
	mux := seedTD60Device(t)

	rec := doReq(t, mux, http.MethodGet, "/api/v1/devices/dev-full", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get device: got %d, body=%s", rec.Code, rec.Body.String())
	}
	obj := assertTD60KeySet(t, rec.Body.Bytes(), []string{"device", "tasks", "results"})

	devObj := assertTD60KeySet(t, obj["device"], deviceInfoContractKeys)
	dev := toAnyMap(t, devObj)
	if dev["deviceID"] != "dev-full" {
		t.Fatalf("device.deviceID = %v, want dev-full", dev["deviceID"])
	}
	if dev["agentID"] != "ag-1" || dev["ip"] != "10.0.0.1" {
		t.Fatalf("device.agentID/ip 失真: %v / %v", dev["agentID"], dev["ip"])
	}
	if dev["managed"] != true || dev["state"] != "online" {
		t.Fatalf("device.managed/state 失真: %v / %v", dev["managed"], dev["state"])
	}

	// 不存在：404（与 controlplane 同）。
	rec = doReq(t, mux, http.MethodGet, "/api/v1/devices/no-such", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get missing device: got %d, want 404", rec.Code)
	}
}

// TestTD60D3_DeviceSystemEndpoint 钉住 D-3：GET /api/v1/devices/{id}/system
// 与 controlplane handleDeviceSystemInfo 语义对齐（200 形状 / 404 文案 / 租户隔离）。
func TestTD60D3_DeviceSystemEndpoint(t *testing.T) {
	t.Run("未注入 MetricsStore：404 且文案与 controlplane 逐字一致", func(t *testing.T) {
		mux := seedTD60Device(t)
		rec := doReq(t, mux, http.MethodGet, "/api/v1/devices/dev-full/system?tenantID=default", "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("no metrics store: got %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("响应解析失败: %v", err)
		}
		// controlplane system_ops.go:73-75 的原文案。
		want := "no system inventory yet (agent may not have reported; first collection within 5min)"
		if resp.Error != want {
			t.Fatalf("error 文案 = %q, want %q", resp.Error, want)
		}
	})

	t.Run("MetricsStore 带 system 清单：200 且键集 == proto.SystemInventory", func(t *testing.T) {
		ms := store.NewMemoryStore()
		ms.RegisterDevice(&models.Device{ID: "dev-full", TenantID: "default", IP: "10.0.0.1", Status: "online"})
		g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
		collected := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
		g.SetMetricsStore(&fakeMetricsStore{latest: map[string]any{
			"deviceID": "dev-full",
			"system": map[string]any{
				"users":           []map[string]any{{"name": "root", "uid": 0, "gid": 0, "system": true}},
				"groups":          []map[string]any{{"name": "wheel", "gid": 10, "members": []string{"root"}}},
				"firewall":        []map[string]any{{"chain": "INPUT", "target": "ACCEPT", "protocol": "tcp", "port": "22"}},
				"services":        []map[string]any{{"name": "sshd", "status": "running", "enabled": true}},
				"firewallBackend": "iptables",
				"collectedAt":     collected.Format(time.RFC3339Nano),
			},
		}})
		mux := http.NewServeMux()
		g.RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })

		rec := doReq(t, mux, http.MethodGet, "/api/v1/devices/dev-full/system?tenantID=default", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("system with store: got %d, body=%s", rec.Code, rec.Body.String())
		}
		obj := assertTD60KeySet(t, rec.Body.Bytes(), systemInventoryContractKeys)
		inv := toAnyMap(t, obj)
		if inv["firewallBackend"] != "iptables" {
			t.Fatalf("firewallBackend 失真: %v", inv["firewallBackend"])
		}
		users, ok := inv["users"].([]any)
		if !ok || len(users) != 1 {
			t.Fatalf("users 应含 1 条: %v", inv["users"])
		}
		if _, err := time.Parse(time.RFC3339, inv["collectedAt"].(string)); err != nil {
			t.Fatalf("collectedAt 应为 RFC3339: %v", inv["collectedAt"])
		}
	})

	t.Run("metrics 无 system 清单：404（agent 未上报过）", func(t *testing.T) {
		ms := store.NewMemoryStore()
		ms.RegisterDevice(&models.Device{ID: "dev-full", TenantID: "default", IP: "10.0.0.1", Status: "online"})
		g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
		g.SetMetricsStore(&fakeMetricsStore{latest: map[string]any{"deviceID": "dev-full", "cpu": 42.5}})
		mux := http.NewServeMux()
		g.RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })

		rec := doReq(t, mux, http.MethodGet, "/api/v1/devices/dev-full/system?tenantID=default", "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("metrics without system: got %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("设备不存在：404；租户不匹配：403", func(t *testing.T) {
		mux := seedTD60Device(t)
		rec := doReq(t, mux, http.MethodGet, "/api/v1/devices/no-such/system?tenantID=default", "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing device: got %d, want 404", rec.Code)
		}
		rec = doReq(t, mux, http.MethodGet, "/api/v1/devices/dev-full/system?tenantID=other", "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("tenant mismatch: got %d, want 403", rec.Code)
		}
	})
}

// toAnyMap 把 json.RawMessage 映射表转成 any 值映射（便于值断言）。
func toAnyMap(t *testing.T, obj map[string]json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("re-marshal 失败: %v", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal 失败: %v", err)
	}
	return out
}
