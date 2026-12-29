// server_batch_proxy_test.go — D-1：代理模式（TASK_SVC_PROXY_ENABLED=true + 外部 task-svc）
// 下 batch/canary 路由转发 task-svc HTTP 网关的契约测试。
//
// 关键差异数据（复刻真栈）：
//   - agent: agent-1 / agent-2（task AgentId 维度）
//   - device: dev-agent-1 / dev-agent-2（DeviceID=dev-<agentID>，Managed=true，绑定对应 agent）
//   - 失败项：dev-retired（退役）、dev-unmanaged（未托管）
//
// 假 task-svc 网关按 task-svc 真实语义工作：batch/canary 入参 deviceIDs/targets 直接当
// AgentId 落任务（代理层必须已完成 device→agent 翻译，上游只能看到 agentID）。
package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
)

// ============================================================================
// 假 task-svc HTTP 网关
// ============================================================================

type fakeBatchProxyCall struct {
	Method   string
	Path     string
	RawQuery string
	Tenant   string
	User     string
	Auth     string
	Cookie   string
	Body     []byte
}

type fakeBatchProxyRecord struct {
	BatchID string
	Tasks   []upstreamBatchItem
}

type fakeProxyCanaryPhase struct {
	Phase            int
	DeviceIDs        []string
	DisplayDeviceIDs []string
	Status           string
	Tasks            []upstreamBatchItem
}

type fakeProxyCanary struct {
	CanaryID string
	Phases   []fakeProxyCanaryPhase
}

type fakeBatchProxyTaskSvc struct {
	mu                 sync.Mutex
	calls              []fakeBatchProxyCall
	batches            map[string]*fakeBatchProxyRecord
	canaries           map[string]*fakeProxyCanary
	upstreamErrTargets map[string]bool
	failStatus         int
	failBody           string
	invalidJSON        bool
	seq                int
}

func newFakeBatchProxyTaskSvc() *fakeBatchProxyTaskSvc {
	return &fakeBatchProxyTaskSvc{
		batches:            make(map[string]*fakeBatchProxyRecord),
		canaries:           make(map[string]*fakeProxyCanary),
		upstreamErrTargets: make(map[string]bool),
	}
}

func writeFakeProxyJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeBatchProxyTaskSvc) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		call := fakeBatchProxyCall{
			Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery,
			Tenant: r.Header.Get("X-Tenant-ID"), User: r.Header.Get("X-User-Id"),
			Auth: r.Header.Get("Authorization"), Cookie: r.Header.Get("Cookie"),
			Body: raw,
		}
		f.mu.Lock()
		f.calls = append(f.calls, call)
		failStatus, failBody, invalid := f.failStatus, f.failBody, f.invalidJSON
		f.failStatus, f.failBody, f.invalidJSON = 0, "", false
		errTargets := make(map[string]bool, len(f.upstreamErrTargets))
		for k, v := range f.upstreamErrTargets {
			errTargets[k] = v
		}
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if failStatus != 0 {
			w.WriteHeader(failStatus)
			_, _ = w.Write([]byte(failBody))
			return
		}
		if invalid {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("not-json"))
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/batch-exec":
			f.handleBatchExec(w, raw)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/batch/"):
			f.handleBatchStatus(w, strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/batch/"))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/batch":
			f.handleBatchCreate(w, raw, errTargets)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tasks/canary":
			f.handleCanaryCreate(w, raw)
		case strings.HasPrefix(r.URL.Path, "/api/v1/tasks/canary/"):
			f.handleCanarySub(w, r, strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/canary/"), raw)
		case strings.HasPrefix(r.URL.Path, "/api/v1/canary/"):
			f.handleCanaryAlias(w, r, strings.TrimPrefix(r.URL.Path, "/api/v1/canary/"), raw)
		default:
			writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		}
	})
}

func (f *fakeBatchProxyTaskSvc) handleBatchExec(w http.ResponseWriter, raw []byte) {
	var req struct {
		DeviceIDs        []string `json:"deviceIDs"`
		DisplayDeviceIDs []string `json:"displayDeviceIDs"`
		TaskType         string   `json:"taskType"`
		Command          string   `json:"command"`
	}
	_ = json.Unmarshal(raw, &req)
	f.mu.Lock()
	f.seq++
	seq := f.seq
	batchID := fmt.Sprintf("batch-up-%d", seq)
	items := make([]upstreamBatchItem, 0, len(req.DeviceIDs))
	for i, agentID := range req.DeviceIDs {
		display := ""
		// 模拟 task-svc 真语义：displayDeviceIDs 与 deviceIDs 等长平行，回显到
		// displayDeviceID 字段（D-1 代理审计 L2）。
		if i < len(req.DisplayDeviceIDs) {
			display = req.DisplayDeviceIDs[i]
		}
		items = append(items, upstreamBatchItem{
			DeviceID:        agentID,
			TaskID:          "tk-" + agentID,
			Status:          "pending",
			DisplayDeviceID: display,
		})
	}
	f.batches[batchID] = &fakeBatchProxyRecord{BatchID: batchID, Tasks: items}
	f.mu.Unlock()
	writeFakeProxyJSON(w, http.StatusCreated, map[string]interface{}{
		"batchID": batchID,
		"tasks":   items,
	})
}

func (f *fakeBatchProxyTaskSvc) handleBatchStatus(w http.ResponseWriter, id string) {
	f.mu.Lock()
	rec := f.batches[id]
	if rec == nil {
		f.mu.Unlock()
		writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "batch not found"})
		return
	}
	tasks := append([]upstreamBatchItem(nil), rec.Tasks...)
	f.mu.Unlock()

	succeeded, failed := 0, 0
	for _, t := range tasks {
		switch t.Status {
		case "done", "completed":
			succeeded++
		case "failed", "cancelled", "rejected":
			failed++
		}
	}
	status := "running"
	if len(tasks) > 0 && succeeded+failed == len(tasks) {
		switch {
		case failed == 0:
			status = "completed"
		case succeeded == 0:
			status = "failed"
		default:
			status = "partial"
		}
	}
	writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{
		"batchID":   rec.BatchID,
		"taskType":  "shell",
		"command":   "echo hi",
		"createdAt": "2026-12-26T00:00:00Z",
		"createdBy": "u-rf",
		"total":     len(tasks),
		"succeeded": succeeded,
		"failed":    failed,
		"pending":   len(tasks) - succeeded - failed,
		"status":    status,
		"tasks":     tasks,
	})
}

func (f *fakeBatchProxyTaskSvc) handleBatchCreate(w http.ResponseWriter, raw []byte, errTargets map[string]bool) {
	var req struct {
		Targets []string `json:"targets"`
	}
	_ = json.Unmarshal(raw, &req)
	f.mu.Lock()
	f.seq++
	seq := f.seq
	f.mu.Unlock()
	created := make([]string, 0, len(req.Targets))
	errs := make([]batchCreateFailure, 0)
	for _, target := range req.Targets {
		if errTargets[target] {
			errs = append(errs, batchCreateFailure{Target: target, Error: "simulated create failure"})
			continue
		}
		created = append(created, fmt.Sprintf("tk-create-%d-%s", seq, target))
	}
	writeFakeProxyJSON(w, http.StatusCreated, map[string]interface{}{
		"count":   len(created),
		"created": created,
		"errors":  errs,
	})
}

func (f *fakeBatchProxyTaskSvc) handleCanaryCreate(w http.ResponseWriter, raw []byte) {
	var req struct {
		DeviceIDs        []string `json:"deviceIDs"`
		DisplayDeviceIDs []string `json:"displayDeviceIDs"`
		Strategy         string   `json:"strategy"`
		Percentage       int      `json:"percentage"`
	}
	_ = json.Unmarshal(raw, &req)
	n := len(req.DeviceIDs)
	if req.Strategy == "" || req.Strategy == "percentage" {
		p := req.Percentage
		if p <= 0 {
			p = 10
		}
		if p > 100 {
			p = 100
		}
		n = len(req.DeviceIDs) * p / 100
		if n < 1 && len(req.DeviceIDs) > 0 {
			n = 1
		}
	}
	displaySlice := func(start, end int) []string {
		if len(req.DisplayDeviceIDs) != len(req.DeviceIDs) {
			return nil
		}
		return append([]string(nil), req.DisplayDeviceIDs[start:end]...)
	}
	phases := make([]fakeProxyCanaryPhase, 0, 2)
	p1Displays := displaySlice(0, n)
	p1 := fakeProxyCanaryPhase{
		Phase: 1, DeviceIDs: append([]string(nil), req.DeviceIDs[:n]...),
		DisplayDeviceIDs: p1Displays, Status: "running",
		Tasks: make([]upstreamBatchItem, 0, n),
	}
	for i, agentID := range p1.DeviceIDs {
		display := ""
		if i < len(p1Displays) {
			display = p1Displays[i]
		}
		p1.Tasks = append(p1.Tasks, upstreamBatchItem{
			DeviceID: agentID, TaskID: "tk-canary-" + agentID, Status: "pending", DisplayDeviceID: display,
		})
	}
	phases = append(phases, p1)
	if n < len(req.DeviceIDs) {
		phases = append(phases, fakeProxyCanaryPhase{
			Phase: 2, DeviceIDs: append([]string(nil), req.DeviceIDs[n:]...),
			DisplayDeviceIDs: displaySlice(n, len(req.DeviceIDs)), Status: "pending",
			Tasks: []upstreamBatchItem{},
		})
	}
	f.mu.Lock()
	f.seq++
	canaryID := fmt.Sprintf("canary-up-%d", f.seq)
	f.canaries[canaryID] = &fakeProxyCanary{CanaryID: canaryID, Phases: phases}
	f.mu.Unlock()

	summary := make([]map[string]interface{}, len(phases))
	for i, p := range phases {
		m := map[string]interface{}{
			"phase": p.Phase, "deviceIDs": p.DeviceIDs, "status": p.Status,
		}
		if len(p.DisplayDeviceIDs) > 0 {
			m["displayDeviceIDs"] = p.DisplayDeviceIDs
		}
		summary[i] = m
	}
	writeFakeProxyJSON(w, http.StatusCreated, map[string]interface{}{
		"canaryID": canaryID,
		"phases":   summary,
	})
}

func (f *fakeBatchProxyTaskSvc) writeCanaryStatus(w http.ResponseWriter, id string) {
	f.mu.Lock()
	rec := f.canaries[id]
	if rec == nil {
		f.mu.Unlock()
		writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "canary not found"})
		return
	}
	phases := make([]map[string]interface{}, len(rec.Phases))
	for i, p := range rec.Phases {
		m := map[string]interface{}{
			"phase":      p.Phase,
			"deviceIDs":  append([]string(nil), p.DeviceIDs...),
			"status":     p.Status,
			"tasks":      append([]upstreamBatchItem(nil), p.Tasks...),
			"startedAt":  "2026-12-26T00:00:00Z",
			"finishedAt": "0001-01-01T00:00:00Z",
		}
		if len(p.DisplayDeviceIDs) > 0 {
			m["displayDeviceIDs"] = append([]string(nil), p.DisplayDeviceIDs...)
		}
		phases[i] = m
	}
	f.mu.Unlock()
	writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{
		"canaryID":  rec.CanaryID,
		"strategy":  "percentage",
		"taskType":  "shell",
		"command":   "echo canary",
		"createdAt": "2026-12-26T00:00:00Z",
		"createdBy": "u-rf",
		"phases":    phases,
	})
}

func (f *fakeBatchProxyTaskSvc) handleCanarySub(w http.ResponseWriter, r *http.Request, rest string, raw []byte) {
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		f.writeCanaryStatus(w, id)
		return
	}
	switch parts[1] {
	case "advance":
		if r.Method != http.MethodPost {
			writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		f.mu.Lock()
		_, exists := f.canaries[id]
		f.mu.Unlock()
		if !exists {
			writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "canary not found"})
			return
		}
		writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{
			"canaryID": id, "phase": 2, "status": "running",
		})
	case "traffic-split":
		if r.Method == http.MethodGet {
			writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": 50})
			return
		}
		if r.Method == http.MethodPost {
			var req struct {
				Percentage int `json:"percentage"`
			}
			_ = json.Unmarshal(raw, &req)
			writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": req.Percentage})
			return
		}
		writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	case "metrics":
		if r.Method != http.MethodGet {
			writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": 30, "simulated": true})
	default:
		writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
}

func (f *fakeBatchProxyTaskSvc) handleCanaryAlias(w http.ResponseWriter, r *http.Request, rest string, raw []byte) {
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "sub-action required (traffic-split or metrics)"})
		return
	}
	id := parts[0]
	switch parts[1] {
	case "traffic-split":
		if r.Method == http.MethodGet {
			writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": 50})
			return
		}
		if r.Method == http.MethodPost {
			var req struct {
				Percentage int `json:"percentage"`
			}
			_ = json.Unmarshal(raw, &req)
			writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": req.Percentage})
			return
		}
		writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	case "metrics":
		if r.Method != http.MethodGet {
			writeFakeProxyJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		writeFakeProxyJSON(w, http.StatusOK, map[string]interface{}{"canaryID": id, "percentage": 30, "simulated": true})
	default:
		writeFakeProxyJSON(w, http.StatusNotFound, map[string]string{"error": "unknown sub-path: " + parts[1]})
	}
}

func (f *fakeBatchProxyTaskSvc) markTaskDone(batchID, agentID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := f.batches[batchID]
	if rec == nil {
		return
	}
	for i := range rec.Tasks {
		if rec.Tasks[i].DeviceID == agentID {
			rec.Tasks[i].Status = "done"
		}
	}
}

func (f *fakeBatchProxyTaskSvc) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeBatchProxyTaskSvc) lastCall() fakeBatchProxyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return fakeBatchProxyCall{}
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeBatchProxyTaskSvc) callsByMethodPath(method, path string) []fakeBatchProxyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeBatchProxyCall, 0)
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

// ============================================================================
// 测试夹具
// ============================================================================

func seedBatchProxyFixtures(t *testing.T, s *Server) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"agent-1", "agent-2"} {
		a := s.store.Register(ctx, &proto.AgentInfo{
			AgentID: id, Hostname: "host-" + id, TenantID: rfTenant, Status: "online", Segment: "seg-rf",
		})
		if a == nil {
			t.Fatalf("register agent %s failed", id)
		}
	}
	s.store.UpsertDevice(ctx, &proto.DeviceInfo{
		DeviceID: "dev-agent-1", Segment: "seg-rf", TenantID: rfTenant,
		AgentID: "agent-1", State: "online", Managed: true,
	})
	s.store.UpsertDevice(ctx, &proto.DeviceInfo{
		DeviceID: "dev-agent-2", Segment: "seg-rf", TenantID: rfTenant,
		AgentID: "agent-2", State: "online", Managed: true,
	})
	s.store.UpsertDevice(ctx, &proto.DeviceInfo{
		DeviceID: "dev-retired", Segment: "seg-rf", TenantID: rfTenant,
		AgentID: "agent-1", State: "offline", Managed: true, Retired: true,
	})
	s.store.UpsertDevice(ctx, &proto.DeviceInfo{
		DeviceID: "dev-unmanaged", Segment: "seg-rf", TenantID: rfTenant,
		State: "discovered", Managed: false,
	})
}

// batchProxyMux 按生产 Start() 顺序注册（经真实 register* 方法，验证判据/无 panic）。
func batchProxyMux(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	s.registerTaskRoutes(mux)
	s.registerBatchCreateRoutes(mux)
	s.registerBatchCanaryRoutes(mux)
	s.registerCanaryEnhanceAlias(mux)
	return mux
}

func newBatchProxyEnv(t *testing.T) (*Server, *http.ServeMux, *fakeBatchProxyTaskSvc) {
	t.Helper()
	fake := newFakeBatchProxyTaskSvc()
	ts := httptest.NewServer(fake.handler())
	t.Cleanup(ts.Close)
	t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
	t.Setenv("TASK_SVC_URL", ts.URL)
	s := rfServer(t, 0)
	s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
	seedBatchProxyFixtures(t, s)
	return s, batchProxyMux(s), fake
}

func rfDoWithHeaders(t *testing.T, h http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Tenant-ID", rfTenant)
	r.Header.Set("X-User-Id", "u-rf")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// ============================================================================
// a. 路由表 / 方法语义 / /tasks/{id} 不回归
// ============================================================================

func TestBatchProxy_RouteTableNoConflictAndMethodSemantics(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)

	// GET 字面量仍由 handler 内 405（可观察行为与本地版一致）。
	for _, p := range []string{"/api/v1/tasks/batch", "/api/v1/tasks/batch-exec", "/api/v1/tasks/canary"} {
		rec := rfDo(t, mux, http.MethodGet, p, "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d, want 405; body=%s", p, rec.Code, rec.Body.String())
		}
	}
	// 代理模式 GET /api/v1/tasks/{id} 仍走 handleTaskProxy（不被 batch 字面量吞掉）。
	stub := s.taskServiceClient.(*StubTaskServiceClient)
	stub.AddTask(&taskv1.Task{
		TaskId: "tp-keep-1", AgentId: "agent-1", TenantId: rfTenant,
		Type: "shell", Command: "echo keep", Status: "completed",
	})
	rec := rfDo(t, mux, http.MethodGet, "/api/v1/tasks/tp-keep-1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tp-keep-1") {
		t.Fatalf("GET /api/v1/tasks/{id} 回归: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// batch 状态路由确实命中代理（未知 id → 上游被调用并透传 404）。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/batch-unknown", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown batch = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if got := fake.callsByMethodPath(http.MethodGet, "/api/v1/tasks/batch/batch-unknown"); len(got) != 1 {
		t.Fatalf("未知 batch 未转发上游: calls=%d", len(got))
	}
}

// ============================================================================
// b. batch-exec：device→agent 翻译 + 失败项合并 + 顺序 + 身份头
// ============================================================================

func TestBatchExecProxy_TranslatesDevicesAndMergesFailures(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)

	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1","dev-retired","dev-agent-2"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec proxy = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string          `json:"batchID"`
		Tasks   []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if resp.BatchID != "batch-up-1" {
		t.Fatalf("batchID = %q, want 上游 batch-up-1", resp.BatchID)
	}
	if len(resp.Tasks) != 3 {
		t.Fatalf("tasks = %d, want 3: %+v", len(resp.Tasks), resp.Tasks)
	}
	if resp.Tasks[0].DeviceID != "dev-agent-1" || resp.Tasks[0].TaskID == "" || resp.Tasks[0].Status == "failed" {
		t.Fatalf("tasks[0] = %+v", resp.Tasks[0])
	}
	if resp.Tasks[1].DeviceID != "dev-retired" || resp.Tasks[1].Status != "failed" ||
		resp.Tasks[1].Error == "" || resp.Tasks[1].TaskID != "" {
		t.Fatalf("tasks[1] 应为本地失败的退役设备: %+v", resp.Tasks[1])
	}
	if resp.Tasks[2].DeviceID != "dev-agent-2" || resp.Tasks[2].TaskID == "" || resp.Tasks[2].Status == "failed" {
		t.Fatalf("tasks[2] = %+v", resp.Tasks[2])
	}

	call := fake.lastCall()
	if call.Method != http.MethodPost || call.Path != "/api/v1/tasks/batch-exec" {
		t.Fatalf("上游调用 = %s %s", call.Method, call.Path)
	}
	if call.Tenant != rfTenant || call.User != "u-rf" {
		t.Fatalf("身份头未正确注入: tenant=%q user=%q", call.Tenant, call.User)
	}
	if call.Auth != "" || call.Cookie != "" {
		t.Fatalf("代理转发不得携带 Authorization/Cookie: auth=%q cookie=%q", call.Auth, call.Cookie)
	}
	var upReq struct {
		DeviceIDs []string `json:"deviceIDs"`
		TaskType  string   `json:"taskType"`
		Command   string   `json:"command"`
	}
	if err := json.Unmarshal(call.Body, &upReq); err != nil {
		t.Fatalf("decode upstream body: %v; body=%s", err, call.Body)
	}
	if strings.Join(upReq.DeviceIDs, ",") != "agent-1,agent-2" {
		t.Fatalf("上游 deviceIDs = %v, want [agent-1 agent-2]（task-svc 该字段即 AgentId）", upReq.DeviceIDs)
	}
	if upReq.TaskType != "shell" || upReq.Command != "echo hi" {
		t.Fatalf("上游请求字段异常: %+v", upReq)
	}
	// 审计对齐本地：仅成功（有 TaskID）的 2 项各补发一条 batch_exec。
	audits := s.store.QueryAudits(context.Background(), rfTenant, "batch_exec", time.Time{}, time.Time{}, 0)
	if len(audits) != 2 {
		t.Fatalf("batch_exec 审计条数 = %d, want 2（仅成功项）", len(audits))
	}
	for _, a := range audits {
		if a.Target == "" || !strings.Contains(a.Detail, "batch-up-1") || !strings.Contains(a.Detail, "echo hi") {
			t.Fatalf("batch_exec 审计字段异常: %+v", a)
		}
	}
}

// ============================================================================
// c. batch 状态：agentID→deviceID 回映 + 聚合字段保留
// ============================================================================

func TestBatchStatusProxy_RemapsAgentIDsToDeviceIDs(t *testing.T) {
	_, mux, fake := newBatchProxyEnv(t)

	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1","dev-agent-2"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d; body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		BatchID string `json:"batchID"`
	}
	rfDecode(t, rec.Body.String(), &created)
	fake.markTaskDone(created.BatchID, "agent-1")

	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+created.BatchID+"?verbose=1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		BatchID   string          `json:"batchID"`
		Total     int             `json:"total"`
		Succeeded int             `json:"succeeded"`
		Failed    int             `json:"failed"`
		Pending   int             `json:"pending"`
		Status    string          `json:"status"`
		Tasks     []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &status)
	if status.BatchID != created.BatchID || status.Total != 2 || status.Succeeded != 1 ||
		status.Failed != 0 || status.Pending != 1 || status.Status != "running" {
		t.Fatalf("聚合字段未保留: %+v", status)
	}
	if len(status.Tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(status.Tasks))
	}
	if status.Tasks[0].DeviceID != "dev-agent-1" || status.Tasks[0].Status != "done" {
		t.Fatalf("tasks[0] 回映/状态异常: %+v", status.Tasks[0])
	}
	if status.Tasks[1].DeviceID != "dev-agent-2" || status.Tasks[1].Status != "pending" {
		t.Fatalf("tasks[1] 回映异常: %+v", status.Tasks[1])
	}
	got := fake.lastCall()
	if got.Path != "/api/v1/tasks/batch/"+created.BatchID || got.RawQuery != "verbose=1" || got.Tenant != rfTenant {
		t.Fatalf("上游状态请求异常: %+v", got)
	}
}

// ============================================================================
// d. 全无效设备：本地 201 全 failed + 上游 404 回落本地
// ============================================================================

func TestBatchExecProxy_AllInvalidFallsBackToLocalStatus(t *testing.T) {
	_, mux, fake := newBatchProxyEnv(t)

	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-retired","dev-unmanaged"],"taskType":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("all-invalid batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		BatchID string          `json:"batchID"`
		Tasks   []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	if !strings.HasPrefix(resp.BatchID, "batch-") {
		t.Fatalf("本地 batchID 形态异常: %q", resp.BatchID)
	}
	if len(resp.Tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(resp.Tasks))
	}
	for _, it := range resp.Tasks {
		if it.Status != "failed" || it.Error == "" || it.TaskID != "" {
			t.Fatalf("全失败项异常: %+v", it)
		}
	}
	if fake.callCount() != 0 {
		t.Fatalf("全无效设备不应调用上游，实际调用 %d 次", fake.callCount())
	}

	// 状态查询：本地已有全失败批次回落记录 → 本地直答 200（不发上游；task-svc 故障时也可查）。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+resp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("local fallback status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		BatchID   string          `json:"batchID"`
		Total     int             `json:"total"`
		Succeeded int             `json:"succeeded"`
		Failed    int             `json:"failed"`
		Status    string          `json:"status"`
		Tasks     []batchTaskItem `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &status)
	if status.BatchID != resp.BatchID || status.Total != 2 || status.Succeeded != 0 ||
		status.Failed != 2 || status.Status != "failed" {
		t.Fatalf("本地回落聚合异常: %+v", status)
	}
	if len(status.Tasks) != 2 || status.Tasks[0].Status != "failed" {
		t.Fatalf("本地回落 tasks 异常: %+v", status.Tasks)
	}
	if fake.callCount() != 0 {
		t.Fatalf("本地已有全失败批次记录应本地直答（不发上游请求），实际调用 %d 次", fake.callCount())
	}

	// 上游 404 且本地无记录：透传上游 404 body。
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/batch-upstream-missing", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "batch not found") {
		t.Fatalf("未知 batch 应透传上游 404: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

// ============================================================================
// e. 上游错误透传 / 不可达 502 / 未配置 503
// ============================================================================

func TestBatchProxy_UpstreamErrorsPassThrough(t *testing.T) {
	_, mux, fake := newBatchProxyEnv(t)

	fake.mu.Lock()
	fake.failStatus = http.StatusInternalServerError
	fake.failBody = `{"error":"task svc boom"}`
	fake.mu.Unlock()
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1"],"command":"echo hi"}`)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "task svc boom") {
		t.Fatalf("上游 500 透传异常: code=%d body=%s", rec.Code, rec.Body.String())
	}

	fake.mu.Lock()
	fake.failStatus = http.StatusBadRequest
	fake.failBody = `{"error":"upstream bad request"}`
	fake.mu.Unlock()
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["dev-agent-1"],"command":"echo hi","strategy":"percentage","percentage":50}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "upstream bad request") {
		t.Fatalf("上游 400 透传异常: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 上游 201 但非 JSON ⇒ 502 明确错误（不假成功）。
	fake.mu.Lock()
	fake.invalidJSON = true
	fake.mu.Unlock()
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-agent-1"],"command":"echo hi"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("上游非 JSON = %d, want 502; body=%s", rec.Code, rec.Body.String())
	}
}

func TestBatchProxy_UpstreamUnavailableAndUnconfigured(t *testing.T) {
	t.Run("unavailable-502", func(t *testing.T) {
		closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := closed.URL
		closed.Close()
		t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
		t.Setenv("TASK_SVC_URL", closedURL)
		s := rfServer(t, 0)
		s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
		seedBatchProxyFixtures(t, s)
		mux := batchProxyMux(s)
		rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
			`{"deviceIDs":["dev-agent-1"],"command":"echo hi"}`)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("上游不可达 = %d, want 502; body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("invalid-url-503", func(t *testing.T) {
		t.Setenv("TASK_SVC_PROXY_ENABLED", "true")
		t.Setenv("TASK_SVC_URL", "http://[::bad")
		s := rfServer(t, 0)
		s.cfg.TaskSvcGRPCAddr = "task-svc:50052"
		seedBatchProxyFixtures(t, s)
		mux := batchProxyMux(s)
		rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
			`{"deviceIDs":["dev-agent-1"],"command":"echo hi"}`)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("TASK_SVC_URL 非法 = %d, want 503; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "task service url not configured") {
			t.Fatalf("503 文案不符: %s", rec.Body.String())
		}
	})
}

// ============================================================================
// f. POST /api/v1/tasks/batch（T-7）代理
// ============================================================================

func TestBatchCreateTasksProxy_RemapsTargetsAndMergesErrors(t *testing.T) {
	_, mux, fake := newBatchProxyEnv(t)
	fake.mu.Lock()
	fake.upstreamErrTargets["agent-2"] = true
	fake.mu.Unlock()

	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch",
		`{"targets":["dev-agent-1","agent-2","dev-retired"],"type":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch create proxy = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Count   int                  `json:"count"`
		Created []string             `json:"created"`
		Errors  []batchCreateFailure `json:"errors"`
	}
	rfDecode(t, rec.Body.String(), &resp)
	call := fake.lastCall()
	var upReq struct {
		Targets []string `json:"targets"`
	}
	if err := json.Unmarshal(call.Body, &upReq); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if strings.Join(upReq.Targets, ",") != "agent-1,agent-2" {
		t.Fatalf("上游 targets = %v, want [agent-1 agent-2]", upReq.Targets)
	}
	if call.Tenant != rfTenant || call.Auth != "" || call.Cookie != "" {
		t.Fatalf("上游身份头异常: %+v", call)
	}
	if resp.Count != 1 || len(resp.Created) != 1 {
		t.Fatalf("count/created 应以 task-svc 返回为准: %+v", resp)
	}
	if len(resp.Errors) != 2 {
		t.Fatalf("errors 应合并本地失败 + 上游失败: %+v", resp.Errors)
	}
	byTarget := map[string]string{}
	for _, e := range resp.Errors {
		byTarget[e.Target] = e.Error
	}
	if byTarget["dev-retired"] == "" {
		t.Fatalf("本地解析失败项未保留原 target: %+v", resp.Errors)
	}
	if byTarget["agent-2"] != "simulated create failure" {
		t.Fatalf("上游 errors target 未回映/保留: %+v", resp.Errors)
	}

	// 全部无效：不发上游，直接 201 {count:0, created:[], errors:[...]}。
	before := fake.callCount()
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch",
		`{"targets":["dev-retired"],"type":"shell","command":"echo hi"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("all-invalid batch create = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var emptyResp struct {
		Count   int                  `json:"count"`
		Created []string             `json:"created"`
		Errors  []batchCreateFailure `json:"errors"`
	}
	rfDecode(t, rec.Body.String(), &emptyResp)
	if emptyResp.Count != 0 || emptyResp.Created == nil || len(emptyResp.Created) != 0 || len(emptyResp.Errors) != 1 {
		t.Fatalf("全失败契约异常: %+v", emptyResp)
	}
	if fake.callCount() != before {
		t.Fatalf("全无效目标不应调用上游")
	}
}

// ============================================================================
// g. canary：创建/状态/推进/traffic-split/metrics + 双前缀 + 权限
// ============================================================================

func TestCanaryProxy_CreateStatusAdvanceEnhance(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)

	// 创建：deviceIDs→agentIDs，响应 phases 回映 dev-*。
	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["dev-agent-1","dev-agent-2"],"taskType":"shell","command":"echo canary","strategy":"percentage","percentage":50}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("canary create = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		CanaryID string `json:"canaryID"`
		Phases   []struct {
			Phase     int      `json:"phase"`
			DeviceIDs []string `json:"deviceIDs"`
			Status    string   `json:"status"`
		} `json:"phases"`
	}
	rfDecode(t, rec.Body.String(), &created)
	if created.CanaryID != "canary-up-1" {
		t.Fatalf("canaryID = %q", created.CanaryID)
	}
	if len(created.Phases) != 2 {
		t.Fatalf("phases = %d, want 2: %+v", len(created.Phases), created.Phases)
	}
	if strings.Join(created.Phases[0].DeviceIDs, ",") != "dev-agent-1" ||
		strings.Join(created.Phases[1].DeviceIDs, ",") != "dev-agent-2" {
		t.Fatalf("phases deviceIDs 未回映为 deviceID: %+v", created.Phases)
	}
	createCall := fake.lastCall()
	var upCreate struct {
		DeviceIDs []string `json:"deviceIDs"`
	}
	if err := json.Unmarshal(createCall.Body, &upCreate); err != nil {
		t.Fatalf("decode upstream canary body: %v", err)
	}
	if strings.Join(upCreate.DeviceIDs, ",") != "agent-1,agent-2" {
		t.Fatalf("上游 canary deviceIDs = %v, want [agent-1 agent-2]", upCreate.DeviceIDs)
	}
	if createCall.Tenant != rfTenant || createCall.Auth != "" || createCall.Cookie != "" {
		t.Fatalf("上游 canary 身份头异常: %+v", createCall)
	}

	// 无效设备 → 400 且不调用上游。
	before := fake.callCount()
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary",
		`{"deviceIDs":["dev-agent-1","dev-retired"],"taskType":"shell","command":"echo canary","strategy":"percentage","percentage":50}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid device canary = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	var badResp struct {
		Error string `json:"error"`
	}
	rfDecode(t, rec.Body.String(), &badResp)
	if !strings.Contains(badResp.Error, "dev-retired") || !strings.Contains(badResp.Error, "device retired") {
		t.Fatalf("400 文案应指明设备与原因: %q", badResp.Error)
	}
	if fake.callCount() != before {
		t.Fatalf("无效设备 canary 不应调用上游")
	}

	// 状态：phases[].deviceIDs[] 与 phases[].tasks[].deviceID 均回映 deviceID。
	canaryID := created.CanaryID
	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/canary/"+canaryID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("canary status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		CanaryID string `json:"canaryID"`
		Phases   []struct {
			Phase     int      `json:"phase"`
			DeviceIDs []string `json:"deviceIDs"`
			Tasks     []struct {
				DeviceID string `json:"deviceID"`
				TaskID   string `json:"taskID"`
				Status   string `json:"status"`
			} `json:"tasks"`
		} `json:"phases"`
	}
	rfDecode(t, rec.Body.String(), &status)
	if status.CanaryID != canaryID || len(status.Phases) != 2 {
		t.Fatalf("canary status 形态异常: %+v", status)
	}
	if strings.Join(status.Phases[0].DeviceIDs, ",") != "dev-agent-1" ||
		strings.Join(status.Phases[1].DeviceIDs, ",") != "dev-agent-2" {
		t.Fatalf("状态 deviceIDs 未回映: %+v", status.Phases)
	}
	if len(status.Phases[0].Tasks) != 1 || status.Phases[0].Tasks[0].DeviceID != "dev-agent-1" ||
		status.Phases[0].Tasks[0].TaskID != "tk-canary-agent-1" {
		t.Fatalf("状态 tasks 未回映: %+v", status.Phases[0].Tasks)
	}

	// advance：转发并透传。
	rec = rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary/"+canaryID+"/advance", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("canary advance = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var adv struct {
		CanaryID string `json:"canaryID"`
		Phase    int    `json:"phase"`
		Status   string `json:"status"`
	}
	rfDecode(t, rec.Body.String(), &adv)
	if adv.CanaryID != canaryID || adv.Phase != 2 || adv.Status != "running" {
		t.Fatalf("advance 透传异常: %+v", adv)
	}
	advCall := fake.lastCall()
	if advCall.Method != http.MethodPost || advCall.Path != "/api/v1/tasks/canary/"+canaryID+"/advance" || advCall.Tenant != rfTenant {
		t.Fatalf("advance 上游请求异常: %+v", advCall)
	}

	// traffic-split / metrics：两种前缀、GET/POST、查询串与租户头。
	cases := []struct {
		method string
		path   string
		body   string
		want   int
	}{
		{http.MethodPost, "/api/v1/tasks/canary/" + canaryID + "/traffic-split", `{"percentage":30}`, http.StatusOK},
		{http.MethodGet, "/api/v1/tasks/canary/" + canaryID + "/traffic-split?x=1", "", http.StatusOK},
		{http.MethodPost, "/api/v1/canary/" + canaryID + "/traffic-split", `{"percentage":40}`, http.StatusOK},
		{http.MethodGet, "/api/v1/canary/" + canaryID + "/traffic-split", "", http.StatusOK},
		{http.MethodGet, "/api/v1/tasks/canary/" + canaryID + "/metrics", "", http.StatusOK},
		{http.MethodGet, "/api/v1/canary/" + canaryID + "/metrics", "", http.StatusOK},
	}
	for _, c := range cases {
		rec := rfDo(t, mux, c.method, c.path, c.body)
		if rec.Code != c.want {
			t.Fatalf("%s %s = %d, want %d; body=%s", c.method, c.path, rec.Code, c.want, rec.Body.String())
		}
		call := fake.lastCall()
		wantPath := c.path
		if i := strings.Index(wantPath, "?"); i >= 0 {
			wantPath = wantPath[:i]
		}
		if call.Method != c.method || call.Path != wantPath || call.Tenant != rfTenant {
			t.Fatalf("%s %s 上游转发异常: %+v", c.method, c.path, call)
		}
		if strings.Contains(c.path, "?x=1") && call.RawQuery != "x=1" {
			t.Fatalf("查询串未透传: %q", call.RawQuery)
		}
	}

	// 方法不合法的 enhance（POST metrics 别名前缀）→ 405 且不调用上游。
	// 注：/api/v1/tasks/canary/{id}/metrics 只注册了 GET，POST 未命中该模式，会与本地版一样
	// 落到 /api/v1/tasks/ 子树并返回 404（行为一致）。
	before = fake.callCount()
	if rec := rfDo(t, mux, http.MethodPost, "/api/v1/canary/"+canaryID+"/metrics", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST metrics alias = %d, want 405; body=%s", rec.Code, rec.Body.String())
	}
	if rec := rfDo(t, mux, http.MethodDelete, "/api/v1/canary/"+canaryID+"/traffic-split", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE traffic-split alias = %d, want 405; body=%s", rec.Code, rec.Body.String())
	}
	if rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/canary/"+canaryID+"/metrics", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("POST metrics tasks-prefix = %d, want 404（与本地路由表一致）; body=%s", rec.Code, rec.Body.String())
	}
	if fake.callCount() != before {
		t.Fatalf("非法方法请求不应调用上游")
	}
	// POST traffic-split 成功补审计（与本地同口径 percentage=<n>）。
	splitAudits := s.store.QueryAudits(context.Background(), rfTenant, "canary_traffic_split", time.Time{}, time.Time{}, 0)
	if len(splitAudits) != 2 {
		t.Fatalf("canary_traffic_split 审计条数 = %d, want 2", len(splitAudits))
	}
	details := map[string]bool{}
	for _, a := range splitAudits {
		if a.Target != canaryID {
			t.Fatalf("canary_traffic_split target = %q, want %q", a.Target, canaryID)
		}
		details[a.Detail] = true
	}
	if !details["percentage=30"] || !details["percentage=40"] {
		t.Fatalf("canary_traffic_split 审计 Detail 异常: %+v", splitAudits)
	}
}

// TestMergeBatchExecItems_FallbackMappingAndAnomaly 覆盖上游项数/顺序异常时的回映退化路径。
func TestMergeBatchExecItems_FallbackMappingAndAnomaly(t *testing.T) {
	original := []string{"dev-agent-1", "dev-retired", "dev-agent-2"}
	resolved := []resolvedBatchTarget{
		{Original: "dev-agent-1", AgentID: "agent-1"},
		{Original: "dev-retired", Err: "device retired"},
		{Original: "dev-agent-2", AgentID: "agent-2"},
	}
	lookup := func(agentID string) string {
		switch agentID {
		case "agent-1":
			return "dev-agent-1"
		case "agent-2":
			return "dev-agent-2"
		}
		return agentID
	}
	// 顺序异常（项数相等但 deviceID 顺序反过来）⇒ 按 agentID 回映，不按位置错配。
	items, err := mergeBatchExecItems(original, resolved, []upstreamBatchItem{
		{DeviceID: "agent-2", TaskID: "tk-2", Status: "pending"},
		{DeviceID: "agent-1", TaskID: "tk-1", Status: "pending"},
	}, lookup)
	if err != nil {
		t.Fatalf("顺序异常回映失败: %v", err)
	}
	if items[0].DeviceID != "dev-agent-1" || items[0].TaskID != "tk-1" ||
		items[2].DeviceID != "dev-agent-2" || items[2].TaskID != "tk-2" ||
		items[1].Status != "failed" {
		t.Fatalf("顺序异常回映结果异常: %+v", items)
	}
	// 上游直接回显 deviceID（字段异常）⇒ 退化为设备反查映射。
	items, err = mergeBatchExecItems(original[:1], []resolvedBatchTarget{resolved[0]}, []upstreamBatchItem{
		{DeviceID: "dev-agent-1", TaskID: "tk-1", Status: "pending"},
	}, lookup)
	if err != nil || items[0].TaskID != "tk-1" || items[0].DeviceID != "dev-agent-1" {
		t.Fatalf("deviceID 形态异常回映失败: items=%+v err=%v", items, err)
	}
	// 无法一一对应（多余项）⇒ 明确 error（调用方 502），不静默丢项。
	if _, err := mergeBatchExecItems(original[:1], []resolvedBatchTarget{resolved[0]}, []upstreamBatchItem{
		{DeviceID: "agent-1", TaskID: "tk-1", Status: "pending"},
		{DeviceID: "agent-extra", TaskID: "tk-x", Status: "pending"},
	}, lookup); err == nil {
		t.Fatal("多余上游项应返回 error")
	}
	// 缺项 ⇒ error。
	if _, err := mergeBatchExecItems(original[:1], []resolvedBatchTarget{resolved[0]}, nil, lookup); err == nil {
		t.Fatal("缺上游项应返回 error")
	}
}

func TestBatchProxy_ReadOnlyIdentityGets403ForWriteEndpoints(t *testing.T) {
	s, mux, fake := newBatchProxyEnv(t)
	s.cfg.Demo = false
	s.cfg.TrustGatewayHeaders = true
	viewer := map[string]string{"X-User-Roles": "viewer", "X-User-Id": "u-viewer"}

	writeCases := []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["dev-agent-1"],"command":"echo hi"}`},
		{http.MethodPost, "/api/v1/tasks/batch", `{"targets":["dev-agent-1"],"command":"echo hi"}`},
		{http.MethodPost, "/api/v1/tasks/canary", `{"deviceIDs":["dev-agent-1"],"command":"echo hi","strategy":"percentage","percentage":50}`},
		{http.MethodPost, "/api/v1/tasks/canary/c-1/advance", ""},
		{http.MethodPost, "/api/v1/tasks/canary/c-1/traffic-split", `{"percentage":30}`},
		{http.MethodGet, "/api/v1/tasks/canary/c-1/traffic-split", ""},
		{http.MethodGet, "/api/v1/canary/c-1/traffic-split", ""},
	}
	for _, c := range writeCases {
		rec := rfDoWithHeaders(t, mux, c.method, c.path, c.body, viewer)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403; body=%s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if fake.callCount() != 0 {
		t.Fatalf("403 请求不得触达上游，实际 %d 次", fake.callCount())
	}
	// 只读权限可读 metrics（task:read）。
	rec := rfDoWithHeaders(t, mux, http.MethodGet, "/api/v1/canary/c-1/metrics", "", viewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer GET metrics = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

// ============================================================================
// 校验前置：非法输入不发上游
// ============================================================================

func TestBatchProxy_ValidationBeforeUpstream(t *testing.T) {
	_, mux, fake := newBatchProxyEnv(t)
	cases := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":[],"command":"echo hi"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/tasks/batch-exec", `{"deviceIDs":["dev-agent-1"],"command":"echo hi | sh"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/tasks/canary", `{"deviceIDs":["dev-agent-1"],"command":"echo hi","strategy":"bogus"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/tasks/batch", `{"targets":[],"command":"echo hi"}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/tasks/batch", `{"targets":["dev-agent-1"],"command":"echo hi","type":"shell;rm"}`, http.StatusCreated},
	}
	for _, c := range cases {
		rec := rfDo(t, mux, c.method, c.path, c.body)
		if rec.Code != c.want {
			t.Fatalf("%s %s = %d, want %d; body=%s", c.method, c.path, rec.Code, c.want, rec.Body.String())
		}
	}
	// 第 5 个用例 type 非 shell ⇒ validateCommand 不生效（与本地一致，交给上游/任务类型语义）；
	// 前 4 个非法输入均不得触达上游。
	if got := len(fake.callsByMethodPath(http.MethodPost, "/api/v1/tasks/batch-exec")); got != 0 {
		t.Fatalf("非法 batch-exec 不应调用上游: %d", got)
	}
	if got := len(fake.callsByMethodPath(http.MethodPost, "/api/v1/tasks/canary")); got != 0 {
		t.Fatalf("非法 canary 不应调用上游: %d", got)
	}
}
