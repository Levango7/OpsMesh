// gateway_td60_device_p2_test.go — TD-60 device 域 P2（D-7）语义对齐测试。
//
//   - D-7：DELETE /api/v1/devices/{id} 响应体含 deviceID（与 controlplane
//     server_devices.go handleRetireDevice 逐字一致）；
//   - D-8：GET /api/v1/devices/{id}/metrics 无数据 = 404 + controlplane 原文案
//     （由 gateway_test.go TestDeviceMetrics_NoDataAligned404 覆盖）。
package http

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Levango7/OpsMesh/services/device-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/device-svc/internal/store"
)

// TestDeviceRetire_ResponseHasDeviceID（D-7）：退役响应 {status,deviceID} 键集合
// 与 controlplane 完全一致；不存在设备的 DELETE 仍 404。
func TestDeviceRetire_ResponseHasDeviceID(t *testing.T) {
	ms := store.NewMemoryStore()
	ms.RegisterDevice(&models.Device{ID: "dev-retire", TenantID: "default", IP: "10.0.0.9", Status: "online"})
	g := NewGateway(ms, ms, ms, ms, ms, "https://opsmesh.example.com:8443")
	mux := http.NewServeMux()
	g.RegisterRoutes(mux, func(h http.Handler) http.Handler { return h })

	rec := doReq(t, mux, http.MethodDelete, "/api/v1/devices/dev-retire", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("retire = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("退役响应解析失败: %v; body=%s", err, rec.Body.String())
	}
	if len(resp) != 2 || resp["status"] != "retired" || resp["deviceID"] != "dev-retire" {
		t.Fatalf("退役响应与 controlplane 契约不符: %v（D-7：缺 deviceID 即漂移）", resp)
	}

	// 不存在设备：404（两侧一致）。
	if rec := doReq(t, mux, http.MethodDelete, "/api/v1/devices/dev-retire", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("重复 retire = %d, want 404", rec.Code)
	}
}
