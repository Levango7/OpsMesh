package aiops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// Engine AIOps 引擎：协调 LLM 客户端、分析器、修复生成器与自然语言解析器。
//
// 使用方式：
//   cfg := config.Load()
//   cfg.AIOpsEnabled = true
//   cfg.AIOpsModel = "qvac/qwen3.5-0.8b"
//   cfg.AIOpsAPIKey = "your-key"
//   eng := aiops.NewEngine(cfg, s.store)
//   eng.Start(ctx)
//
//   // 故障根因分析
//   rc, _ := eng.Analyze(ctx, alertCtx)
//
//   // 生成修复方案
//   plan, _ := eng.GenerateRemediation(ctx, &RemediationRequest{RootCause: rc, ...})
//
//   // 自然语言任务
//   plan, _ := eng.NaturalLanguage(ctx, "重启设备 abc 的 nginx 服务", devices)
//
//   // 修复方案预检（不创建任务；P0-0 后 AI 无直达执行路径）
//   results, _ := eng.ExecuteRemediation(ctx, &ExecuteRemediationRequest{Plan: plan})
//
//   // 提交为待审批提案（任务落 pending_approval，agent 领不到）
//   proposal, _ := eng.SubmitRemediationProposal(ctx, &ProposeRemediationRequest{Plan: plan, TenantID: "t1"})

// ExecutionRecord 单次执行记录（用于审计与追溯）。
type ExecutionRecord struct {
	ID         string           `json:"id"`
	PlanTitle  string           `json:"planTitle"`
	Results    []*ExecuteResult `json:"results"`
	Dispatched int              `json:"dispatched"`
	Total      int              `json:"total"`
	CreatedAt  time.Time        `json:"createdAt"`
}

// Engine AIOps 引擎。
type Engine struct {
	cfg Config
	llm LLM
	an  *Analyzer
	gen *RemediationGenerator
	nl  *NLParser
	st  store.TaskStore // 任务下发：将修复命令创建为 proto.Task，由 agent 拉取执行

	mu          sync.RWMutex
	started     bool
	stats       EngineStats
	execHistory []*ExecutionRecord // 执行历史记录（最近 100 条，内存留痕）
}

// NewEngine 构造 AIOps 引擎（从控制面 Config 构造，支持 --aiops-* flags / OPSMESH_AIOPS_* env）。
// st 为任务下发接口（可为 nil，此时 ExecuteRemediation 只生成计划不实际执行）。
func NewEngine(cfg *config.Config, st store.TaskStore) *Engine {
	acfg := Config{
		Enabled:     cfg.AIOpsEnabled,
		Provider:    Provider(cfg.AIOpsProvider),
		Model:       cfg.AIOpsModel,
		BaseURL:     cfg.AIOpsBaseURL,
		APIKey:      cfg.AIOpsAPIKey,
		Temperature: cfg.AIOpsTemperature,
		MaxTokens:   cfg.AIOpsMaxTokens,
		Timeout:     cfg.AIOpsTimeout,
	}
	e := &Engine{cfg: acfg, st: st}
	if e.cfg.MaxTokens <= 0 {
		e.cfg.MaxTokens = 4096
	}
	if e.cfg.Temperature <= 0 {
		e.cfg.Temperature = 0.3
	}
	if e.cfg.Timeout <= 0 {
		e.cfg.Timeout = 30
	}
	if e.cfg.Provider == "" {
		e.cfg.Provider = ProviderKilo
	}
	e.stats = EngineStats{
		Enabled:  e.cfg.Enabled,
		Provider: string(e.cfg.Provider),
		Model:    e.cfg.Model,
	}
	return e
}

// Start 初始化 LLM 客户端（懒加载）。
func (e *Engine) Start(ctx context.Context) error {
	if !e.cfg.Enabled {
		return nil
	}
	if err := e.cfg.Validate(); err != nil {
		return err
	}

	e.llm = NewHTTPClient(e.cfg)
	e.an = NewAnalyzer(e.llm, e.cfg)
	e.gen = NewRemediationGenerator(e.llm, e.cfg)
	e.nl = NewNLParser(e.llm, e.cfg)

	e.mu.Lock()
	e.started = true
	e.stats.StartedAt = time.Now()
	e.mu.Unlock()
	return nil
}

// IsEnabled 返回 AIOps 是否启用。
func (e *Engine) IsEnabled() bool {
	return e.cfg.Enabled && e.cfg.Model != ""
}

// Analyze 执行故障根因分析。
func (e *Engine) Analyze(ctx context.Context, alertCtx *AlertContext) (*RootCause, error) {
	if !e.IsEnabled() {
		return nil, ErrDisabled
	}
	rc, err := e.an.Analyze(ctx, alertCtx)
	if err != nil {
		e.setLastErr(err.Error())
		return nil, err
	}
	e.incAnalyzes()
	return rc, nil
}

// GenerateRemediation 生成修复方案。
func (e *Engine) GenerateRemediation(ctx context.Context, req *RemediationRequest) (*RemediationPlan, error) {
	if !e.IsEnabled() {
		return nil, ErrDisabled
	}
	plan, err := e.gen.Generate(ctx, req)
	if err != nil {
		e.setLastErr(err.Error())
		return nil, err
	}
	e.incRemediations()
	return plan, nil
}

// NaturalLanguage 自然语言转结构化任务。
func (e *Engine) NaturalLanguage(ctx context.Context, input string, devices []string) (*RemediationPlan, error) {
	if !e.IsEnabled() {
		return nil, ErrDisabled
	}
	plan, err := e.nl.Parse(ctx, input, devices)
	if err != nil {
		e.setLastErr(err.Error())
		return nil, err
	}
	e.incNLParses()
	return plan, nil
}

// AnalyzeAndRemediate 一体化：分析 + 生成修复。
func (e *Engine) AnalyzeAndRemediate(ctx context.Context, alertCtx *AlertContext, constraints RemediationConstraints) (*RootCause, *RemediationPlan, error) {
	if !e.IsEnabled() {
		return nil, nil, ErrDisabled
	}

	rc, err := e.Analyze(ctx, alertCtx)
	if err != nil {
		return nil, nil, fmt.Errorf("aiops: root cause analysis failed: %w", err)
	}

	req := &RemediationRequest{
		RootCause:     rc,
		DeviceContext: alertCtx.Metrics,
		AlertContext:  alertCtx,
		Constraints:   constraints,
	}

	plan, err := e.GenerateRemediation(ctx, req)
	if err != nil {
		return rc, nil, fmt.Errorf("aiops: remediation generation failed: %w", err)
	}

	return rc, plan, nil
}

// ErrAutoExecuteRemoved 表示调用方仍在用已被撤销的 autoExecute 开关。
//
// P0-0 / OPS-AI-P0-04：autoExecute 曾是"请求体即授权"——谁 POST 谁就能让
// 模型生成的命令变成**可被 agent 直接领取**的任务。该开关已撤销：
// AI 只产出提案，执行必须走原生任务审批（ApprovalRequired → pending_approval）。
// 旧调用方必须得到**可理解的失败**，而不是静默变成另一种行为。
var ErrAutoExecuteRemoved = errors.New("aiops: autoExecute 已撤销：AI 只产出提案，修复命令须经原生任务审批（提交待审批请用 POST /api/v1/aiops/propose）")

// ExecuteRemediationRequest 修复方案请求。
//
// AutoExecute 字段**已废弃**，仅为兼容旧请求体的解码保留：
// 传 true 会被明确拒绝（ErrAutoExecuteRemoved），不再授予任何执行权。
type ExecuteRemediationRequest struct {
	Plan        *RemediationPlan `json:"plan"`        // 待执行的修复方案
	AutoExecute bool             `json:"autoExecute"` // 已废弃：传 true 直接报错；仅兼容旧请求体解码
}

// ExecuteResult 单条修复命令的裁决结果。
type ExecuteResult struct {
	CommandID string `json:"commandID"`        // 命令索引标识（cmd-0, cmd-1...）
	TaskID    string `json:"taskID"`           // 分配的 TaskID（空=未下发）
	AgentID   string `json:"agentID"`          // 目标 agent
	Status    string `json:"status"`           // proposed / blocked（预检）；pending_approval（提案已提交）
	Reason    string `json:"reason,omitempty"` // 裁决理由
}

// ExecuteRemediation 对修复方案做**预检**：裁决每条命令，**不创建任何任务**。
//
// P0-0 止血后的语义（此前这里是"自动执行修复"，会把模型生成的命令直接变成
// **可被 agent 领取**的任务，是产品决策明令禁止的 L3 旁路）：
//   - req.AutoExecute == true → 直接返回 ErrAutoExecuteRemoved。
//     旧调用方得到**可理解的失败**，而不是静默变成另一种行为；
//   - 其余情况 → 只做确定性风险裁决并返回结果。命令状态：
//     proposed（可提交审批）/ blocked（命中禁止执行清单，已剔除）。
//
// 真正的落地路径是 SubmitRemediationProposal：它创建的任务恒为
// ApprovalRequired=true ⇒ 落 pending_approval ⇒ **不可被 agent 领取**，
// 须经原生任务审批（ApproveTask / RejectTask）。
//
// 模型给出的 Safety.RiskLevel / RequiresConfirm **不再参与是否下发的判断**
// （那是授权依据，属确定性裁决，见 risk.go）。
func (e *Engine) ExecuteRemediation(ctx context.Context, req *ExecuteRemediationRequest) ([]*ExecuteResult, error) {
	if !e.IsEnabled() {
		return nil, ErrDisabled
	}
	if req == nil || req.Plan == nil {
		return nil, fmt.Errorf("aiops: execute request or plan is nil")
	}
	if req.AutoExecute {
		return nil, ErrAutoExecuteRemoved
	}

	plan := req.Plan
	assessment := AssessPlan(plan, defaultMaxPlanCommands)
	blocked := map[string]bool{}
	for _, b := range assessment.BlockedCommands {
		blocked[b.CommandID] = true
	}

	results := make([]*ExecuteResult, 0, len(plan.Commands))
	for i, cmd := range plan.Commands {
		cmdID := fmt.Sprintf("cmd-%d", i)
		if blocked[cmdID] {
			results = append(results, &ExecuteResult{
				CommandID: cmdID,
				AgentID:   cmd.AgentID,
				Status:    "blocked",
				Reason:    "命中禁止执行清单，已从方案中剔除",
			})
			continue
		}
		results = append(results, &ExecuteResult{
			CommandID: cmdID,
			AgentID:   cmd.AgentID,
			Status:    "proposed",
			Reason:    assessment.Level + " 风险；提交后须经人工审批",
		})
	}
	e.recordExecution(plan.Title, results)
	return results, nil
}

// ProposeRemediationRequest AI 修复提案提交请求。
type ProposeRemediationRequest struct {
	Plan     *RemediationPlan `json:"plan"`
	TenantID string           `json:"tenantID,omitempty"`
}

// ProposalTask 提案中的单个待审批任务。
type ProposalTask struct {
	TaskID    string `json:"taskID"`
	AgentID   string `json:"agentID"`
	Command   string `json:"command"`
	Status    string `json:"status"` // 恒为 pending_approval
	Reason    string `json:"reason,omitempty"`
	RiskLevel string `json:"riskLevel,omitempty"`
}

// ProposalResult 提案提交结果。
type ProposalResult struct {
	// Tasks 本次提交的待审批任务（全部为 pending_approval，不可被 agent 领取）。
	Tasks []*ProposalTask `json:"tasks"`
	// Risk 确定性风险裁决结果（等级、理由、被拦截命令）。
	Risk RiskAssessment `json:"risk"`
	// ApprovalRequired 恒为 true —— AI 源动作一律进入审批。
	ApprovalRequired bool `json:"approvalRequired"`
	// Blocked 被拦截、**未**提交的命令数量。
	Blocked int `json:"blocked"`
}

// SubmitRemediationProposal 把 AI 修复方案提交为**待审批任务**。
//
// 三条不可让步的规则（P0-0 / OPS-AI-P0-01、P0-02、P0-03）：
//  1. 创建的任务**恒为 ApprovalRequired=true** ⇒ 落 pending_approval，
//     不进入 ClaimTask 队列，**没有任何 agent 能直接领取它**。
//     这条由后端强制，不依赖调用方（前端）是否传了某个字段——
//     若由前端决定，绕过一次前端就能再开一条旁路。
//  2. 命中禁止执行清单的命令**不创建任务**（不是"标高危后照发"）。
//  3. 风险等级由确定性裁决给出，模型等级只升不降；模型不得作为授权依据。
//
// 执行仍然只能由人触发：对 pending_approval 任务调用原生审批接口
// （ApproveTask）才会翻为 pending 进入执行队列。
func (e *Engine) SubmitRemediationProposal(ctx context.Context, req *ProposeRemediationRequest) (*ProposalResult, error) {
	if !e.IsEnabled() {
		return nil, ErrDisabled
	}
	if req == nil || req.Plan == nil {
		return nil, fmt.Errorf("aiops: proposal request or plan is nil")
	}
	if e.st == nil {
		return nil, fmt.Errorf("aiops: task store not available")
	}

	plan := req.Plan
	assessment := AssessPlan(plan, defaultMaxPlanCommands)
	kept, blocked := FilterBlockedCommands(plan)

	result := &ProposalResult{
		Risk:             assessment,
		ApprovalRequired: true,
		Blocked:          len(blocked),
		Tasks:            []*ProposalTask{},
	}

	for _, cmd := range kept {
		if strings.TrimSpace(cmd.AgentID) == "" || strings.TrimSpace(cmd.Command) == "" {
			continue
		}
		taskType := cmd.Type
		if taskType == "" {
			taskType = proto.TaskTypeShell
		}
		timeout := cmd.Timeout
		if timeout <= 0 {
			timeout = 30
		}
		priority := cmd.Priority
		if priority <= 0 {
			priority = 5
		}
		task := &proto.Task{
			AgentID:    cmd.AgentID,
			TenantID:   req.TenantID,
			Type:       taskType,
			Command:    cmd.Command,
			Timeout:    timeout,
			Priority:   priority,
			MaxRetries: 3,
			CreatedAt:  time.Now(),
			// 硬闸：AI 源动作一律进入审批，恒为 true，不接受任何入参覆盖。
			ApprovalRequired: true,
		}
		created, err := e.st.CreateTask(task)
		if err != nil {
			return nil, fmt.Errorf("aiops: submit proposal task: %w", err)
		}
		result.Tasks = append(result.Tasks, &ProposalTask{
			TaskID:    created.TaskID,
			AgentID:   cmd.AgentID,
			Command:   cmd.Command,
			Status:    created.Status,
			Reason:    "AI 提案，待人工审批",
			RiskLevel: assessment.Level,
		})
	}

	// 提案留痕：与执行历史同一份记录，运维可在 /api/v1/aiops/executions 看到
	// "AI 提出了什么、风险多高、谁还没批"。
	results := make([]*ExecuteResult, 0, len(result.Tasks))
	for _, t := range result.Tasks {
		results = append(results, &ExecuteResult{
			TaskID:    t.TaskID,
			AgentID:   t.AgentID,
			Status:    "pending_approval",
			Reason:    t.Reason,
			CommandID: t.TaskID,
		})
	}
	for _, b := range blocked {
		results = append(results, &ExecuteResult{
			CommandID: b.CommandID,
			AgentID:   b.AgentID,
			Status:    "blocked",
			Reason:    b.Reason,
		})
	}
	e.recordExecution(plan.Title, results)
	e.incProposedRemediations(int64(len(result.Tasks)))
	return result, nil
}

// recordExecution 记录一次执行到历史记录（最近 100 条）。
func (e *Engine) recordExecution(planTitle string, results []*ExecuteResult) {
	e.mu.Lock()
	defer e.mu.Unlock()

	dispatched := 0
	for _, r := range results {
		if r.Status == "dispatched" {
			dispatched++
		}
	}

	rec := &ExecutionRecord{
		ID:         fmt.Sprintf("exec-%d", time.Now().UnixNano()),
		PlanTitle:  planTitle,
		Results:    results,
		Dispatched: dispatched,
		Total:      len(results),
		CreatedAt:  time.Now(),
	}

	e.execHistory = append([]*ExecutionRecord{rec}, e.execHistory...)
	if len(e.execHistory) > 100 {
		e.execHistory = e.execHistory[:100]
	}
}

// ExecutionHistory 返回最近的执行历史记录。
func (e *Engine) ExecutionHistory(limit int) []*ExecutionRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if limit <= 0 || limit > len(e.execHistory) {
		limit = len(e.execHistory)
	}
	out := make([]*ExecutionRecord, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, e.execHistory[i])
	}
	return out
}

// incAnalyzes 累计分析次数。
func (e *Engine) incAnalyzes() {
	e.mu.Lock()
	e.stats.AnalyzesTotal++
	e.mu.Unlock()
}

// incRemediations 累计修复方案生成次数。
func (e *Engine) incRemediations() {
	e.mu.Lock()
	e.stats.Remediations++
	e.mu.Unlock()
}

// incNLParses 累计自然语言解析次数。
func (e *Engine) incNLParses() {
	e.mu.Lock()
	e.stats.NLParses++
	e.mu.Unlock()
}

// incExecutedRemediations 累计已下发任务数。
//
// P0-0 止血后**不再有调用点**：AI 不再有任何直达执行的下发路径，
// 该计数恒为 0。函数保留是为了让"自动执行"这个能力有明确的退役痕迹，
// 而不是被悄悄删掉（删掉后调用方无法区分"没发生"和"没这个字段"）。
func (e *Engine) incExecutedRemediations(n int64) {
	e.mu.Lock()
	e.stats.ExecutedRemediations += n
	e.mu.Unlock()
}

// incProposedRemediations 累计提交为待审批提案的次数。
func (e *Engine) incProposedRemediations(n int64) {
	e.mu.Lock()
	e.stats.ProposedRemediations += n
	e.mu.Unlock()
}

// setLastErr 记录最后一次错误。
func (e *Engine) setLastErr(msg string) {
	e.mu.Lock()
	e.stats.LastErr = msg
	e.mu.Unlock()
}

// ErrDisabled AIOps 未启用。
var ErrDisabled = fmt.Errorf("aiops: engine not enabled")

// EngineStats AIOps 引擎统计。
type EngineStats struct {
	Enabled       bool      `json:"enabled"`
	Provider      string    `json:"provider"`
	Model         string    `json:"model"`
	StartedAt     time.Time `json:"startedAt,omitempty"`
	AnalyzesTotal int64     `json:"analyzesTotal"`
	Remediations  int64     `json:"remediations"`
	NLParses      int64     `json:"nlParses"`
	// ExecutedRemediations AI 直接下发执行的任务数。
	//
	// P0-0 止血后该值**恒为 0**：AI 不再有任何直达执行的路径，修复命令只能
	// 作为提案进入待审批队列。保留字段是为了让既有消费者看到"自动执行
	// 次数不再增长"，而不是字段突然消失造成误读。
	ExecutedRemediations int64 `json:"executedRemediations"`
	// ProposedRemediations AI 提交为待审批提案的次数（P0-0 之后的主路径）。
	ProposedRemediations int64  `json:"proposedRemediations"`
	LastErr              string `json:"lastErr,omitempty"`
}

// Stats 返回引擎统计信息。
func (e *Engine) Stats() EngineStats {
	e.mu.RLock()
	defer e.mu.RUnlock()

	s := EngineStats{
		Enabled:              e.cfg.Enabled,
		Provider:             string(e.cfg.Provider),
		Model:                e.cfg.Model,
		AnalyzesTotal:        e.stats.AnalyzesTotal,
		Remediations:         e.stats.Remediations,
		NLParses:             e.stats.NLParses,
		ExecutedRemediations: e.stats.ExecutedRemediations,
		ProposedRemediations: e.stats.ProposedRemediations,
		LastErr:              e.stats.LastErr,
	}
	if e.started {
		s.StartedAt = e.stats.StartedAt
	}
	return s
}
