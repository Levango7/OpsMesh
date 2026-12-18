// gateway_td60_task_test.go — TD-60 task 侧 P1/P2 项的 task-svc 侧契约测试。
//
// 对应关系（词表/信封与 controlplane 同侧测试互为镜像，任一侧漂移即红）：
//   - T-3 DLQ：GET /api/v1/tasks/dead-letter、POST /{id}/retry、DELETE /{id}/dead-letter
//     （service/store 层与 controlplane store.RetryDeadLetterTask / DeleteTask 同语义）；
//   - T-4 批次聚合词表：batchOverallStatus = completed/partial/failed/running
//     （与 controlplane batchAggregateStatus 逐字同矩阵）；
//   - T-5 任务列表分页：page/pageSize opt-in 信封（镜像 internal/controlplane/paginate）；
//   - T-6 任务状态词表：models 常量与 controlplane statusMachine 白名单对齐
//     （词表矩阵本身由 internal/models/models_test.go 钉住，此处消费同一常量）；
//   - T-7 批量下发：POST /api/v1/tasks/batch（{count,created,errors} 契约与 controlplane 逐字一致）；
//   - T-8 canary 路径族：traffic-split / metrics + /api/v1/canary/ 前端别名族。
package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

const td60Tenant = "t-td60"

// newTD60Gateway 构造带可持有 store 的 Gateway + mux（newTestGateway 不暴露 store，
// DLQ 种子数据需要直接落 store）。
func newTD60Gateway(t *testing.T) (*http.ServeMux, *store.MemoryStore) {
	t.Helper()
	st := store.NewMemoryStore()
	svc := service.NewService(st, st, st, st)
	svc.SetCanaryStore(st)   // T-8 canary API needs a store; mirrors production wiring.
	g := NewGateway(svc, "") // jwtSecret 空=仅租户隔离
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	return mux, st
}

// td60Do 发带租户头的请求（模拟网关注入，对齐 doReq 的形态）。
func td60Do(t *testing.T, mux *http.ServeMux, tenant, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// seedDeadLetterTask 直接落一条任务（绕过上报状态机，精确控制 DeadLetter 位）。
func seedDeadLetterTask(t *testing.T, st *store.MemoryStore, id, tenant, status string, deadLetter bool) {
	t.Helper()
	if _, err := st.CreateTask(&models.Task{
		TaskID:     id,
		AgentID:    "dev-" + id,
		TenantID:   tenant,
		Type:       models.TaskTypeShell,
		Command:    "echo " + id,
		Status:     status,
		DeadLetter: deadLetter,
		MaxRetries: 3,
	}); err != nil {
		t.Fatalf("seed task %s: %v", id, err)
	}
}

// ============================================================================
// T-3：DLQ list / retry / purge
// ============================================================================

func TestTD60_DLQ_ListRetryPurge(t *testing.T) {
	mux, st := newTD60Gateway(t)
	seedDeadLetterTask(t, st, "dlq-1", td60Tenant, models.TaskStatusFailed, true)
	seedDeadLetterTask(t, st, "dlq-2", td60Tenant, models.TaskStatusFailed, true)
	seedDeadLetterTask(t, st, "failed-no-dlq", td60Tenant, models.TaskStatusFailed, false)
	seedDeadLetterTask(t, st, "done-ok", td60Tenant, models.TaskStatusDone, false)
	seedDeadLetterTask(t, st, "dlq-other-tenant", "t-other", models.TaskStatusFailed, true)

	// 列表：只含 DeadLetter=true 且 failed 的本租户任务 → 裸数组 2 条。
	rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/dead-letter", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("DLQ list = %d; body=%s", rec.Code, rec.Body.String())
	}
	var bare []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bare); err != nil {
		t.Fatalf("DLQ list 应为裸数组（无 page 时向后兼容）: %v; body=%s", err, rec.Body.String())
	}
	if len(bare) != 2 {
		t.Fatalf("DLQ 列表应只含本租户 2 条死信，got %d", len(bare))
	}

	// 分页信封：page=1&pageSize=1 → total=2、data 1 条、hasMore=true。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/dead-letter?page=1&pageSize=1", "")
	var env struct {
		Data     []json.RawMessage `json:"data"`
		Total    int               `json:"total"`
		Page     int               `json:"page"`
		PageSize int               `json:"pageSize"`
		HasMore  bool              `json:"hasMore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("DLQ 分页信封: %v; body=%s", err, rec.Body.String())
	}
	if env.Total != 2 || env.Page != 1 || env.PageSize != 1 || !env.HasMore || len(env.Data) != 1 {
		t.Fatalf("DLQ 分页信封 = %+v", env)
	}

	// 越界页 → 空 data、hasMore=false。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/dead-letter?page=9&pageSize=10", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("DLQ 越界页: %v; body=%s", err, rec.Body.String())
	}
	if env.Total != 2 || env.HasMore || len(env.Data) != 0 {
		t.Fatalf("DLQ 越界页 = %+v", env)
	}

	// 非整数 page → 400（与 controlplane B1 行为一致）。
	if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/dead-letter?page=abc", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("DLQ page=abc = %d, want 400", rec.Code)
	}

	// retry：200 + {"status":"retry","taskID"}；任务被复位（pending / deadLetter=false / retry=0）。
	rec = td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/dlq-1/retry", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("retry = %d; body=%s", rec.Code, rec.Body.String())
	}
	var retryResp struct {
		Status string `json:"status"`
		TaskID string `json:"taskID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &retryResp); err != nil {
		t.Fatalf("retry decode: %v; body=%s", err, rec.Body.String())
	}
	if retryResp.Status != "retry" || retryResp.TaskID != "dlq-1" {
		t.Fatalf("retry 响应体与 controlplane 契约不符: %+v", retryResp)
	}
	got := st.GetTask("dlq-1")
	if got == nil || got.Status != models.TaskStatusPending || got.DeadLetter || got.RetryCount != 0 || got.ClaimedBy != "" {
		t.Fatalf("retry 后任务未按本地语义复位: %+v", got)
	}

	// retry 非 dead-letter 任务 → 404；retry 他租户任务 → 404（不泄露存在性）。
	if rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/done-ok/retry", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("retry 非 dead-letter = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/dlq-other-tenant/retry", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("retry 他租户 = %d, want 404", rec.Code)
	}

	// purge：200 + {"status":"purged","taskID"}；任务行删除（再查 404，再 purge 404）。
	rec = td60Do(t, mux, td60Tenant, http.MethodDelete, "/api/v1/tasks/dlq-2/dead-letter", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d; body=%s", rec.Code, rec.Body.String())
	}
	var purgeResp struct {
		Status string `json:"status"`
		TaskID string `json:"taskID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &purgeResp); err != nil {
		t.Fatalf("purge decode: %v; body=%s", err, rec.Body.String())
	}
	if purgeResp.Status != "purged" || purgeResp.TaskID != "dlq-2" {
		t.Fatalf("purge 响应体与 controlplane 契约不符: %+v", purgeResp)
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/dlq-2", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("purge 后 GET = %d, want 404", rec.Code)
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodDelete, "/api/v1/tasks/dlq-2/dead-letter", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("重复 purge = %d, want 404", rec.Code)
	}
}

// ============================================================================
// T-5：任务列表分页（与 controlplane handleListTasks 同形）
// ============================================================================

func TestTD60_TaskList_Pagination(t *testing.T) {
	mux, st := newTD60Gateway(t)
	for i := 0; i < 25; i++ {
		seedDeadLetterTask(t, st, fmt.Sprintf("pg-%02d", i), td60Tenant, models.TaskStatusPending, false)
	}

	// page=1&pageSize=10 → 信封：total=25、data 10 条、hasMore=true。
	rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks?page=1&pageSize=10", "")
	var env struct {
		Data     []json.RawMessage `json:"data"`
		Total    int               `json:"total"`
		Page     int               `json:"page"`
		PageSize int               `json:"pageSize"`
		HasMore  bool              `json:"hasMore"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("分页信封: %v; body=%s", err, rec.Body.String())
	}
	if env.Total != 25 || env.Page != 1 || env.PageSize != 10 || !env.HasMore || len(env.Data) != 10 {
		t.Fatalf("第 1 页 = %+v", env)
	}

	// 尾页：page=3&pageSize=10 → 5 条、hasMore=false。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks?page=3&pageSize=10", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("尾页: %v", err)
	}
	if len(env.Data) != 5 || env.HasMore || env.Total != 25 {
		t.Fatalf("尾页 = %+v", env)
	}

	// 越界页（空页）：page=9 → data=[]、hasMore=false。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks?page=9&pageSize=10", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("越界页: %v; body=%s", err, rec.Body.String())
	}
	if env.Total != 25 || env.HasMore || len(env.Data) != 0 {
		t.Fatalf("越界页 = %+v", env)
	}

	// pageSize 上限 200 收敛。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks?page=1&pageSize=500", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("pageSize clamp: %v", err)
	}
	if env.PageSize != 200 || len(env.Data) != 25 || env.HasMore {
		t.Fatalf("pageSize clamp = %+v", env)
	}

	// 不传 page → 裸数组（向后兼容）。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks", "")
	var bare []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bare); err != nil {
		t.Fatalf("裸数组形态: %v; body=%.40s", err, rec.Body.String())
	}
	if len(bare) != 25 {
		t.Fatalf("裸数组应含全部 25 条，got %d", len(bare))
	}

	// 非整数 page/pageSize → 400。
	for _, q := range []string{"?page=abc", "?page=1&pageSize=xyz"} {
		if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks"+q, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400", q, rec.Code)
		}
	}
}

// ============================================================================
// T-4：批次聚合状态词表（与 controlplane batchAggregateStatus 同矩阵）
// ============================================================================

func TestTD60_BatchOverallStatus_Vocabulary(t *testing.T) {
	cases := []struct {
		name                string
		total, succ, failed int
		want                string
	}{
		{"all-succeeded", 3, 3, 0, "completed"},
		{"mixed-partial", 3, 2, 1, "partial"},
		{"all-failed", 3, 0, 3, "failed"},
		{"in-progress", 3, 1, 1, "running"},
		{"nothing-done", 3, 0, 0, "running"},
		{"empty-batch", 0, 0, 0, "running"},
	}
	for _, tc := range cases {
		if got := batchOverallStatus(tc.total, tc.succ, tc.failed); got != tc.want {
			t.Errorf("%s: batchOverallStatus(%d,%d,%d) = %q, want %q（T-4 词表与 controlplane 一致）",
				tc.name, tc.total, tc.succ, tc.failed, got, tc.want)
		}
	}
	// 旧词表值（succeeded/pending）不得再被推导出来。
	for _, legacy := range []string{"succeeded", "pending"} {
		for _, tc := range cases {
			if got := batchOverallStatus(tc.total, tc.succ, tc.failed); got == legacy {
				t.Errorf("旧词表值 %q 仍在输出（词表漂移）", legacy)
			}
		}
	}
}

// ============================================================================
// T-7：POST /api/v1/tasks/batch（多 agent 批量下发，{count,created,errors} 契约）
// ============================================================================

func TestTD60_BatchCreateTasks(t *testing.T) {
	mux, st := newTD60Gateway(t)

	// 正常批量下发：201 + count/created/errors 键集合与 controlplane 逐字一致。
	rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/batch",
		`{"targets":["a-1","a-2","a-3"],"type":"shell","command":"echo t7","approvalRequired":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch create = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Count   int      `json:"count"`
		Created []string `json:"created"`
		Errors  []struct {
			Target string `json:"target"`
			Error  string `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v; body=%s", err, rec.Body.String())
	}
	if resp.Count != 3 || len(resp.Created) != 3 || len(resp.Errors) != 0 {
		t.Fatalf("批量下发响应不符: %+v", resp)
	}
	// 每个目标确实落库（租户隔离 + 审批位随模板下传）。
	for _, id := range resp.Created {
		got := st.GetTask(id)
		if got == nil {
			t.Fatalf("created 中的任务 %s 未落库", id)
		}
		if got.TenantID != td60Tenant {
			t.Errorf("任务 %s 租户 = %q, want %q", id, got.TenantID, td60Tenant)
		}
		if !got.ApprovalRequired {
			t.Errorf("任务 %s 未带 approvalRequired", id)
		}
	}

	// 空 targets / 空 command / 非法 JSON → 400（文案与 controlplane 一致）。
	for _, tc := range []struct{ name, body, wantErr string }{
		{"empty targets", `{"command":"echo x"}`, "targets is required (non-empty)"},
		{"empty command", `{"targets":["a-1"]}`, "command is required"},
	} {
		rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/batch", tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400; body=%s", tc.name, rec.Code, rec.Body.String())
			continue
		}
		var errBody map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] != tc.wantErr {
			t.Errorf("%s 错误文案不符: %s", tc.name, rec.Body.String())
		}
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/batch", `{invalid`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid JSON = %d, want 400", rec.Code)
	}

	// 非 POST → 405（controlplane 的 GET 分支同形：handler 内 405）。
	if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/batch", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET batch = %d, want 405", rec.Code)
	}
}

// ============================================================================
// T-8：canary traffic-split / metrics + /api/v1/canary/ 别名族
// ============================================================================

func TestTD60_CanaryEnhance_Paths(t *testing.T) {
	mux, _ := newTD60Gateway(t)

	// 创建灰度（label 策略单阶段，第一阶段立即执行）。
	rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["d-1","d-2"],"taskType":"shell","command":"echo t8","strategy":"label"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("canary create = %d; body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		CanaryID string `json:"canaryID"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.CanaryID == "" {
		t.Fatal("canaryID 为空")
	}

	// 任务域前缀：GET traffic-split（当前比例）→ 200 {canaryID, percentage}。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/canary/"+created.CanaryID+"/traffic-split", "")
	var split struct {
		CanaryID   string `json:"canaryID"`
		Percentage int    `json:"percentage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &split); err != nil {
		t.Fatalf("GET traffic-split: %v; body=%s", err, rec.Body.String())
	}
	if rec.Code != http.StatusOK || split.CanaryID != created.CanaryID {
		t.Fatalf("GET traffic-split = %d %+v", rec.Code, split)
	}

	// POST traffic-split（0-100 校验 + 写入）。
	rec = td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/canary/"+created.CanaryID+"/traffic-split",
		`{"percentage":30}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST traffic-split = %d; body=%s", rec.Code, rec.Body.String())
	}
	var setResp struct {
		CanaryID   string `json:"canaryID"`
		Percentage int    `json:"percentage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &setResp); err != nil {
		t.Fatalf("POST traffic-split decode: %v", err)
	}
	if setResp.Percentage != 30 {
		t.Fatalf("percentage = %d, want 30", setResp.Percentage)
	}
	// GET 回读确认落库（canaryStore.UpdateCanary）。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/canary/"+created.CanaryID+"/traffic-split", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &split); err != nil {
		t.Fatalf("alias GET traffic-split: %v", err)
	}
	if split.Percentage != 30 {
		t.Fatalf("alias GET 回读 percentage = %d, want 30（写入未落库）", split.Percentage)
	}

	// metrics：/api/v1/canary/ 前端别名族 → 200 + simulated 标记（不伪造对比数据）。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/canary/"+created.CanaryID+"/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /canary/{id}/metrics = %d; body=%s", rec.Code, rec.Body.String())
	}
	var metrics struct {
		CanaryID   string `json:"canaryID"`
		Simulated  bool   `json:"simulated"`
		Percentage int    `json:"percentage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &metrics); err != nil {
		t.Fatalf("metrics decode: %v; body=%s", err, rec.Body.String())
	}
	if !metrics.Simulated || metrics.Percentage != 30 {
		t.Fatalf("metrics = %+v（simulated 必须为 true，percentage 应为 30）", metrics)
	}
	// 任务域前缀同动作。
	rec = td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/canary/"+created.CanaryID+"/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /tasks/canary/{id}/metrics = %d", rec.Code)
	}

	// 错误语义：未知 canary → 404；percentage 越界 → 400；未知子路径 → 404。
	if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/tasks/canary/no-such/metrics", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown canary metrics = %d, want 404", rec.Code)
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodPost, "/api/v1/tasks/canary/"+created.CanaryID+"/traffic-split",
		`{"percentage":150}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("percentage 150 = %d, want 400", rec.Code)
	}
	if rec := td60Do(t, mux, td60Tenant, http.MethodGet, "/api/v1/canary/"+created.CanaryID+"/no-such", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sub-path = %d, want 404", rec.Code)
	}
}
