// server_batch_proxy.go 实现 D-1（owner 2026-12-25 决策①）：代理模式
// （TASK_SVC_PROXY_ENABLED=true 且存在外部 task-svc）下把 batch/canary 路由转发到
// task-svc HTTP 网关。
//
// 关键背景（docs/b2-playwright-realstack-2026-12-25.md 补记）：
//   - task-svc HTTP 网关的 batch/canary 接口把请求里的 deviceIDs/targets 直接当成
//     任务的 AgentId 落库（services/task-svc/internal/http/gateway_batch.go、
//     gateway_canary.go、service.go execCanaryPhase）；
//   - 真栈 deviceID=dev-<agentID>，agent 领取任务用 agentID，因此 controlplane 代理层
//     必须做 device→agent 前向翻译 + 响应/状态 agent→device 回映，否则任务永远领不到。
//
// 生效边界：本文件仅在 taskSvcProxied() 为真时被注册（见 server_lifecycle.go）；
// 默认/本地模式行为逐字不变。身份转发只带 X-Tenant-ID / X-User-Id（与
// forwardTaskSvcAction 同口径，不转发 Cookie/Authorization）。
//
// 已知差异（相对本地 handler）：
//   - canary 创建：任一 device 解析失败即 400（本地是逐项 failed）。代理模式不把无效
//     设备送进 task-svc 生成永不领取的任务；
//   - canary 审计/事件：task-svc service.execCanaryPhase 自身会 emitAudit/事件/SSE
//     （若部署注入了 sink）；代理层不重复补发 canary_exec，避免双写；
//   - POST /api/v1/tasks/batch（T-7）：上游仅返回 created taskID 列表，无法等价还原
//     每任务的 status/agent，代理层未补发逐任务审计/SSE（响应契约与本地一致）；
//   - 全失败 batch-exec：本地生成 batchID 并写 TaskRecord，状态查询在上游 404 时回落本地。
package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// ============================================================================
// 上游转发与回映助手
// ============================================================================

// taskSvcProxyResponse task-svc HTTP 网关响应快照（状态码 + 原始 body）。
type taskSvcProxyResponse struct {
	StatusCode int
	Body       []byte
}

// forwardTaskSvcJSON 把请求按指定方法与路径转发到 task-svc REST 网关。
//
//   - base 取自 taskSvcHTTPBase()（nil ⇒ 503，文案与 forwardTaskSvcAction 一致）；
//   - body 非 nil 时附带并以 application/json 发送；
//   - 身份只注入已校验的 X-Tenant-ID / X-User-Id（不转发 Cookie/Authorization：
//     task-svc JWT_SECRET 为空时仅信任 X-Tenant-ID，带 Authorization 反而触发 401）；
//   - 传输错误 ⇒ writeTaskSvcError（502 通用文案），绝不假成功；
//   - 返回 handled=true 表示已写回错误响应（503/400/502），调用方直接 return；
//     否则 resp 为上游状态与 body，由调用方决定透传或改写。
func (s *Server) forwardTaskSvcJSON(w http.ResponseWriter, r *http.Request, tenantID, userID, method, upstreamPath string, body []byte) (*taskSvcProxyResponse, bool) {
	base := taskSvcHTTPBase()
	if base == nil {
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "task service url not configured (TASK_SVC_URL empty)",
		})
		return nil, true
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), method, base.String()+upstreamPath, reader)
	if err != nil {
		paginate.JSONError(w, http.StatusBadRequest, "invalid task service request")
		return nil, true
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	if userID != "" {
		req.Header.Set("X-User-Id", userID)
	}
	resp, err := taskSvcHTTPClient.Do(req)
	if err != nil {
		writeTaskSvcError(w, err)
		return nil, true
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeTaskSvcError(w, err)
		return nil, true
	}
	return &taskSvcProxyResponse{StatusCode: resp.StatusCode, Body: respBody}, false
}

// taskMaxRetries 返回代理转发时透传给 task-svc 的任务重试上限（与本地通道路径
// MaxRetries: s.cfg.TaskMaxRetries 同口径）。cfg 缺失或 <=0 返回 0，由 task-svc 默认 3 兜底。
func (s *Server) taskMaxRetries() int {
	if s.cfg != nil && s.cfg.TaskMaxRetries > 0 {
		return s.cfg.TaskMaxRetries
	}
	return 0
}

// writeTaskSvcProxyRaw 原样透传上游状态码与 JSON body。
func writeTaskSvcProxyRaw(w http.ResponseWriter, resp *taskSvcProxyResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(resp.Body) //nolint:gosec // G705: task-svc 内部受信网关返回的 JSON，Content-Type application/json 原样透传，不渲染 HTML
}

// writeTaskSvcProxyBadGateway 上游响应不可解析/无法映射时回 502（明确错误，不静默成功）。
func writeTaskSvcProxyBadGateway(w http.ResponseWriter, msg string) {
	paginate.JSONError(w, http.StatusBadGateway, msg)
}

// resolvedBatchTarget 单个原始目标（deviceID/target）的解析结果：
// AgentID 非空表示解析成功；否则 Err 为失败原因。
type resolvedBatchTarget struct {
	Original string
	AgentID  string
	Err      string
}

// upstreamBatchItem 上游 batch 响应项（对齐 task-svc gateway_batch batchTaskItem）。
type upstreamBatchItem struct {
	DeviceID string `json:"deviceID"`
	TaskID   string `json:"taskID"`
	Status   string `json:"status"`
	Error    string `json:"error"`
	// DisplayDeviceID 上游回显的原始 deviceID（代理透传 displayDeviceIDs 时由 task-svc 落库；
	// 仅作状态回显/测试假网关共享字段，mergeBatchExecItems 的映射仍以请求原始顺序为准）。
	DisplayDeviceID string `json:"displayDeviceID,omitempty"`
}

// batchCreateFailure 批量下发失败项（对齐本地 handleBatchCreateTasks 的 errors 元素）。
type batchCreateFailure struct {
	Target string `json:"target"`
	Error  string `json:"error"`
}

// resolveBatchTargetsForProxy 逐个原始目标调 resolveBatchTarget（保持原顺序），
// 交由调用方决定失败项落 failed（batch-exec）还是拒绝整批（canary）。
// 调用前须确认 s.store != nil（resolveBatchTarget 内部直查 store）。
func (s *Server) resolveBatchTargetsForProxy(tenant string, targets []string) []resolvedBatchTarget {
	out := make([]resolvedBatchTarget, len(targets))
	for i, t := range targets {
		agent, reason := s.resolveBatchTarget(t, tenant)
		if agent == nil {
			out[i] = resolvedBatchTarget{Original: t, Err: reason}
			continue
		}
		out[i] = resolvedBatchTarget{Original: t, AgentID: agent.AgentID}
	}
	return out
}

// agentDeviceLookup 基于一次租户设备快照构建 agentID→deviceID 回映函数。
//
// 规则：优先未退役且 Managed 的设备；同一 agent 多候选取字典序最小 DeviceID（确定性）；
// 查不到回退 agentID 本身（不丢字段）。store 为空时同样回退，不 panic。
func (s *Server) agentDeviceLookup(ctx context.Context, tenantID string) func(agentID string) string {
	if s.store == nil {
		return func(agentID string) string { return agentID }
	}
	snap := s.store.Snapshot(ctx, tenantID)
	type candidate struct {
		deviceID string
		rank     int
	}
	best := make(map[string]candidate)
	for _, devs := range snap {
		for _, d := range devs {
			if d.DeviceID == "" || strings.TrimSpace(d.AgentID) == "" {
				continue
			}
			rank := 2
			if !d.Retired && d.Managed {
				rank = 0
			} else if !d.Retired {
				rank = 1
			}
			cur, ok := best[d.AgentID]
			if !ok || rank < cur.rank || (rank == cur.rank && d.DeviceID < cur.deviceID) {
				best[d.AgentID] = candidate{deviceID: d.DeviceID, rank: rank}
			}
		}
	}
	return func(agentID string) string {
		if agentID == "" {
			return agentID
		}
		if c, ok := best[agentID]; ok {
			return c.deviceID
		}
		return agentID
	}
}

// originalTargetQueue 把请求内 agentID→原 deviceID/target 映射做成 FIFO 队列：
// 同一 agent 可被多个设备共享，重复目标按位置对齐。
type originalTargetQueue struct {
	queues map[string][]string
}

func newOriginalTargetQueue(pairs []resolvedBatchTarget) *originalTargetQueue {
	q := &originalTargetQueue{queues: make(map[string][]string)}
	for _, p := range pairs {
		if p.AgentID == "" || p.Original == "" {
			continue
		}
		q.queues[p.AgentID] = append(q.queues[p.AgentID], p.Original)
	}
	return q
}

func (q *originalTargetQueue) take(agentID string) (string, bool) {
	if q == nil {
		return "", false
	}
	list := q.queues[agentID]
	if len(list) == 0 {
		return "", false
	}
	q.queues[agentID] = list[1:]
	return list[0], true
}

// ============================================================================
// batch-exec 代理
// ============================================================================

// handleBatchExecProxy 代理 POST /api/v1/tasks/batch-exec 到 task-svc HTTP 网关。
//
// 与本地 handleBatchExec 的差异：
//   - 不套 RouteTaskCreate() 409 门（代理转发 task-svc 正是任务归属地）；
//   - 校验通过后逐个设备走 resolveBatchTarget（保持原顺序）翻译为 agentID 再送上游；
//   - 解析失败设备本地记 failed，与上游成功项按原始输入顺序合并；
//   - 全部设备解析失败：保持本地契约（201 + 本地 batchID + 全 failed），写本地
//     s.batches/TaskRecord，供状态查询在上游 404 时回落；
//   - 成功返回后按本地 L320-333 同口径补发审计/事件/SSE。
func (s *Server) handleBatchExecProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:write"); !ok {
		return
	}
	var body struct {
		DeviceIDs []string `json:"deviceIDs"`
		TaskType  string   `json:"taskType"`
		Command   string   `json:"command"`
		Content   string   `json:"content"`
		Path      string   `json:"path"`
		Timeout   int      `json:"timeout"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(body.DeviceIDs) == 0 {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "deviceIDs is required (non-empty)"})
		return
	}
	if body.Command == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command is required"})
		return
	}
	if body.TaskType == "" {
		body.TaskType = "shell"
	}
	if body.TaskType == "shell" {
		if err := validateCommand(body.Command); err != nil {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command validation failed: " + err.Error()})
			return
		}
	}
	if s.store == nil {
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		return
	}
	tenant := actx.TenantID
	resolved := s.resolveBatchTargetsForProxy(tenant, body.DeviceIDs)
	agentIDs := make([]string, 0, len(resolved))
	displayIDs := make([]string, 0, len(resolved))
	for _, item := range resolved {
		if item.AgentID != "" {
			agentIDs = append(agentIDs, item.AgentID)
			// 原始 deviceID 与 agentID 平行透传（D-1 代理审计 L2）：同 agent 多设备时
			// task-svc 侧按此回显请求的 deviceID，不再靠设备反查取字典序最小的设备。
			displayIDs = append(displayIDs, item.Original)
		}
	}
	if len(agentIDs) == 0 {
		s.writeLocalAllFailedBatch(w, r, actx, tenant, body.TaskType, body.Command, body.Timeout, body.DeviceIDs, resolved)
		return
	}
	upReq := map[string]interface{}{
		// task-svc 网关语义：deviceIDs 元素直接作为 task 的 AgentId；
		// 控制面代理层已完成 device→agent 翻译，这里传的是 agentID 列表。
		"deviceIDs":        agentIDs,
		"displayDeviceIDs": displayIDs,
		"taskType":         body.TaskType,
		"command":          body.Command,
		"content":          body.Content,
		"path":             body.Path,
		"timeout":          body.Timeout,
		"approvalRequired": s.taskApprovalRequired(false), // 生产模式强制审批
		"maxRetries":       s.taskMaxRetries(),
	}
	payload, err := json.Marshal(upReq)
	if err != nil {
		paginate.JSONError(w, http.StatusInternalServerError, "marshal batch request failed")
		return
	}
	resp, handled := s.forwardTaskSvcJSON(w, r, tenant, actx.UserID, http.MethodPost, "/api/v1/tasks/batch-exec", payload)
	if handled {
		return
	}
	if resp.StatusCode != http.StatusCreated {
		// 上游非 201（400/500/...）：状态码与 body 原样透传，不改写。
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	var up struct {
		BatchID string              `json:"batchID"`
		Tasks   []upstreamBatchItem `json:"tasks"`
	}
	if err := json.Unmarshal(resp.Body, &up); err != nil || strings.TrimSpace(up.BatchID) == "" {
		writeTaskSvcProxyBadGateway(w, "invalid batch response from task service")
		return
	}
	lookupDevice := s.agentDeviceLookup(r.Context(), tenant)
	items, err := mergeBatchExecItems(body.DeviceIDs, resolved, up.Tasks, lookupDevice)
	if err != nil {
		logx.Error(r.Context(), "controlplane: task-svc batch-exec 响应无法映射回请求设备", err, "batchID", up.BatchID)
		writeTaskSvcProxyBadGateway(w, "task service returned unmappable batch tasks")
		return
	}
	s.emitBatchExecProxySideEffects(r, actx, tenant, up.BatchID, body.Command, resolved, items)
	// 与本地 handleBatchExec 同口径刷新待执行队列深度指标（审计 Nit）。
	if s.metrics != nil {
		s.metrics.SetQueueDepth(s.store.PendingDepth(r.Context()))
	}
	paginate.WriteJSON(w, http.StatusCreated, map[string]interface{}{
		"batchID": up.BatchID,
		"tasks":   items,
	})
}

// mergeBatchExecItems 把上游 batch-exec 响应项回映到原请求 deviceID 并合并本地解析失败项，
// 输出严格保持原始输入顺序。
//
// 正常路径：上游项数 == 有效设备数 ⇒ 按位置映射（task-svc 对每个输入设备回一项）。
// 异常路径：项数不符 ⇒ 退化为按 agentID 队列 + 设备反查映射；仍无法一一对应则返回 error
// （调用方回 502，不静默丢项/假成功）。
func mergeBatchExecItems(original []string, resolved []resolvedBatchTarget, upTasks []upstreamBatchItem, lookup func(string) string) ([]batchTaskItem, error) {
	if len(original) != len(resolved) {
		return nil, fmt.Errorf("request/resolved length mismatch: %d != %d", len(original), len(resolved))
	}
	out := make([]batchTaskItem, len(original))
	filled := make([]bool, len(original))
	validIdx := make([]int, 0, len(original))
	for i, item := range resolved {
		if item.AgentID == "" {
			out[i] = batchTaskItem{DeviceID: item.Original, Status: "failed", Error: item.Err}
			filled[i] = true
			continue
		}
		validIdx = append(validIdx, i)
	}
	validateUp := func(up upstreamBatchItem) error {
		if up.TaskID == "" && up.Error == "" && up.Status != "failed" {
			return fmt.Errorf("missing taskID/status for device %q", up.DeviceID)
		}
		if up.TaskID != "" && up.Status == "" {
			return fmt.Errorf("empty status for task %q", up.TaskID)
		}
		return nil
	}
	assign := func(idx int, up upstreamBatchItem) error {
		if filled[idx] {
			return fmt.Errorf("slot %d already filled", idx)
		}
		if err := validateUp(up); err != nil {
			return err
		}
		out[idx] = batchTaskItem{
			DeviceID: original[idx],
			TaskID:   up.TaskID,
			Status:   up.Status,
			Error:    up.Error,
		}
		filled[idx] = true
		return nil
	}
	if len(upTasks) == len(validIdx) {
		positionalOK := true
		for k, up := range upTasks {
			// 上游回显的 deviceID 应为传入的 agentID；非空且不匹配说明顺序/字段异常，
			// 退化为按 agentID 映射/反查（不盲目按位置错配）。
			if up.DeviceID != "" && up.DeviceID != resolved[validIdx[k]].AgentID {
				positionalOK = false
				break
			}
		}
		if positionalOK {
			for k, up := range upTasks {
				if err := assign(validIdx[k], up); err != nil {
					return nil, err
				}
			}
			return out, nil
		}
	}
	// 项数不符或顺序/字段异常：按上游 deviceID（task-svc 语义=agentID）映射回请求位置。
	pending := make(map[string][]int)
	for _, idx := range validIdx {
		agent := resolved[idx].AgentID
		pending[agent] = append(pending[agent], idx)
	}
	removePending := func(idx int) {
		for k, q := range pending {
			for j, cand := range q {
				if cand == idx {
					pending[k] = append(q[:j], q[j+1:]...)
					return
				}
			}
		}
	}
	for _, up := range upTasks {
		agent := strings.TrimSpace(up.DeviceID)
		idx := -1
		if q := pending[agent]; len(q) > 0 {
			idx = q[0]
			pending[agent] = q[1:]
		} else if agent != "" {
			devID := lookup(agent)
			for _, cand := range validIdx {
				if !filled[cand] && original[cand] == devID {
					idx = cand
					removePending(cand)
					break
				}
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("upstream task item %q cannot be mapped to a requested device", up.DeviceID)
		}
		if err := assign(idx, up); err != nil {
			return nil, err
		}
	}
	for _, idx := range validIdx {
		if !filled[idx] {
			return nil, fmt.Errorf("no upstream task item for requested device %q", original[idx])
		}
	}
	return out, nil
}

// writeLocalAllFailedBatch 全部设备解析失败：保持本地契约（201 + 本地 batchID + 全 failed），
// 并写本地索引/TaskRecord 供状态查询回落。
func (s *Server) writeLocalAllFailedBatch(w http.ResponseWriter, r *http.Request, actx authctx.Context, tenant, taskType, command string, timeout int, original []string, resolved []resolvedBatchTarget) {
	batchID := genBatchID("batch")
	items := make([]batchTaskItem, 0, len(original))
	for i, orig := range original {
		reason := "device resolution failed"
		if i < len(resolved) && resolved[i].Err != "" {
			reason = resolved[i].Err
		}
		items = append(items, batchTaskItem{DeviceID: orig, Status: "failed", Error: reason})
	}
	bt := &batchTask{
		BatchID:   batchID,
		TenantID:  tenant,
		TaskType:  taskType,
		Command:   command,
		Timeout:   timeout,
		CreatedAt: time.Now(),
		CreatedBy: actx.UserID,
		Tasks:     items,
	}
	if s.batches != nil {
		s.batches.mu.Lock()
		s.batches.batches[batchID] = bt
		s.batches.mu.Unlock()
	}
	if err := s.saveBatchToTaskRecord(bt); err != nil {
		logx.Warn(context.Background(), "批次记录写穿失败（内存视图仍可服务）",
			"kind", taskRecordKindBatch, "id", batchID, "err", err)
	}
	paginate.WriteJSON(w, http.StatusCreated, map[string]interface{}{
		"batchID": batchID,
		"tasks":   items,
	})
}

// emitBatchExecProxySideEffects 对上游成功返回的每个有 TaskID 的项按本地 handleBatchExec
// L320-333 同口径补发审计/事件/SSE（agentID 用解析后的值；本地失败项无 TaskID 不补发）。
func (s *Server) emitBatchExecProxySideEffects(r *http.Request, actx authctx.Context, tenant, batchID, command string, resolved []resolvedBatchTarget, items []batchTaskItem) {
	for i, item := range items {
		if item.TaskID == "" {
			continue
		}
		agentID := ""
		if i < len(resolved) {
			agentID = resolved[i].AgentID
		}
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: tenant, UserID: actx.UserID, Action: "batch_exec", Target: item.TaskID,
			Detail: sanitizeAuditDetail("batch:" + opsSQLString(batchID) + ":" + opsSQLString(command)),
		})
		if s.bus != nil {
			s.bus.Publish(r.Context(), events.Event{
				TenantID: tenant, UserID: actx.UserID,
				Action: "batch_exec", Target: item.TaskID, Level: events.LevelInfo,
				Detail: sanitizeAuditDetail("batch:" + batchID),
			})
		}
		s.publishEvent(r.Context(), "task_status", tenant, map[string]string{
			"taskID": item.TaskID, "status": item.Status, "agentID": agentID,
		})
	}
}

// ============================================================================
// batch 状态代理
// ============================================================================

// handleBatchRoutingProxy 路由分派 GET /api/v1/tasks/batch/{id}。
func (s *Server) handleBatchRoutingProxy(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/batch/")
	if id == "" || id == r.URL.Path {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "batch id required"})
		return
	}
	s.handleBatchStatusProxy(w, r, id)
}

// handleBatchStatusProxy 代理 GET /api/v1/tasks/batch/{id}：
//   - 上游 200：把 tasks[].deviceID 从 agentID 回映为 deviceID，其余字段原样保留；
//   - 上游 404：若本地 s.batches/TaskRecord 命中（全失败批次回落记录）则交本地渲染；
//     否则原样透传上游 404；
//   - 其它状态码原样透传。
func (s *Server) handleBatchStatusProxy(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:read"); !ok {
		return
	}
	// 全失败批次的本地回落记录先查本地：此前只在「上游 404」分支回落，task-svc 不可达时
	// 传输错误直接 502，本地明明有记录却查不到（D-1 代理审计 L3）。代理模式只在全失败时
	// 写本地记录、上游存在的批次本地无记录，因此先查本地不会遮蔽上游数据。
	if s.batches != nil {
		if bt := s.batchSnapshot(actx.TenantID, id); bt != nil {
			s.handleBatchStatus(w, r, id)
			return
		}
	}
	upstreamPath := "/api/v1/tasks/batch/" + url.PathEscape(id) + rawQuerySuffix(r.URL.RawQuery)
	resp, handled := s.forwardTaskSvcJSON(w, r, actx.TenantID, actx.UserID, http.MethodGet, upstreamPath, nil)
	if handled {
		return
	}
	if resp.StatusCode == http.StatusNotFound {
		if s.batches != nil {
			if bt := s.batchSnapshot(actx.TenantID, id); bt != nil {
				// 已鉴权过；handleBatchStatus 内部再校验相同权限并实时刷新（全 failed 项无 TaskID）。
				s.handleBatchStatus(w, r, id)
				return
			}
		}
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		writeTaskSvcProxyBadGateway(w, "invalid batch status response from task service")
		return
	}
	lookupDevice := s.agentDeviceLookup(r.Context(), actx.TenantID)
	if rawTasks, ok := payload["tasks"].([]interface{}); ok {
		for _, entry := range rawTasks {
			item, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			// 优先采用 task-svc 回显的原始 deviceID（displayDeviceIDs 透传，L2）：
			// 该字段不属对外契约，回映后删除；旧记录无此字段仍走设备反查。
			if disp, ok := item["displayDeviceID"].(string); ok {
				delete(item, "displayDeviceID")
				if disp != "" {
					item["deviceID"] = disp
					continue
				}
			}
			agentID, ok := item["deviceID"].(string)
			if !ok || agentID == "" {
				continue
			}
			item["deviceID"] = lookupDevice(agentID)
		}
	}
	paginate.WriteJSON(w, http.StatusOK, payload)
}

// ============================================================================
// POST /api/v1/tasks/batch（T-7）代理
// ============================================================================

// handleBatchCreateTasksProxy 代理 POST /api/v1/tasks/batch 到 task-svc。
//
// 校验/配额与本地 handleBatchCreateTasks 一致（type 默认 shell、shell validateCommand、
// quotaMgr.CheckTask）；不套 RouteTaskCreate() 409 门。targets 逐个 resolveBatchTarget：
// 有效者翻译为 agentID 送上游，失败者本地进 errors；上游 errors 的 target（agentID）
// 用请求映射回映为原 target 后与本地失败项合并。全部无效不发上游，直接 201 空成功。
func (s *Server) handleBatchCreateTasksProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:write"); !ok {
		return
	}
	var body struct {
		Targets          []string `json:"targets"`
		Type             string   `json:"type"`
		Command          string   `json:"command"`
		Content          string   `json:"content"`
		Path             string   `json:"path"`
		TenantID         string   `json:"tenantID"`
		Schedule         string   `json:"schedule"`
		ApprovalRequired bool     `json:"approvalRequired"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(body.Targets) == 0 {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "targets is required (non-empty)"})
		return
	}
	if body.Command == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command is required"})
		return
	}
	if body.Type == "" {
		body.Type = "shell"
	}
	if body.Type == "shell" {
		if err := validateCommand(body.Command); err != nil {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command validation failed: " + err.Error()})
			return
		}
	}
	if s.quotaMgr != nil {
		if err := s.quotaMgr.CheckTask(actx.TenantID); err != nil {
			paginate.WriteJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
			return
		}
	}
	if s.store == nil {
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		return
	}
	// 认证防御：强制使用头中的租户 ID，忽略 body 中的 tenantID（与本地一致）。
	tenant := actx.TenantID
	resolved := s.resolveBatchTargetsForProxy(tenant, body.Targets)
	valid := make([]resolvedBatchTarget, 0, len(resolved))
	fails := make([]batchCreateFailure, 0)
	for _, item := range resolved {
		if item.AgentID == "" {
			fails = append(fails, batchCreateFailure{Target: item.Original, Error: item.Err})
			continue
		}
		valid = append(valid, item)
	}
	if len(valid) == 0 {
		paginate.WriteJSON(w, http.StatusCreated, map[string]interface{}{
			"count":   0,
			"created": []string{},
			"errors":  fails,
		})
		return
	}
	agentTargets := make([]string, 0, len(valid))
	for _, v := range valid {
		agentTargets = append(agentTargets, v.AgentID)
	}
	upReq := map[string]interface{}{
		// task-svc 网关语义：targets 元素直接作为 task 的 AgentId（已在代理层完成翻译）。
		"targets":          agentTargets,
		"type":             body.Type,
		"command":          body.Command,
		"content":          body.Content,
		"path":             body.Path,
		"schedule":         body.Schedule,
		"approvalRequired": s.taskApprovalRequired(body.ApprovalRequired),
		"maxRetries":       s.taskMaxRetries(),
	}
	payload, err := json.Marshal(upReq)
	if err != nil {
		paginate.JSONError(w, http.StatusInternalServerError, "marshal batch create request failed")
		return
	}
	resp, handled := s.forwardTaskSvcJSON(w, r, tenant, actx.UserID, http.MethodPost, "/api/v1/tasks/batch", payload)
	if handled {
		return
	}
	if resp.StatusCode != http.StatusCreated {
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	var up struct {
		Count   int      `json:"count"`
		Created []string `json:"created"`
		Errors  []struct {
			Target string `json:"target"`
			Error  string `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(resp.Body, &up); err != nil {
		writeTaskSvcProxyBadGateway(w, "invalid batch create response from task service")
		return
	}
	if up.Created == nil {
		up.Created = []string{}
	}
	remap := newOriginalTargetQueue(valid)
	lookupDevice := s.agentDeviceLookup(r.Context(), tenant)
	for _, e := range up.Errors {
		target := e.Target
		if orig, ok := remap.take(e.Target); ok {
			target = orig
		} else if target != "" {
			target = lookupDevice(target)
		}
		fails = append(fails, batchCreateFailure{Target: target, Error: e.Error})
	}
	paginate.WriteJSON(w, http.StatusCreated, map[string]interface{}{
		"count":   up.Count,
		"created": up.Created,
		"errors":  fails,
	})
}

// ============================================================================
// canary 代理
// ============================================================================

// upstreamCanaryPhase 上游 canary 响应阶段摘要（对齐 task-svc gateway_canary）。
type upstreamCanaryPhase struct {
	Phase            int      `json:"phase"`
	DeviceIDs        []string `json:"deviceIDs"`
	DisplayDeviceIDs []string `json:"displayDeviceIDs,omitempty"`
	Status           string   `json:"status"`
}

// handleCanaryCreateProxy 代理 POST /api/v1/tasks/canary 到 task-svc。
//
// 校验同本地 handleCanaryCreate（deviceIDs/command/taskType/validateCommand/strategy）；
// 不套 RouteTaskCreate() 409 门。逐 deviceID 解析为 agentID：任一失败 → 400
// {"error":"device <devID>: <reason>"}（已知边界：本地是逐项 failed；代理模式不允许把
// 无效设备送进 task-svc 生成永不领取的任务）。全部有效后送上游，返回时把
// phases[].deviceIDs 从 agentID 回映为原 deviceID（请求映射优先，缺失则设备反查）。
func (s *Server) handleCanaryCreateProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:write"); !ok {
		return
	}
	var body struct {
		DeviceIDs  []string          `json:"deviceIDs"`
		TaskType   string            `json:"taskType"`
		Command    string            `json:"command"`
		Content    string            `json:"content"`
		Path       string            `json:"path"`
		Strategy   string            `json:"strategy"`
		Percentage int               `json:"percentage"`
		Groups     []string          `json:"groups"`
		Labels     map[string]string `json:"labels"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(body.DeviceIDs) == 0 {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "deviceIDs is required"})
		return
	}
	if body.Command == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command is required"})
		return
	}
	if body.TaskType == "" {
		body.TaskType = "shell"
	}
	if body.TaskType == "shell" {
		if err := validateCommand(body.Command); err != nil {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "command validation failed: " + err.Error()})
			return
		}
	}
	switch body.Strategy {
	case "percentage", "group", "label":
	default:
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "strategy must be percentage/group/label"})
		return
	}
	if s.store == nil {
		paginate.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "store unavailable"})
		return
	}
	tenant := actx.TenantID
	resolved := s.resolveBatchTargetsForProxy(tenant, body.DeviceIDs)
	agentIDs := make([]string, 0, len(resolved))
	displayIDs := make([]string, 0, len(resolved))
	for _, item := range resolved {
		if item.AgentID == "" {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"error": "device " + item.Original + ": " + item.Err,
			})
			return
		}
		agentIDs = append(agentIDs, item.AgentID)
		// 原始 deviceID 与 agentID 平行透传（L2）：阶段与任务状态都按它回显。
		displayIDs = append(displayIDs, item.Original)
	}
	upReq := map[string]interface{}{
		// task-svc 网关语义：deviceIDs 元素直接作为 AgentId（已在代理层完成翻译）。
		"deviceIDs":        agentIDs,
		"displayDeviceIDs": displayIDs,
		"taskType":         body.TaskType,
		"command":          body.Command,
		"content":          body.Content,
		"path":             body.Path,
		"strategy":         body.Strategy,
		"percentage":       body.Percentage,
		"groups":           body.Groups,
		"labels":           body.Labels,
		"approvalRequired": s.taskApprovalRequired(false), // 生产模式强制审批
		"maxRetries":       s.taskMaxRetries(),
	}
	payload, err := json.Marshal(upReq)
	if err != nil {
		paginate.JSONError(w, http.StatusInternalServerError, "marshal canary request failed")
		return
	}
	resp, handled := s.forwardTaskSvcJSON(w, r, tenant, actx.UserID, http.MethodPost, "/api/v1/tasks/canary", payload)
	if handled {
		return
	}
	if resp.StatusCode != http.StatusCreated {
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	var up struct {
		CanaryID string                `json:"canaryID"`
		Phases   []upstreamCanaryPhase `json:"phases"`
	}
	if err := json.Unmarshal(resp.Body, &up); err != nil || strings.TrimSpace(up.CanaryID) == "" {
		writeTaskSvcProxyBadGateway(w, "invalid canary response from task service")
		return
	}
	remap := newOriginalTargetQueue(resolved)
	lookupDevice := s.agentDeviceLookup(r.Context(), tenant)
	phases := make([]map[string]interface{}, len(up.Phases))
	for i, p := range up.Phases {
		devs := make([]string, len(p.DeviceIDs))
		for j, agentID := range p.DeviceIDs {
			orig, ok := remap.take(agentID)
			if j < len(p.DisplayDeviceIDs) && p.DisplayDeviceIDs[j] != "" {
				// 上游回显的原始 deviceID 优先（L2）；仍消费 remap 队列保持后续阶段对齐。
				devs[j] = p.DisplayDeviceIDs[j]
			} else if ok {
				devs[j] = orig
			} else {
				devs[j] = lookupDevice(agentID)
			}
		}
		phases[i] = map[string]interface{}{
			"phase":     p.Phase,
			"deviceIDs": devs,
			"status":    p.Status,
		}
	}
	// 审计/事件：task-svc service.execCanaryPhase 自身已 emitAudit（canary_exec）/事件/SSE，
	// 代理层不重复补发，避免双写（已知差异，见文件头）。
	paginate.WriteJSON(w, http.StatusCreated, map[string]interface{}{
		"canaryID": up.CanaryID,
		"phases":   phases,
	})
}

// handleCanaryRoutingProxy 路由分派 /api/v1/tasks/canary/{id}[/advance]。
func (s *Server) handleCanaryRoutingProxy(w http.ResponseWriter, r *http.Request) {
	idAndRest := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/canary/")
	if idAndRest == "" || idAndRest == r.URL.Path {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "canary id required"})
		return
	}
	parts := strings.SplitN(idAndRest, "/", 2)
	id := parts[0]
	if len(parts) == 1 {
		s.handleCanaryStatusProxy(w, r, id)
		return
	}
	switch parts[1] {
	case "advance":
		s.handleCanaryAdvanceProxy(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// handleCanaryStatusProxy 代理 GET /api/v1/tasks/canary/{id}：
// 200 响应把 phases[].deviceIDs[] 与 phases[].tasks[].deviceID 从 agentID 回映为
// deviceID，其余字段保留；非 200 原样透传。
func (s *Server) handleCanaryStatusProxy(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:read"); !ok {
		return
	}
	upstreamPath := "/api/v1/tasks/canary/" + url.PathEscape(id) + rawQuerySuffix(r.URL.RawQuery)
	resp, handled := s.forwardTaskSvcJSON(w, r, actx.TenantID, actx.UserID, http.MethodGet, upstreamPath, nil)
	if handled {
		return
	}
	if resp.StatusCode != http.StatusOK {
		writeTaskSvcProxyRaw(w, resp)
		return
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(resp.Body, &payload); err != nil {
		writeTaskSvcProxyBadGateway(w, "invalid canary status response from task service")
		return
	}
	lookupDevice := s.agentDeviceLookup(r.Context(), actx.TenantID)
	if rawPhases, ok := payload["phases"].([]interface{}); ok {
		for _, entry := range rawPhases {
			phase, ok := entry.(map[string]interface{})
			if !ok {
				continue
			}
			// 优先采用 task-svc 回显的原始 deviceID（displayDeviceIDs 透传，L2）；
			// 该字段不属对外契约，回映后一律删除。旧记录无此字段仍走设备反查。
			var rawDisplay []interface{}
			if ds, ok := phase["displayDeviceIDs"].([]interface{}); ok {
				rawDisplay = ds
			}
			delete(phase, "displayDeviceIDs")
			if rawDevs, ok := phase["deviceIDs"].([]interface{}); ok {
				for i, d := range rawDevs {
					if len(rawDisplay) == len(rawDevs) {
						if disp, ok := rawDisplay[i].(string); ok && disp != "" {
							rawDevs[i] = disp
							continue
						}
					}
					if agentID, ok := d.(string); ok && agentID != "" {
						rawDevs[i] = lookupDevice(agentID)
					}
				}
			}
			if rawTasks, ok := phase["tasks"].([]interface{}); ok {
				for _, te := range rawTasks {
					item, ok := te.(map[string]interface{})
					if !ok {
						continue
					}
					if disp, ok := item["displayDeviceID"].(string); ok {
						delete(item, "displayDeviceID")
						if disp != "" {
							item["deviceID"] = disp
							continue
						}
					}
					if agentID, ok := item["deviceID"].(string); ok && agentID != "" {
						item["deviceID"] = lookupDevice(agentID)
					}
				}
			}
		}
	}
	paginate.WriteJSON(w, http.StatusOK, payload)
}

// handleCanaryAdvanceProxy 代理 POST /api/v1/tasks/canary/{id}/advance：转发并透传响应。
func (s *Server) handleCanaryAdvanceProxy(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "task:write"); !ok {
		return
	}
	upstreamPath := "/api/v1/tasks/canary/" + url.PathEscape(id) + "/advance"
	resp, handled := s.forwardTaskSvcJSON(w, r, actx.TenantID, actx.UserID, http.MethodPost, upstreamPath, nil)
	if handled {
		return
	}
	writeTaskSvcProxyRaw(w, resp)
}

// handleCanaryEnhanceProxy 代理 canary 增强子路径（traffic-split / metrics），
// 同时覆盖 /api/v1/tasks/canary/... 与 /api/v1/canary/... 两种前缀（task-svc 双前缀都支持，
// 直接同路径转发）。
//
// 权限/方法/子路径分派与本地 handleCanaryEnhance 逐条对齐：
//   - traffic-split：GET/POST，需 task:write（本地两侧同权限）；
//   - metrics：GET，需 task:read；
//   - 其它方法 405；未知子路径 404。
//
// POST traffic-split 成功（上游 200）补审计 canary_traffic_split（Detail percentage=<n>，
// 与本地同口径；解析请求体百分比）。
func (s *Server) handleCanaryEnhanceProxy(w http.ResponseWriter, r *http.Request) {
	rest := r.URL.Path
	trimmed := false
	for _, prefix := range []string{"/api/v1/tasks/canary/", "/api/v1/canary/"} {
		if strings.HasPrefix(rest, prefix) {
			rest = strings.TrimPrefix(rest, prefix)
			trimmed = true
			break
		}
	}
	if !trimmed || rest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "canary id required"})
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "canary id required"})
		return
	}
	if len(parts) == 1 {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "sub-action required (traffic-split or metrics)"})
		return
	}
	action := parts[1]
	var required string
	switch action {
	case "traffic-split":
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		required = "task:write"
	case "metrics":
		if r.Method != http.MethodGet {
			paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		required = "task:read"
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "unknown sub-path: " + action})
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, required); !ok {
		return
	}
	// 与本地 handleCanaryTrafficSplit/handleCanaryMetrics 同口径：enhance 族要求显式租户。
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		if r.Body != nil {
			limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)
			b, err := io.ReadAll(limited)
			_ = limited.Close()
			if err != nil {
				paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "read body failed"})
				return
			}
			body = b
		}
	}
	upstreamPath := r.URL.Path + rawQuerySuffix(r.URL.RawQuery)
	resp, handled := s.forwardTaskSvcJSON(w, r, actx.TenantID, actx.UserID, r.Method, upstreamPath, body)
	if handled {
		return
	}
	if r.Method == http.MethodPost && action == "traffic-split" && resp.StatusCode == http.StatusOK {
		percentage := 0
		if len(body) > 0 {
			var splitReq struct {
				Percentage int `json:"percentage"`
			}
			if err := json.Unmarshal(body, &splitReq); err == nil {
				percentage = splitReq.Percentage
			}
		}
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: actx.TenantID, UserID: actx.UserID, Action: "canary_traffic_split",
			Target: id, Detail: sanitizeAuditDetail("percentage=" + strconv.Itoa(percentage)),
		})
	}
	writeTaskSvcProxyRaw(w, resp)
}
