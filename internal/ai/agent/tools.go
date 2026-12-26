// Package agent 工具调用框架
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	gateway "github.com/Levango7/OpsMesh/internal/ai/gateway"
	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/knowledge"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// ErrToolNotWired 表示工具尚未接入真实后端。
//
// 默认工具集此前一律返回硬编码样例（hostname web-01、ip 192.168.1.10、
// task_id task-12345、metric 75.3、CVE-2024-XXXX），调用方拿到 200 与
// 「看起来像真的」的数据，LLM 还会把它当观测结果继续推理并写进结论——
// 比直接失败更危险。现在显式报未接线：HTTP 侧映射 501，/tools 标 implemented:false。
var ErrToolNotWired = errors.New("工具尚未接入后端")

// NotWiredTool 由未接线的工具实现，供 /tools 输出 implemented 判据
// （前端据此置灰，而不是摆出一列「能点但全是假数据」的工具）。
type NotWiredTool interface {
	Tool
	NotWired() bool
}

// IsToolWired 报告工具是否已接入后端；未实现 NotWiredTool 的按已接入处理。
func IsToolWired(t Tool) bool {
	nw, ok := t.(NotWiredTool)
	return !ok || !nw.NotWired()
}

// notWired 统一包装哨兵，保留「哪个工具没接」的可观测性。
func notWired(name string) error {
	return fmt.Errorf("%s: %w", name, ErrToolNotWired)
}

// NotWired 按依赖判空自报接线状态（契约保留，供 LLM 选择与前端置灰）：
// 只读三件套在装配方注入了对应后端依赖时才视为已接线；deps 为 nil（独立使用/
// 单测的 DefaultToolRegistry 路径）时与未接线完全一致。副作用三件套
// （execute_command/create_ticket/web_search）恒未接线，原因见各自 Execute 注释。
func (t *QueryDeviceTool) NotWired() bool     { return t.deps == nil || t.deps.Devices == nil }
func (t *QueryMetricsTool) NotWired() bool    { return t.deps == nil || t.deps.Devices == nil }
func (t *ExecuteCommandTool) NotWired() bool  { return true }
func (t *SearchKnowledgeTool) NotWired() bool { return t.deps == nil || t.deps.Knowledge == nil }
func (t *WebSearchTool) NotWired() bool       { return true }
func (t *CreateTicketTool) NotWired() bool    { return true }

// DeviceReader 内置工具所需的设备只读依赖（store.Store 的方法子集；
// 由 controlplane 装配方注入，工具不自行发现后端）。
type DeviceReader interface {
	Device(ctx context.Context, id string) *proto.DeviceInfo
	DeviceMetrics(ctx context.Context, deviceID string) *proto.DeviceMetrics
	DeviceMetricsHistory(ctx context.Context, deviceID string, since time.Time) []proto.DeviceMetrics
}

// KnowledgeSearcher 内置工具所需的知识检索依赖（由装配方注入
// knowledge.HybridRetriever，与 /api/v1/knowledge/search 同一条检索路径）。
type KnowledgeSearcher interface {
	Retrieve(ctx context.Context, query string, filter map[string]interface{}) ([]knowledge.KnowledgeDoc, error)
}

// ToolDeps 内置工具的后端依赖集合。任一项为 nil ⇒ 对应工具保持 notWired
// （/tools 置灰、调用返回 ErrToolNotWired）。接线与否完全由装配方传入的
// 依赖决定，工具自身不做任何隐式发现，也不新增配置开关。
type ToolDeps struct {
	Devices   DeviceReader      // query_device / query_metrics
	Knowledge KnowledgeSearcher // search_knowledge
}

// Tool 工具接口
type Tool interface {
	Name() string
	Description() string
	Parameters() map[string]interface{}
	CheckPermission(agentCtx AgentContext) bool
	Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error)
}

// ToolRegistry 工具注册表
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]Tool)}
}

func (tr *ToolRegistry) Register(tool Tool) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.tools[tool.Name()] = tool
}

func (tr *ToolRegistry) Get(name string) (Tool, bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	t, ok := tr.tools[name]
	return t, ok
}

func (tr *ToolRegistry) List() []Tool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]Tool, 0, len(tr.tools))
	for _, t := range tr.tools {
		out = append(out, t)
	}
	return out
}

func (tr *ToolRegistry) ToGatewayTools() []gateway.Tool {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	out := make([]gateway.Tool, 0, len(tr.tools))
	for _, t := range tr.tools {
		tool := gateway.Tool{}
		tool.Type = "function"
		tool.Function.Name = t.Name()
		tool.Function.Description = t.Description()
		tool.Function.Parameters = t.Parameters()
		out = append(out, tool)
	}
	return out
}

// ============================================================================
// 内置工具实现
// ============================================================================

// QueryDeviceTool 查询设备信息
type QueryDeviceTool struct{ deps *ToolDeps }

func (t *QueryDeviceTool) Name() string { return "query_device" }
func (t *QueryDeviceTool) Description() string {
	return "查询设备详细信息，包括 CPU/内存/磁盘/网络指标、状态、Agent 信息"
}
func (t *QueryDeviceTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"device_id": map[string]interface{}{
				"type":        "string",
				"description": "设备 ID",
			},
		},
		"required": []string{"device_id"},
	}
}
func (t *QueryDeviceTool) CheckPermission(agentCtx AgentContext) bool { return true }
func (t *QueryDeviceTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	if t.deps == nil || t.deps.Devices == nil {
		return nil, notWired(t.Name())
	}
	deviceID := inputString(input, "device_id")
	if deviceID == "" {
		return nil, errors.New("device_id is required")
	}
	dev := t.deps.Devices.Device(ctx, deviceID)
	if dev == nil {
		return nil, fmt.Errorf("设备不存在: %s", deviceID)
	}
	// 租户隔离与 controlplane.handleDeviceMetrics 同口径：调用方带租户时，
	// 他租户设备一律拒绝；错误文案不区分「不存在/无权」，不泄露他租户设备的存在性。
	if agentCtx.TenantID != "" && dev.TenantID != agentCtx.TenantID {
		return nil, fmt.Errorf("设备不存在或无权访问: %s", deviceID)
	}
	// metrics 为 nil（显式 nil interface，JSON null）表示该设备尚未上报指标
	//（agent 未到首个采集周期），如实返回而非报错。
	out := map[string]interface{}{"device": dev, "metrics": nil}
	if m := t.deps.Devices.DeviceMetrics(ctx, deviceID); m != nil {
		out["metrics"] = m
	}
	return out, nil
}

// QueryMetricsTool 查询监控指标
type QueryMetricsTool struct{ deps *ToolDeps }

func (t *QueryMetricsTool) Name() string { return "query_metrics" }
func (t *QueryMetricsTool) Description() string {
	return "查询设备或集群的监控指标时序数据"
}
func (t *QueryMetricsTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"target": map[string]interface{}{
				"type":        "string",
				"description": "查询目标 (device_id 或 cluster_id)",
			},
			"metric": map[string]interface{}{
				"type":        "string",
				"description": "指标名称 (cpu/memory/disk/network)",
			},
			"range": map[string]interface{}{
				"type":        "string",
				"description": "时间范围 (15m/1h/2h/6h/24h)",
			},
		},
		"required": []string{"target", "metric"},
	}
}
func (t *QueryMetricsTool) CheckPermission(agentCtx AgentContext) bool { return true }
func (t *QueryMetricsTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	if t.deps == nil || t.deps.Devices == nil {
		return nil, notWired(t.Name())
	}
	target := inputString(input, "target")
	metric := inputString(input, "metric")
	if target == "" {
		return nil, errors.New("target is required")
	}
	if metric == "" {
		return nil, errors.New("metric is required")
	}
	switch strings.ToLower(metric) {
	case "cpu", "memory", "disk", "network":
	default:
		return nil, fmt.Errorf("不支持的指标 %q，支持: cpu/memory/disk/network", metric)
	}
	dev := t.deps.Devices.Device(ctx, target)
	if dev == nil {
		return nil, fmt.Errorf("设备不存在: %s", target)
	}
	if agentCtx.TenantID != "" && dev.TenantID != agentCtx.TenantID {
		return nil, fmt.Errorf("设备不存在或无权访问: %s", target)
	}

	rangeStr := inputString(input, "range")
	if rangeStr == "" {
		m := t.deps.Devices.DeviceMetrics(ctx, target)
		if m == nil {
			return nil, fmt.Errorf("暂无指标数据（agent 可能尚未上报）: %s", target)
		}
		return map[string]interface{}{
			"deviceID": target,
			"metric":   strings.ToLower(metric),
			"range":    "",
			"latest":   projectMetricsSample(metric, *m),
			"count":    1,
		}, nil
	}
	since, ok := parseMetricsRange(rangeStr)
	if !ok {
		return nil, errors.New("invalid range, supported: 15m, 1h, 2h, 6h, 24h")
	}
	samples := t.deps.Devices.DeviceMetricsHistory(ctx, target, since)
	if len(samples) == 0 {
		return nil, fmt.Errorf("时间范围 %s 内无指标历史（agent 可能尚未上报或历史已过期）", rangeStr)
	}
	projected := make([]interface{}, 0, len(samples))
	for i := range samples {
		projected = append(projected, projectMetricsSample(metric, samples[i]))
	}
	return map[string]interface{}{
		"deviceID": target,
		"metric":   strings.ToLower(metric),
		"range":    rangeStr,
		"samples":  projected,
		"count":    len(projected),
	}, nil
}

// ExecuteCommandTool 执行远程命令 (需要审批)
type ExecuteCommandTool struct{}

func (t *ExecuteCommandTool) Name() string { return "execute_command" }
func (t *ExecuteCommandTool) Description() string {
	return "在远程设备执行 shell 命令（高风险操作，需要审批）"
}
func (t *ExecuteCommandTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"device_id": map[string]interface{}{
				"type":        "string",
				"description": "目标设备 ID",
			},
			"command": map[string]interface{}{
				"type":        "string",
				"description": "要执行的命令",
			},
		},
		"required": []string{"device_id", "command"},
	}
}

// CheckPermission 高危工具（远程 shell）按 RBAC 的 task:write 把关，与 controlplane
// 下发任务同权。此前它恒返回 true 并自陈「简化：实际应检查 permissions」——那是个
// 空壳：任何能驱动 Agent 的身份都拿到了远程执行能力。现在 **缺字段即拒**（fail-closed），
// 权限集合由 handler 从已验签角色派生（见 permissionsForRoles）。
func (t *ExecuteCommandTool) CheckPermission(agentCtx AgentContext) bool {
	return hasPermission(agentCtx, "task:write")
}

// hasPermission 读 AgentContext.Metadata["permissions"]。
// 接受 []string 与 []interface{}（经 JSON 反序列化后的形态）两种载体；
// 键缺失、类型不认识、空集合一律视为无权限——宁可拒一个漏传字段的调用，
// 不放过一个默认放行的远程执行。
func hasPermission(agentCtx AgentContext, perm string) bool {
	raw, ok := agentCtx.Metadata["permissions"]
	if !ok {
		return false
	}
	switch v := raw.(type) {
	case []string:
		return containsString(v, perm)
	case []interface{}:
		list := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				list = append(list, s)
			}
		}
		return containsString(list, perm)
	default:
		return false
	}
}
func (t *ExecuteCommandTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	// 保持未接线（刻意为之，不是欠账）：仓内唯一合规的命令落地路径是
	// aiops 提案（SubmitRemediationProposal 恒 ApprovalRequired=true，本身不调用
	// CreateTask：高危 LEVEE 路由写 ai_change_outbox 交 LEVEE 审批/执行，非高危
	// opsmesh_local 路由仅返回提案预览与内存历史，均不直接产出可领取任务；
	// 且 Alert/Evidence 至少一项必填——裸 LLM 命令没有证据，硬接等于绕过证据要求
	// 伪造一条 L3 旁路；autoExecute 直连已被 P0-0 撤销）。
	// 在 Agent 工具面拿到调用方证据链之前，这里必须继续报未接线。
	return nil, notWired(t.Name())
}

// SearchKnowledgeTool 搜索知识库
type SearchKnowledgeTool struct{ deps *ToolDeps }

func (t *SearchKnowledgeTool) Name() string { return "search_knowledge" }
func (t *SearchKnowledgeTool) Description() string {
	return "搜索运维知识库（Runbook/告警历史/设备文档/变更记录）"
}
func (t *SearchKnowledgeTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "搜索查询",
			},
			"top_k": map[string]interface{}{
				"type":        "integer",
				"description": "返回结果数量",
			},
		},
		"required": []string{"query"},
	}
}
func (t *SearchKnowledgeTool) CheckPermission(agentCtx AgentContext) bool { return true }
func (t *SearchKnowledgeTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	if t.deps == nil || t.deps.Knowledge == nil {
		return nil, notWired(t.Name())
	}
	query := inputString(input, "query")
	if query == "" {
		return nil, errors.New("query is required")
	}
	// 检索按调用方租户作用域（与 /api/v1/knowledge/search 同口径）：
	// HybridRetriever 从 ctx 读租户，裸 ctx 只会命中 default 租户。
	kctx := authctx.NewContext(ctx, authctx.Context{TenantID: agentCtx.TenantID})
	docs, err := t.deps.Knowledge.Retrieve(kctx, query, nil)
	if err != nil {
		return nil, fmt.Errorf("知识检索失败: %w", err)
	}
	if topK, ok := inputInt(input, "top_k"); ok && topK > 0 {
		if topK > maxKnowledgeTopK {
			topK = maxKnowledgeTopK
		}
		if topK < len(docs) {
			docs = docs[:topK]
		}
	}
	out := make([]map[string]interface{}, 0, len(docs))
	for _, d := range docs {
		item := map[string]interface{}{
			"id":      d.ID,
			"source":  string(d.Source),
			"title":   d.Title,
			"excerpt": truncateRunes(d.Content, knowledgeExcerptRunes),
			"score":   d.Score,
		}
		if d.Citation != nil {
			item["citation"] = map[string]interface{}{
				"source":    string(d.Citation.Source),
				"sourceId":  d.Citation.SourceID,
				"excerpt":   d.Citation.Excerpt,
				"relevance": d.Citation.Relevance,
			}
		}
		out = append(out, item)
	}
	// 刻意不回传 Embedding/Metadata 全量：LLM 上下文只需要标题、摘要、来源与相关度。
	return map[string]interface{}{
		"documents": out,
		"count":     len(out),
	}, nil
}

// WebSearchTool 联网搜索
type WebSearchTool struct{}

func (t *WebSearchTool) Name() string { return "web_search" }
func (t *WebSearchTool) Description() string {
	return "联网搜索最新信息（CVE/厂商公告/社区最佳实践）"
}
func (t *WebSearchTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "搜索关键词",
			},
		},
		"required": []string{"query"},
	}
}
func (t *WebSearchTool) CheckPermission(agentCtx AgentContext) bool { return true }
func (t *WebSearchTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	// 保持未接线（刻意为之）：仓内没有可配置的搜索引擎后端（无任何 provider/API key
	// 约定），internal/egress 的 SSRF 防护 client 是通用出网出口而非搜索能力。
	// 在引入明确的搜索后端配置之前，硬造一个「LLM 关键词 → 外呼某搜索引擎」的
	// 出网面属于新增攻击面，不做。
	return nil, notWired(t.Name())
}

// CreateTicketTool 创建工单
type CreateTicketTool struct{}

func (t *CreateTicketTool) Name() string { return "create_ticket" }
func (t *CreateTicketTool) Description() string {
	return "创建运维工单（故障/变更/请求）"
}
func (t *CreateTicketTool) Parameters() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"title": map[string]interface{}{
				"type":        "string",
				"description": "工单标题",
			},
			"description": map[string]interface{}{
				"type":        "string",
				"description": "工单描述",
			},
			"priority": map[string]interface{}{
				"type":        "string",
				"description": "优先级 (low/medium/high/critical)",
			},
		},
		"required": []string{"title", "description"},
	}
}
func (t *CreateTicketTool) CheckPermission(agentCtx AgentContext) bool { return true }
func (t *CreateTicketTool) Execute(ctx context.Context, input map[string]interface{}, agentCtx AgentContext) (interface{}, error) {
	// 保持未接线（刻意为之）：仓内没有独立的「工单」实体，最近似的是 task-svc 任务
	// 创建（POST /api/v1/tasks → svcproxy 远端创建）。那是高权限副作用路径：工具层
	// 只有从已验签角色派生的权限集合（Metadata），没有可安全传递给 task-svc 的完整
	// 调用方身份/审计上下文，也没有既有审批包装可供工具直连。按纪律宁可保持
	// notWired，也不在 Agent 面开一条绕过任务权限与审计的建单直连。
	return nil, notWired(t.Name())
}

// NewBuiltinToolRegistry 创建内置工具注册表并注入后端依赖。deps 为 nil（或其中
// 某项为 nil）时对应工具保持 notWired——接线与否由装配方依赖决定，行为面最小。
func NewBuiltinToolRegistry(deps *ToolDeps) *ToolRegistry {
	tr := NewToolRegistry()
	tr.Register(&QueryDeviceTool{deps: deps})
	tr.Register(&QueryMetricsTool{deps: deps})
	tr.Register(&ExecuteCommandTool{})
	tr.Register(&SearchKnowledgeTool{deps: deps})
	tr.Register(&WebSearchTool{})
	tr.Register(&CreateTicketTool{})
	return tr
}

// DefaultToolRegistry 创建默认工具注册表（不注入任何后端依赖 ⇒ 六个工具全部
// 未接线，保持独立使用与单测的向后兼容路径）。
func DefaultToolRegistry() *ToolRegistry {
	return NewBuiltinToolRegistry(nil)
}

// containsString 是小集合的去重辅助（工具名列表本就几项）。
func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// ============================================================================
// 工具入参解析与指标投影辅助
// ============================================================================

// maxKnowledgeTopK 限制 search_knowledge 单次返回上限（检索器自身上界之外的工具面护栏）。
const maxKnowledgeTopK = 50

// knowledgeExcerptRunes 每条知识文档回传给 LLM 的正文摘要长度（按字符截断，防长文档撑爆上下文）。
const knowledgeExcerptRunes = 300

// inputString 从工具入参取字符串（LLM 输出经 JSON 反序列化后只有 string/float64
// 等基本形态）；缺键或类型不符返回空串，由调用方按必填校验拒绝。
func inputString(input map[string]interface{}, key string) string {
	v, ok := input[key]
	if !ok {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// inputInt 从工具入参取整数（JSON 反序列化的整数为 float64 形态）。
func inputInt(input map[string]interface{}, key string) (int, bool) {
	v, ok := input[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

// parseMetricsRange 解析 range 参数为查询起始时间（since = now - duration）。
// 口径与 controlplane.device_metrics.go 的同名函数逐条一致（15m/1h/2h/6h/24h，
// 不区分大小写）；两侧各自持有同一份小表，改动必须同步，避免工具与 HTTP 面
// 对同一 range 参数给出不同答案。
func parseMetricsRange(s string) (time.Time, bool) {
	now := time.Now()
	switch strings.ToLower(s) {
	case "15m":
		return now.Add(-15 * time.Minute), true
	case "1h":
		return now.Add(-1 * time.Hour), true
	case "2h":
		return now.Add(-2 * time.Hour), true
	case "6h":
		return now.Add(-6 * time.Hour), true
	case "24h":
		return now.Add(-24 * time.Hour), true
	}
	return time.Time{}, false
}

// projectMetricsSample 把一条 DeviceMetrics 按指标名投影成紧凑对象（LLM 上下文
// 只需要该指标的数值，不必回传整机全量快照）。metric 必须已通过调用方白名单校验。
func projectMetricsSample(metric string, m proto.DeviceMetrics) interface{} {
	switch strings.ToLower(metric) {
	case "cpu":
		return map[string]interface{}{
			"at": m.CollectedAt, "usage": m.CPU.Usage,
			"cores": m.CPU.Cores, "model": m.CPU.Model,
		}
	case "memory":
		return map[string]interface{}{
			"at": m.CollectedAt, "usage": m.Memory.Usage,
			"usedMB": m.Memory.Used, "totalMB": m.Memory.Total, "availableMB": m.Memory.Available,
		}
	case "disk":
		var total, used, free uint64
		for _, d := range m.Disks {
			total += d.Total
			used += d.Used
			free += d.Free
		}
		var usage float64
		if total > 0 {
			usage = float64(used) / float64(total) * 100
		}
		return map[string]interface{}{
			"at": m.CollectedAt, "usage": usage,
			"totalGB": total, "usedGB": used, "freeGB": free, "mounts": len(m.Disks),
		}
	case "network":
		var rx, tx uint64
		for _, n := range m.Network {
			rx += n.RxBytes
			tx += n.TxBytes
		}
		return map[string]interface{}{
			"at": m.CollectedAt, "rxBytes": rx, "txBytes": tx,
		}
	default:
		return nil
	}
}

// truncateRunes 按字符（rune）截断，避免按字节硬切把多字节字符切碎。
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
