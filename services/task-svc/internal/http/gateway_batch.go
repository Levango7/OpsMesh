// gateway_batch.go 实现 task-svc 的批量运维 HTTP API（对齐 controlplane M5 batch-exec）：
//   - POST /api/v1/tasks/batch       批量下发（多 agent 同一任务模板，T-7 补齐）
//   - POST /api/v1/tasks/batch-exec  批量执行（多设备 + 同一任务）
//   - GET  /api/v1/tasks/batch/{id}  批量任务状态查询
//
// 与 controlplane server_batch.go handleBatchExec/handleBatchStatus 的对齐关系：
//   - 请求/响应 JSON 契约一致（camelCase 字段名）
//   - batchID 生成方式一致：crypto/rand → batch-<8 字节 hex>
//   - 批次记录经 service 落 batchStore：SQL 模式持久化到 batches 表（Payload 列存
//     本文件 batchTask 的 JSON），Memory 模式落内存索引——重启不丢，与 gRPC
//     BatchService 共用同一存储；任务实例本身同样持久化在 store 中
//
// 与 controlplane 的差异（task-svc 网关层约束）：
//   - task-svc 不管理 agent/device，省略 lookupAgent 检查，直接为每个 deviceID 创建任务
//   - gateway 层无审计/事件总线/SSE，省略 s.audit / s.bus.Publish / s.publishEvent 调用
//   - 使用 writeJSON/writeError 替换 paginate.WriteJSON/paginate.JSONError
//   - 使用 g.svc.CreateTask（service 层）替换 s.store.CreateTask
//   - service 层 CreateTask 已内置 ValidateCommand，handler 层不再重复校验
//
// 设计：不修改 gateway.go，路由注册由 RegisterBatchRoutes 独立暴露，
// 由 main 或 team leader 统一编排调用。HTTP 网关不持有包级内存索引，批次状态
// 一律通过 service 读写 batchStore（D-1 前置：去内存化）。
package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/pkg/tenant"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// ============================================================================
// 批量执行：批次上下文（持久化在 batchStore.Payload）
// ============================================================================

// batchTask 单次批量执行记录（对齐 controlplane batchTask）。
type batchTask struct {
	BatchID   string          // 批次 ID
	TenantID  string          // 租户
	TaskType  string          // 任务类型
	Command   string          // 命令
	Timeout   int             // 超时（秒）
	CreatedAt time.Time       // 创建时间
	CreatedBy string          // 创建人
	Tasks     []batchTaskItem // 每设备任务详情
}

// batchTaskItem 批量中单设备任务状态。
// JSON tag 使用 camelCase（task-svc 网关契约统一 camelCase，见 gateway.go 头注释）。
type batchTaskItem struct {
	DeviceID string `json:"deviceID"`
	TaskID   string `json:"taskID"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
	// DisplayDeviceID 调用方原始 deviceID（D-1 代理审计 L2）：控制面代理把 deviceID 翻成
	// agentID 送给 task-svc 后，任务仍按 agentID 落库，但持久化原始 deviceID 供查询回显——
	// 同 agent 多设备时不再靠设备反查猜（反查会确定性取字典序最小的设备）。空 = 未提供。
	DisplayDeviceID string `json:"displayDeviceID,omitempty"`
}

// genBatchID 生成批次 ID（batch-<8 字节 hex>），对齐 controlplane genBatchID。
// crypto/rand 失败仅见于系统熵源故障的极端环境：占位 ID 保持非空可用，
// 冲突由 batchStore 主键约束兜底（CreateBatch 失败返回 nil → 500）。
func genBatchID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		logx.Warn(context.Background(), "[task-svc] genBatchID: crypto/rand 读取失败（使用零值占位 ID）",
			"service", "task-svc", "error", err.Error())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

// ============================================================================
// 批量执行 API
// ============================================================================

// handleBatchExec 处理 POST /api/v1/tasks/batch-exec：批量执行。
// 请求体: { deviceIDs: [], taskType, command, content, path, timeout }
// 返回: { batchID, tasks: [{deviceID, taskID, status}] }
//
// 为每个 deviceID 创建一个任务，返回 batchID + 每设备任务详情。
// 单设备创建失败不中断整批（与 controlplane lookupAgent 失败时 continue 语义一致），
// 记录失败原因到对应 item.Error，批次仍创建并返回。
func (g *Gateway) handleBatchExec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		DeviceIDs []string `json:"deviceIDs"`
		TaskType  string   `json:"taskType"`
		Command   string   `json:"command"`
		Content   string   `json:"content"`
		Path      string   `json:"path"`
		Timeout   int      `json:"timeout"`
		// ApprovalRequired 生产模式由 controlplane 代理层强制置 true（客户端只能升不能降）。
		ApprovalRequired bool `json:"approvalRequired"`
		// MaxRetries 可选任务最大重试次数（对齐本地路径 MaxRetries: s.cfg.TaskMaxRetries；
		// 缺省/0 由 service.CreateTask 补成 3）。
		MaxRetries int `json:"maxRetries"`
		// DisplayDeviceIDs 可选，与 DeviceIDs 等长的原始 deviceID 列表（D-1 代理审计 L2）：
		// 控制面代理把 deviceID 翻成 agentID 送进来后，靠它把原始 deviceID 落到批次记录里
		// 供状态查询回显；设备创建任务仍用 DeviceIDs（=agentID）。
		DisplayDeviceIDs []string `json:"displayDeviceIDs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(body.DeviceIDs) == 0 {
		writeError(w, http.StatusBadRequest, "deviceIDs is required (non-empty)")
		return
	}
	if len(body.DisplayDeviceIDs) > 0 && len(body.DisplayDeviceIDs) != len(body.DeviceIDs) {
		writeError(w, http.StatusBadRequest, "displayDeviceIDs must have the same length as deviceIDs")
		return
	}
	if body.Command == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if body.TaskType == "" {
		body.TaskType = "shell"
	}
	tenant := actx.TenantID
	batchID := genBatchID("batch")
	items := make([]batchTaskItem, 0, len(body.DeviceIDs))
	for i, devID := range body.DeviceIDs {
		display := ""
		if i < len(body.DisplayDeviceIDs) {
			display = body.DisplayDeviceIDs[i]
		}
		// task-svc 不管理 agent/device，直接为每个 deviceID 创建任务。
		// service 层 CreateTask 内置 ValidateCommand 校验（等价 controlplane 循环外 validateCommand）。
		task := &taskv1.Task{
			AgentId:          devID,
			TenantId:         tenant,
			Type:             body.TaskType,
			Command:          body.Command,
			Content:          body.Content,
			Path:             body.Path,
			Timeout:          int32(body.Timeout),
			ApprovalRequired: body.ApprovalRequired,
			MaxRetries:       clampMaxRetries(body.MaxRetries),
		}
		created, createErr := g.svc.CreateTask(r.Context(), &taskv1.CreateTaskRequest{Task: task})
		if createErr != nil {
			// 单设备创建失败不中断整批，记录失败原因继续后续设备。
			items = append(items, batchTaskItem{
				DeviceID:        devID,
				Status:          "failed",
				Error:           createErr.Error(),
				DisplayDeviceID: display,
			})
			continue
		}
		items = append(items, batchTaskItem{
			DeviceID:        devID,
			TaskID:          created.TaskId,
			Status:          created.Status,
			DisplayDeviceID: display,
		})
	}
	bt := &batchTask{
		BatchID:   batchID,
		TenantID:  tenant,
		TaskType:  body.TaskType,
		Command:   body.Command,
		Timeout:   body.Timeout,
		CreatedAt: time.Now(),
		CreatedBy: actx.UserID,
		Tasks:     items,
	}
	payload, err := json.Marshal(bt)
	if err != nil {
		writeInternalError(w, r, "handleBatchExec marshal batch", err)
		return
	}
	failedCount := 0
	for _, it := range items {
		if it.TaskID == "" {
			failedCount++
		}
	}
	pendingCount := len(items) - failedCount
	// 批次级计数/状态仅作 store 侧元数据（HTTP 查询仍按实时任务项聚合）：
	// 词表与 HTTP batchOverallStatus 对齐——尚未终态 → running，全部设备创建即失败 → failed。
	batchStatus := models.BatchStatusRunning
	if pendingCount == 0 {
		batchStatus = models.BatchStatusFailed
	}
	saved := g.svc.SaveBatchRecord(&models.BatchTask{
		BatchID:      bt.BatchID,
		TenantID:     bt.TenantID,
		Name:         bt.TaskType, // 非空（默认 shell），gRPC ListBatchTasks 可读
		TotalCount:   len(items),
		SuccessCount: 0,
		FailedCount:  failedCount,
		PendingCount: pendingCount,
		Status:       batchStatus,
		CreatedAt:    bt.CreatedAt,
		Payload:      string(payload),
	})
	if saved == nil {
		// SQL 模式写失败（batches 表不可用/主键冲突等）返回 nil：显式 500，
		// 不再像旧内存索引那样“响应成功但重启即丢”。
		writeInternalError(w, r, "handleBatchExec persist batch", fmt.Errorf("batchStore.CreateBatch returned nil (batchID=%s)", batchID))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"batchID": batchID,
		"tasks":   items,
	})
}

// handleBatchStatus 处理 GET /api/v1/tasks/batch/{id}：批量任务状态。
// 实时刷新每个任务的状态（从 service 层 GetTask 拉取最新状态）。
// 返回: { batchID, taskType, command, createdAt, createdBy, tasks: [{deviceID, taskID, status}] }
func (g *Gateway) handleBatchStatus(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	rec := g.svc.GetBatchRecord(id)
	if rec == nil {
		writeError(w, http.StatusNotFound, "batch not found")
		return
	}
	// Payload 为空/坏（例如 gRPC 侧 CreateBatchTask 创建的批次没有 payload）→ 404：
	// 保持 HTTP 端点此前不认识 gRPC 批次的行为（旧内存索引从未登记它们）。
	// 先于租户校验，跨租户请求非 HTTP 批次也统一得到 404，不泄露存在性。
	if rec.Payload == "" {
		writeError(w, http.StatusNotFound, "batch not found")
		return
	}
	var bt batchTask
	if err := json.Unmarshal([]byte(rec.Payload), &bt); err != nil || bt.BatchID == "" {
		errMsg := "payload batchID empty"
		if err != nil {
			errMsg = err.Error()
		}
		logx.Warn(context.Background(), "[task-svc] handleBatchStatus: batch payload 不可用，按不存在处理",
			"service", "task-svc", "batchID", id, "error", errMsg)
		writeError(w, http.StatusNotFound, "batch not found")
		return
	}
	// 租户隔离：持久化记录的批次租户与请求租户不一致时 403（防跨租户查询）。
	// SameTenant 归一空租户为 default：空租户上下文不再跳过校验（与 controlplane 同口径）。
	if !tenant.SameTenant(actx.TenantID, rec.TenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	// 实时刷新每个任务的状态。
	items := make([]batchTaskItem, len(bt.Tasks))
	succeeded, failed := 0, 0
	for i, it := range bt.Tasks {
		items[i] = it
		if it.TaskID == "" {
			// 创建阶段即失败的设备（无 TaskID），保留原状态不刷新。
			failed++
			continue
		}
		t, getErr := g.svc.GetTask(r.Context(), &taskv1.GetTaskRequest{TaskId: it.TaskID})
		if getErr == nil && t != nil {
			items[i].Status = t.Status
		}
		switch items[i].Status {
		case models.TaskStatusFailed, models.TaskStatusCancelled, models.TaskStatusRejected:
			failed++
		case models.TaskStatusDone:
			succeeded++
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"batchID":   bt.BatchID,
		"taskType":  bt.TaskType,
		"command":   bt.Command,
		"createdAt": bt.CreatedAt,
		"createdBy": bt.CreatedBy,
		// 批次级统计（docs/td60-task-contract-audit.md §3 待办 2）：
		// 前端 BatchView.vue:78-90 读 total/succeeded/failed/status，
		// 而此前两侧都不返回，UI 四个统计位恒 0、status 恒「—」。
		// 从刷新后的 items 聚合（而非 store 计数）：store 侧计数仅是创建时元数据，
		// 与实时任务项状态不保证同步，按实际任务项聚合才不会说谎。
		"total":     len(items),
		"succeeded": succeeded,
		"failed":    failed,
		"pending":   len(items) - succeeded - failed,
		"status":    batchOverallStatus(len(items), succeeded, failed),
		"tasks":     items,
	})
}

// batchOverallStatus 由计数推导批次级状态（供 UI 的 status 位）。
//
// TD-60 T-4（2026-12-17）词表统一：与 controlplane server_batch.go 的
// batchAggregateStatus 逐字同语义——
//
//	全部任务项进入终态且无失败 ⇒ completed；全部终态且全部失败 ⇒ failed；
//	全部终态且混合 ⇒ partial；仍有未终态任务项（含 total=0）⇒ running。
//
// 旧词表（全成功=succeeded、全未完成=pending）废弃：前端 BatchView.vue 的
// status-badge 只认 completed/failed/pending/running（succeeded 无样式位），
// 且 controlplane 对外契约即 completed/partial/failed/running。该值是 HTTP 聚合
// 推导值、不落库——models.BatchStatus* 持久化常量不动，存量数据语义不变。
func batchOverallStatus(total, succeeded, failed int) string {
	if total <= 0 || succeeded+failed < total {
		return "running"
	}
	switch {
	case failed == 0:
		return "completed"
	case succeeded == 0:
		return "failed"
	default:
		return "partial"
	}
}

// clampMaxRetries 把可选 maxRetries 规范为 taskv1.Task.MaxRetries（负值按 0 = 默认值处理）。
func clampMaxRetries(v int) int32 {
	if v < 0 {
		return 0
	}
	return int32(v)
}

// handleBatchCreateTasks 处理 POST /api/v1/tasks/batch：向多台 agent 批量下发同一任务模板
// （TD-60 T-7：补齐与 controlplane server_tasks.go handleBatchCreateTasks 的双轨差异）。
// 请求体：{ "targets":["a1","a2"], "type","command","content","path","schedule","approvalRequired" }
// 响应：201 { "count": n, "created": [taskID...], "errors": [{"target","error"}...] }，
// 键名与 controlplane 逐字一致（docs/api-reference.md 任务族既有文档面不变）。
//
// 与 controlplane 的差异（同 handleBatchExec 的网关层约束）：
//   - task-svc 不管理 agent，省略 lookupAgent 检查，直接为每个 target 创建任务；
//     逐台失败经 errors 数组如实返回（不中断整批）；
//   - service 层 CreateTask 已内置 ValidateCommand（等价 controlplane 循环外校验）；
//   - 无审计/事件总线/SSE（与 batch-exec 同口径）。
//
// 非 POST 方法 → 405（controlplane 的 GET 分支同形：handler 内 405）。
func (g *Gateway) handleBatchCreateTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	actx, err := g.extractAuth(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	var body struct {
		Targets          []string `json:"targets"`
		Type             string   `json:"type"`
		Command          string   `json:"command"`
		Content          string   `json:"content"`
		Path             string   `json:"path"`
		Schedule         string   `json:"schedule"`
		ApprovalRequired bool     `json:"approvalRequired"`
		// MaxRetries 可选任务最大重试次数（对齐本地路径 MaxRetries: s.cfg.TaskMaxRetries）。
		MaxRetries int `json:"maxRetries"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(body.Targets) == 0 {
		writeError(w, http.StatusBadRequest, "targets is required (non-empty)")
		return
	}
	if body.Command == "" {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if body.Type == "" {
		body.Type = "shell"
	}
	tenant := actx.TenantID
	created := make([]string, 0, len(body.Targets))
	type fail struct {
		Target string `json:"target"`
		Error  string `json:"error"`
	}
	fails := make([]fail, 0)
	for _, tid := range body.Targets {
		task := &taskv1.Task{
			AgentId:          tid,
			TenantId:         tenant,
			Type:             body.Type,
			Command:          body.Command,
			Content:          body.Content,
			Path:             body.Path,
			Schedule:         body.Schedule,
			ApprovalRequired: body.ApprovalRequired,
			MaxRetries:       clampMaxRetries(body.MaxRetries),
		}
		resp, createErr := g.svc.CreateTask(r.Context(), &taskv1.CreateTaskRequest{Task: task})
		if createErr != nil {
			// 与 controlplane 同口径：没落库的目标进 errors，不进 created。
			fails = append(fails, fail{Target: tid, Error: "create task failed: " + createErr.Error()})
			continue
		}
		created = append(created, resp.TaskId)
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"count":   len(created),
		"created": created,
		"errors":  fails,
	})
}

// handleBatchRouting 路由分派 /api/v1/tasks/batch/{id}。
//
// GET → handleBatchStatus
func (g *Gateway) handleBatchRouting(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/batch/")
	if id == "" {
		writeError(w, http.StatusBadRequest, "batch id required")
		return
	}
	// 仅支持单段 id（无子路径），子路径返回 404。
	if strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	g.handleBatchStatus(w, r, id)
}

// RegisterBatchRoutes 注册批量执行相关路由到给定 mux。
//
// 路由与 gateway.go RegisterRoutes 中的 /api/v1/tasks/ 前缀存在重叠，
// 但 http.ServeMux 按最长前缀匹配：/api/v1/tasks/batch-exec 和 /api/v1/tasks/batch/
// 比 /api/v1/tasks/ 更具体，会优先匹配，不会冲突。
//
// 由 main 在 RegisterRoutes 之外单独调用（或由 team leader 统一编排）。
func (g *Gateway) RegisterBatchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/tasks/batch", g.handleBatchCreateTasks)
	mux.HandleFunc("/api/v1/tasks/batch-exec", g.handleBatchExec)
	mux.HandleFunc("/api/v1/tasks/batch/", g.handleBatchRouting)
}
