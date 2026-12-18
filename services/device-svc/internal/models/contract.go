// contract.go — TD-60 device 域对外 HTTP 契约 DTO（D-1/D-2/D-3）。
//
// 权威依据：docs/td60-consistency-2026-11-17.md §6（P0 剩余 3 项）。
// 对齐方向：device-svc 响应向 controlplane 契约看齐（不改 controlplane）——
// 本文件字段名与 internal/proto.DeviceInfo / internal/domain.Device 逐字一致，
// SystemInventory 系列与 internal/proto.SystemInventory（UserInfo/GroupInfo/
// FirewallRule/ServiceInfo）逐字段镜像。
//
// 为什么在 device-svc 侧复制而非 import internal/proto：
// services/device-svc/internal/store/store.go 的 MetricsStore/TaskResultFetcher
// 设计说明明确「返回 any 以避免引入对 controlplane proto 包的跨服务依赖」，
// HTTP 契约 DTO 同理走本地镜像（协议测试钉住键集合，漂移会红）。
package models

import "time"

// DeviceInfo 是 GET /api/v1/devices（列表项，D-1）与 GET /api/v1/devices/{id}
// 详情的 device 对象（D-2）的对外契约 DTO。字段名与 controlplane
// internal/proto.DeviceInfo 逐字一致（切流后前端 DeviceInfo 消费键不空白）。
type DeviceInfo struct {
	DeviceID     string    `json:"deviceID"`
	Segment      string    `json:"segment"`
	TenantID     string    `json:"tenantID"` // 所属租户（与 proto 同名：取自纳管该设备的 agent）
	IP           string    `json:"ip"`
	AgentID      string    `json:"agentID"`    // 纳管该设备的 agent（discovered 候选为空）
	State        string    `json:"state"`      // online / offline / discovered（候选）/ provisioning
	TaskState    string    `json:"taskState"`  // idle / running / done
	Managed      bool      `json:"managed"`    // true=agent 已注册纳管；false=网段发现候选
	LastResult   string    `json:"lastResult"` // success / failed
	LastResultAt time.Time `json:"lastResultAt"`
	Retired      bool      `json:"retired"` // F5 退役标记
	Hostname     string    `json:"hostname"`
	OS           string    `json:"os"`
	Arch         string    `json:"arch"`
	Environment  string    `json:"environment"` // 生产/灾备环境标识（controlplane --environment 盖章）
}

// DeviceInfoFromModel 把 device-svc 内部 Device 模型映射为对外契约 DTO。
//
// 字段映射与遗留差异（TD-60 D-1/D-2 记录，供契约测试与切流对账）：
//   - deviceID ← ID；segment ← Group（两者同语义：设备分组/网段归属，
//     device-svc 命名 Group、controlplane 命名 segment，见 gateway.go 既有注释）；
//   - state ← Status（词表一致：online/offline/discovered/provisioning）；
//   - managed ← AgentID != ""（派生：proto 语义为「agent 已注册纳管才 true」，
//     device-svc 侧 agent 绑定只发生在 provision/register 翻转时，等价）；
//   - hostname ← Name（device-svc 的 Name 即主机名：handleProvisionRegister
//     用 agent 上报的 Hostname 回填 Name）；
//   - taskState/lastResult/lastResultAt 置零值：device-svc 薄客户端不持任务
//     执行面（tasks/results 由 task-svc 管理，见 store.TaskResultFetcher 设计
//     说明），任务状态派生列需任务归属数据，本服务无；切流后该三字段由
//     task-svc 侧数据回填（遗留差异，P1 task 列表分页同一批次收口）；
//   - environment 置零值：environment 由控制面按 --environment 盖章（运维侧
//     配置，见 proto.DeviceInfo.Environment 注释），device-svc 无该配置项。
func DeviceInfoFromModel(d *Device) *DeviceInfo {
	if d == nil {
		return nil
	}
	return &DeviceInfo{
		DeviceID: d.ID,
		Segment:  d.Group,
		TenantID: d.TenantID,
		IP:       d.IP,
		AgentID:  d.AgentID,
		State:    d.Status,
		// TaskState/LastResult/LastResultAt/Environment 刻意留零值（见函数注释）。
		Managed:  d.AgentID != "",
		Retired:  d.Retired,
		Hostname: d.Name,
		OS:       d.OS,
		Arch:     d.Arch,
	}
}

// UserInfo 系统用户（镜像 internal/proto.UserInfo，供 D-3 /system 响应）。
type UserInfo struct {
	Name   string `json:"name"`
	UID    int    `json:"uid"`
	GID    int    `json:"gid"`
	Home   string `json:"home"`
	Shell  string `json:"shell"`
	System bool   `json:"system"` // UID < 1000（Linux 系统用户约定）时为 true
}

// GroupInfo 系统用户组（镜像 internal/proto.GroupInfo）。
type GroupInfo struct {
	Name    string   `json:"name"`
	GID     int      `json:"gid"`
	Members []string `json:"members"`
}

// FirewallRule 防火墙规则（镜像 internal/proto.FirewallRule，iptables/firewalld 统一视图）。
type FirewallRule struct {
	Chain    string `json:"chain"`
	Rule     string `json:"rule"`
	Target   string `json:"target"`
	Protocol string `json:"protocol"`
	Port     string `json:"port"`
	Source   string `json:"source"`
}

// ServiceInfo 服务状态（镜像 internal/proto.ServiceInfo）。
type ServiceInfo struct {
	Name    string `json:"name"`
	Status  string `json:"status"` // running/stopped
	Enabled bool   `json:"enabled"`
}

// SystemInventory 系统清单（镜像 internal/proto.SystemInventory，D-3 响应体）。
// GET /api/v1/devices/{id}/system 返回本结构；数据来源与 controlplane 相同——
// agent 采集的 DeviceMetrics.System（低频节流采集），device-svc 侧经可选注入的
// store.MetricsStore 读取（payload 为 any，gateway 层按 system 键解出）。
type SystemInventory struct {
	Users           []UserInfo     `json:"users"`
	Groups          []GroupInfo    `json:"groups"`
	Firewall        []FirewallRule `json:"firewall"`
	Services        []ServiceInfo  `json:"services"`        // 与 DeviceMetrics.Services 同源
	FirewallBackend string         `json:"firewallBackend"` // iptables / firewalld / none
	CollectedAt     time.Time      `json:"collectedAt"`
}
