// Package logstore 实现 M6 日志检索：集中采集 agent/任务/系统日志，
// 支持按租户 / 设备 / 时间 / 关键字检索。双后端（Memory 环形缓冲 / SQL）。
package logstore

import "time"

// Entry 是一条日志。
type Entry struct {
	ID        int64     `json:"id"`
	TenantID  string    `json:"tenantID"`         // 行级隔离
	DeviceID  string    `json:"deviceID"`         // 来源设备（dev-<ip>）
	AgentID   string    `json:"agentID"`          // 来源 agent
	TaskID    string    `json:"taskID,omitempty"` // 关联任务（可选）
	Timestamp time.Time `json:"timestamp"`
	Level     string    `json:"level"`  // info / warn / error
	Source    string    `json:"source"` // agent / task / system
	Message   string    `json:"message"`
	// AITemplate 是 AI-10 候选日志模板标注（Drain3 模板归一，查询面只增字段）。
	// 仅由 GET 查询路径在响应副本上填充；Append 写入路径强制清空（忽略客户端
	// 自报值），store 落库对象不含该字段内容——存储行为与接线前一致。
	// omitempty：未启用/未标注时响应逐字节与既有行为一致。
	AITemplate *LogAITemplate `json:"aiTemplate,omitempty"`
}

// LogAITemplate 是 AI-10 候选日志模板标注。
type LogAITemplate struct {
	// TemplateID 模板 ID（模板文本 FNV-1a 64 位哈希，16 字符小写十六进制）。
	TemplateID string `json:"templateID"`
	// Template 模板文本，可变位置为 <*>（如 "User <*> login from <*>"）。
	Template string `json:"template"`
	// Count 截至该条解析时归入同模板簇的累计条数（查询窗口内的在线计数）。
	Count int `json:"count"`
}

// Query 是日志检索条件。
type Query struct {
	TenantID string    // 必填（行级隔离）
	DeviceID string    // 可选
	AgentID  string    // 可选
	Level    string    // 可选（info/warn/error）
	Source   string    // 可选
	Keyword  string    // 可选：message LIKE（向后兼容）
	Q        string    // 可选：结构化查询语法（KQL/Lucene 风格，非空时优先于 Keyword）
	From     time.Time // 可选：起始
	To       time.Time // 可选：结束
	Limit    int       // 可选：默认 200，上限 1000
	Offset   int       // 可选：跳过的命中条数（分页游标，>=0）
}
