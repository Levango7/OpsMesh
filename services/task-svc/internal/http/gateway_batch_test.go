// gateway_batch_test.go — 批量执行 HTTP handler 单测。
//
// 覆盖端点：
//   - POST /api/v1/tasks/batch-exec   批量执行
//   - GET  /api/v1/tasks/batch/{id}   批量状态查询
//
// 测试模式对齐 device-svc gateway_test.go：newTestGateway + doReq 辅助函数。
// 本文件定义共享辅助函数（newTestGateway / doReq），供 canary/approval 测试复用。
package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/approval"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

// newTestGateway 构造带全路由的 task-svc Gateway + mux（batch/canary/approval 均可用）。
//
// 设计：
//   - MemoryStore 同时实现 TaskStore/ScheduleStore/ResultStore/BatchStore/CanaryStore
//   - SetCanaryStore 注入灰度存储（否则 canary API 返回 503）
//   - SetApprovalEngine 注入审批引擎（否则 approval API 返回 503）
//   - jwtSecret="" → 仅租户隔离，不校验 token（actx.UserID 为空串）
//   - 每次调用新建独立 MemoryStore，batch/canary 状态天然按测试隔离（不再有包级内存索引）
func newTestGateway(t *testing.T) *http.ServeMux {
	t.Helper()

	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	svc.SetCanaryStore(st) // 注入灰度存储，使 canary API 可用

	g := NewGateway(svc, "") // jwtSecret 空=仅租户隔离
	g.SetApprovalEngine(approval.New())

	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	return mux
}

// doReq 发请求并返回 recorder（对齐 device-svc gateway_test.go doReq）。
func doReq(t *testing.T, mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// ============ POST /api/v1/tasks/batch-exec ============

// TestBatchExec_Create 验证批量执行正常创建：201 + batchID + 每设备任务详情。
func TestBatchExec_Create(t *testing.T) {
	mux := newTestGateway(t)

	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1","dev-2","dev-3"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec: got %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string `json:"batchID"`
		Tasks   []struct {
			DeviceID string `json:"deviceID"`
			TaskID   string `json:"taskID"`
			Status   string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("batch exec 响应解析失败: %v", err)
	}
	if resp.BatchID == "" {
		t.Fatal("batchID 不应为空")
	}
	if len(resp.Tasks) != 3 {
		t.Fatalf("期望 3 个任务，实际 %d", len(resp.Tasks))
	}
	for _, task := range resp.Tasks {
		if task.TaskID == "" || task.Status == "" {
			t.Fatalf("任务回显异常（taskID/status 不应为空）: %+v", task)
		}
	}
}

// TestBatchExec_BadRequests 验证批量执行的参数校验：方法/JSON/空deviceIDs/空command。
func TestBatchExec_BadRequests(t *testing.T) {
	mux := newTestGateway(t)

	// 方法错误：GET → 405。
	rec := doReq(t, mux, http.MethodGet, "/api/v1/tasks/batch-exec", "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET batch-exec: got %d, want 405", rec.Code)
	}

	// 无效 JSON → 400。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", `{invalid`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON: got %d, want 400", rec.Code)
	}

	// 空 deviceIDs → 400。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", `{"command":"echo hi"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty deviceIDs: got %d, want 400", rec.Code)
	}

	// 空 command → 400。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["dev-1"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty command: got %d, want 400", rec.Code)
	}
}

// ============ GET /api/v1/tasks/batch/{id} ============

// TestBatchStatus_Query 验证批量状态查询：创建后查询 200 + 不存在 404 + 方法错误 405。
func TestBatchStatus_Query(t *testing.T) {
	mux := newTestGateway(t)

	// 先创建一个批量任务。
	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1","dev-2"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec create: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		BatchID string `json:"batchID"`
		Tasks   []struct {
			DeviceID string `json:"deviceID"`
			TaskID   string `json:"taskID"`
			Status   string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("batch exec 解析失败: %v", err)
	}

	// 查询存在的 batch → 200。
	rec = doReq(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		BatchID   string `json:"batchID"`
		TaskType  string `json:"taskType"`
		Command   string `json:"command"`
		CreatedBy string `json:"createdBy"`
		Tasks     []struct {
			DeviceID string `json:"deviceID"`
			TaskID   string `json:"taskID"`
			Status   string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("batch status 解析失败: %v", err)
	}
	if statusResp.BatchID != createResp.BatchID {
		t.Fatalf("batchID 不匹配: got %s, want %s", statusResp.BatchID, createResp.BatchID)
	}
	if len(statusResp.Tasks) != 2 {
		t.Fatalf("期望 2 个任务，实际 %d", len(statusResp.Tasks))
	}

	// 查询不存在的 batch → 404。
	rec = doReq(t, mux, http.MethodGet, "/api/v1/tasks/batch/no-such-batch", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing batch: got %d, want 404", rec.Code)
	}

	// 方法错误：POST → 405。
	rec = doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST batch status: got %d, want 405", rec.Code)
	}
}

// TestBatchStatus_StatsFields 验证批量状态响应带批次级统计字段。
//
// 背景（docs/td60-task-contract-audit.md §3）：前端 BatchView.vue:78-90 读
// total/succeeded/failed/status，而此前两侧 handleBatchStatus 都不返回，
// UI 四个统计位恒 0、status 恒「—」。task-svc 侧本次补齐
// total/succeeded/failed/pending/status 五个字段。
func TestBatchStatus_StatsFields(t *testing.T) {
	mux := newTestGateway(t)

	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1","dev-2","dev-3"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec create: got %d, body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		BatchID string `json:"batchID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("batch exec 解析失败: %v", err)
	}
	if createResp.BatchID == "" {
		t.Fatal("batchID 不应为空")
	}

	rec = doReq(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var statusResp struct {
		BatchID   string `json:"batchID"`
		Total     int    `json:"total"`
		Succeeded int    `json:"succeeded"`
		Failed    int    `json:"failed"`
		Pending   int    `json:"pending"`
		Status    string `json:"status"`
		Tasks     []struct {
			Status string `json:"status"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("batch status 解析失败: %v", err)
	}
	// total 必须等于任务项数；计数自洽（succeeded+failed+pending == total）。
	if statusResp.Total != len(statusResp.Tasks) || statusResp.Total != 3 {
		t.Fatalf("total 应等于任务项数 3，实际 total=%d tasks=%d",
			statusResp.Total, len(statusResp.Tasks))
	}
	if got := statusResp.Succeeded + statusResp.Failed + statusResp.Pending; got != statusResp.Total {
		t.Errorf("计数不自洽：succeeded(%d)+failed(%d)+pending(%d)=%d，期望 %d",
			statusResp.Succeeded, statusResp.Failed, statusResp.Pending, got, statusResp.Total)
	}
	// status 必须非空（前端 status 位此前恒「—」）。
	if statusResp.Status == "" {
		t.Error("批次级 status 不应为空")
	}
}

// TestBatchStatus_NoCrossGatewayState 验证批次状态经各 Gateway 自己的 batchStore 隔离，
// 而不是包级共享内存索引：mux1 创建的批次在 mux2（独立 MemoryStore）查不到。
func TestBatchStatus_NoCrossGatewayState(t *testing.T) {
	mux1 := newTestGateway(t)
	mux2 := newTestGateway(t)

	rec := doReq(t, mux1, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec create: got %d; body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		BatchID string `json:"batchID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("batch exec 解析失败: %v", err)
	}

	rec = doReq(t, mux2, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("独立 Gateway 应查不到另一实例创建的批次: got %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
}

// TestBatchStatus_TenantIsolation 验证租户隔离取持久化记录里的 TenantID：
// 他租户查询 403 tenant mismatch，同租户 200。
func TestBatchStatus_TenantIsolation(t *testing.T) {
	mux := newTestGateway(t)

	rec := td60Do(t, mux, "tenant-a", http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec create: got %d; body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		BatchID string `json:"batchID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("batch exec 解析失败: %v", err)
	}

	rec = td60Do(t, mux, "tenant-b", http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("跨租户查询: got %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] != "tenant mismatch" {
		t.Fatalf("跨租户错误体不符: %s", rec.Body.String())
	}

	rec = td60Do(t, mux, "tenant-a", http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("同租户查询: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

// TestBatchStatus_GRPCBatchWithoutPayloadReturns404 验证 gRPC CreateBatchTask 创建的批次
// （batchStore 记录无 HTTP Payload）经 HTTP GET 仍按 404 处理，保持旧端点行为不变。
func TestBatchStatus_GRPCBatchWithoutPayloadReturns404(t *testing.T) {
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	created, err := svc.CreateBatchTask(context.Background(), &taskv1.CreateBatchTaskRequest{
		TenantId: "default",
		Name:     "grpc-batch",
		Type:     models.TaskTypeShell,
		Command:  "echo grpc",
		AgentIds: []string{"agent-1"},
	})
	if err != nil {
		t.Fatalf("CreateBatchTask: %v", err)
	}
	g := NewGateway(svc, "")
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)

	rec := doReq(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+created.GetBatchId(), "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("gRPC 创建的无 payload 批次: got %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
}

// failingBatchStore 模拟 SQL 模式 batches 写入失败（CreateBatch 返回 nil）。
type failingBatchStore struct{ *store.MemoryStore }

func (failingBatchStore) CreateBatch(*models.BatchTask) *models.BatchTask { return nil }

// TestBatchExec_PersistFailureReturns500 验证批次持久化失败时显式返回 500 错误 JSON
// （不再假装创建成功）。
func TestBatchExec_PersistFailureReturns500(t *testing.T) {
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, failingBatchStore{MemoryStore: st})
	g := NewGateway(svc, "")
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)

	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-1"],"command":"echo hello"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("持久化失败: got %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] == "" {
		t.Fatalf("500 应返回错误 JSON: %s", rec.Body.String())
	}
}

// TestBatchExec_DeviceIDsBecomeAgentIDsContract 钉住 D-1 的关键契约：
// task-svc HTTP 网关不管理 device/agent，batch-exec 请求的 deviceIDs 元素被**直接当作**
// 任务的 AgentId 落库（gateway_batch.go handleBatchExec: AgentId=devID）。真栈
// deviceID=dev-<agentID> ≠ agentID，因此 device→agent 翻译必须由控制面代理层完成
// （internal/controlplane/server_batch_proxy.go，D-1）；若后人误以为 task-svc 懂 deviceID
// 并移除代理层翻译，agent 将永远领取不到任务（B2 真栈 batch 全绿会红）。
func TestBatchExec_DeviceIDsBecomeAgentIDsContract(t *testing.T) {
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	g := NewGateway(svc, "")
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)

	rec := doReq(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-<agentID>"],"command":"echo hello"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch exec: got %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string `json:"batchID"`
		Tasks   []struct {
			DeviceID string `json:"deviceID"`
			TaskID   string `json:"taskID"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].TaskID == "" {
		t.Fatalf("期望 1 个 taskID: %+v", resp)
	}
	created, err := svc.GetTask(context.Background(), &taskv1.GetTaskRequest{TaskId: resp.Tasks[0].TaskID})
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got := created.GetAgentId(); got != "dev-<agentID>" {
		t.Fatalf("task-svc 网关应把 deviceIDs 元素原样当 AgentId（D-1 翻译在 controlplane 代理层）: got %q", got)
	}
}
