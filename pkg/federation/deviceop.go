// Package federation 提供联邦设备操作转发的共享线协议（controlplane 与 device-svc 共用单一权威）。
//
// 背景：TD-60 device 域切流前置要求「federation 下沉」——device-svc 需要等价的入站设备操作
// 执行能力。历史上路径常量、op 白名单、payload 与 netsec capability 映射只存在于
// internal/controlplane/federation_device.go；抽到本包后两侧引用同一份定义，避免白名单
// 或字段名各写一份后漂移。
//
// 验签 / nonce 防重放 / per-peer 密钥解析等密码学原语仍在 pkg/auth
// （VerifyFederationSignatureAny、NonceCache、FederationPeerResolver 等），本包只约定
// 「设备操作的线协议」。
package federation

import (
	"strings"

	"github.com/Levango7/OpsMesh/pkg/netsec"
)

// DeviceOpPath 设备操作转发的联邦端点路径（controlplane 出站/入站与 device-svc 入站共用）。
const DeviceOpPath = "/api/v1/federation/forward/device-op"

// deviceOps 设备操作白名单（与 server_devices.go / netsec_ext_ops.go / cmdb_collector.go
// 的真实操作一一对应）：
//   - retire：DELETE /api/v1/devices/{id}
//   - provision：POST /api/v1/devices/{id}/provision
//   - metrics：GET /api/v1/devices/{id}/metrics
//   - system：GET /api/v1/devices/{id}/system
//   - netsec：POST /api/v1/netsec/{capability}
//   - cmdb-discover：POST /api/v1/cmdb/collect
var deviceOps = map[string]bool{
	"retire":        true,
	"provision":     true,
	"metrics":       true,
	"system":        true,
	"netsec":        true,
	"cmdb-discover": true,
}

const deviceOpNames = "retire|provision|metrics|system|netsec|cmdb-discover"

// IsAllowedDeviceOp 判断 op 是否在白名单内。
func IsAllowedDeviceOp(op string) bool { return deviceOps[op] }

// DeviceOpNames 返回白名单的稳定排序文案（错误信息用）。
func DeviceOpNames() string { return deviceOpNames }

// DeviceOpPayload 设备操作参数（payload 为 JSON 字节，按 op 取用相关字段）。
type DeviceOpPayload struct {
	DeviceID   string `json:"deviceID"`
	Range      string `json:"range"`      // metrics：15m/1h/2h/6h/24h
	Capability string `json:"capability"` // netsec：ips/siem/honeypot/traffic/vpn/zerotrust
	Action     string `json:"action"`     // netsec：动作名
}

// NetSecCapability 把 wire 上的 capability 名映射到 pkg/netsec 能力与本地路由段。
func NetSecCapability(name string) (netsec.Capability, string, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ips", "ips_ids", "ids":
		return netsec.CapIPSIDS, "ips", true
	case "siem":
		return netsec.CapSIEM, "siem", true
	case "honeypot":
		return netsec.CapHoneypot, "honeypot", true
	case "traffic", "traffic_shaping":
		return netsec.CapTrafficShaping, "traffic", true
	case "vpn":
		return netsec.CapVPN, "vpn", true
	case "zerotrust", "zero-trust":
		return netsec.CapZeroTrust, "zerotrust", true
	default:
		return "", "", false
	}
}
