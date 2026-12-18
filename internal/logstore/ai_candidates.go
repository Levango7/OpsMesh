// ai_candidates.go — AI-10 日志智能分析的查询面候选接线（Drain3 模板归一）。
//
// 为什么挂查询面而不是写入/采集路径：
//   - Append（HTTP POST / gRPC ReportLogs）与 RecordTaskResult 直接决定落库
//     数据，在那里加标注会触碰存储行为边界；
//   - GET 查询（handleLogs 返回前）是纯只读路径：模板归一只写在**响应副本**
//     上，store 返回的原切片与后端内部状态完全不动；AI 关闭时连副本都不做，
//     响应逐字节与既有行为一致。
//
// 候选语义（与 docs/ai-design.md 接线边界一致）：
//   - 对本页查询结果（不跨页、无跨请求状态）跑 logstore 自己的 Drain3 算法核
//     （drain3.go，#238），把每条日志归一到候选模板（可变位置为 <*>），
//     附在响应副本的 aiTemplate 字段（omitempty 只增）；
//   - 不改变任何存储、检索命中与返回条数——模板仅服务前端聚合展示与
//     后续异常模板提取（规划中）。
//
// 门控：OPSMESH_AIOPS_ENABLED（与控制面 --aiops-enabled 的 cfg.AIOpsEnabled
// 同源，由 controlplane 构造时经 SetAIOpsEnabled 注入；独立使用/测试缺省
// false）。纯函数核不依赖 LLM，只看该开关。
package logstore

// SetAIOpsEnabled 设置 AI-10 候选模板标注总开关（OPSMESH_AIOPS_ENABLED）。
// 缺省 false：未显式开启时查询响应原样返回，行为与接线前逐字节一致。
func (h *Handler) SetAIOpsEnabled(v bool) { h.aiopsEnabled = v }

// aiLogCandidatesEnabled 返回 AI-10 候选模板标注是否启用。
func (h *Handler) aiLogCandidatesEnabled() bool { return h.aiopsEnabled }

// annotateLogAICandidates 在日志查询结果返回前做 AI-10 候选模板归一。
//
// 行为约定：
//   - 未启用或结果为空：原样返回输入切片，不拷贝、不改写、零开销——禁用
//     路径与既有行为逐字节一致；
//   - 启用：对输入做**浅拷贝副本**，仅在副本上填充 AITemplate 字段；
//     store 返回的原切片元素与后端内部状态完全不被触碰；
//   - 单条解析失败（空行/纯空白）：该条无模板，副本不标注（Drain3 语义，
//     不硬造模板），其余条目照常标注。
//
// 模板状态仅限本次请求：每次调用新建解析器，逐条 Parse（在线聚类），
// 同模板条目共享同一 templateID，Count 为窗口内累计条数——无跨请求状态，
// 结果确定可复现（同一页数据恒得同一标注）。
func (h *Handler) annotateLogAICandidates(entries []Entry) []Entry {
	if h == nil || !h.aiLogCandidatesEnabled() || len(entries) == 0 {
		return entries
	}

	// 副本隔离：标注只落在响应副本上，store 数据不动。
	out := make([]Entry, len(entries))
	copy(out, entries)

	p := NewDrain3Parser(Drain3Config{})
	for i := range out {
		if t, ok := p.Parse(out[i].Message); ok {
			out[i].AITemplate = &LogAITemplate{
				TemplateID: t.ID,
				Template:   t.Text,
				Count:      t.Count,
			}
		}
	}
	return out
}
