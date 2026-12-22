// td60_task_batch_status_test.go — TD-60 T-4：batch 聚合状态词表一致性钉。
//
// 词表来源：docs/td60-consistency-2026-11-17.md T-4（controlplane 侧
// completed/partial/failed/running 为对外契约基准）。task-svc 侧同语义映射见
// services/task-svc/internal/http/gateway_batch.go 的 batchOverallStatus（其文件头
// 注释引用本函数）；两侧测试各自钉同一词表，任一侧漂移即红。
//
// 前端依据：BatchView.vue 的 status-badge 只为 pending/running/completed/failed 提供样式；
// task-svc 旧词表 succeeded/partial 缺失会让统计位退化成无样式裸文本。
package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// TestBatchAggregateStatus_Vocabulary 词表矩阵：
//
//	全成功 ⇒ completed；混合 ⇒ partial；全失败 ⇒ failed；仍有未终态（含空批次）⇒ running。
func TestBatchAggregateStatus_Vocabulary(t *testing.T) {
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
		{"single-failed", 1, 0, 1, "failed"},
		{"single-succeeded", 1, 1, 0, "completed"},
	}
	for _, tc := range cases {
		if got := batchAggregateStatus(tc.total, tc.succ, tc.failed); got != tc.want {
			t.Errorf("%s: batchAggregateStatus(%d,%d,%d) = %q, want %q",
				tc.name, tc.total, tc.succ, tc.failed, got, tc.want)
		}
	}
}

// TestBatchStatus_ResponseUsesControlplaneVocabulary handler 级锚点：
// 批内唯一任务 done（claim → 上报成功）后，GET /api/v1/tasks/batch/{id} 的
// status 字段必须是 completed（绝不允许回退成 succeeded/pending 词表）。
func TestBatchStatus_ResponseUsesControlplaneVocabulary(t *testing.T) {
	s := rfServer(t, 1)
	mux := rfMux(s)

	rec := rfDo(t, mux, http.MethodPost, "/api/v1/tasks/batch-exec",
		`{"deviceIDs":["dev-rf-0"],"taskType":"shell","command":"echo t4"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		BatchID string `json:"batchID"`
		Tasks   []struct {
			TaskID string `json:"taskID"`
		} `json:"tasks"`
	}
	rfDecode(t, rec.Body.String(), &created)
	if created.BatchID == "" || len(created.Tasks) != 1 {
		t.Fatalf("batch create 异常: %+v", created)
	}

	// 推进任务到 done（本地 store 状态机：pending → claimed → done）。
	// SubmitResult 必须携带领取时的 ClaimEpoch（防双跑所有权令牌），否则被
	// 状态机以「越权上报」拒绝（日志可见 reportEpoch=0 vs taskEpoch=1）。
	tk := s.store.ClaimTask(context.Background(), "dev-rf-0")
	if tk == nil {
		t.Fatalf("ClaimTask 失败")
	}
	s.store.SubmitResult(context.Background(), &proto.TaskResult{
		TaskID:     created.Tasks[0].TaskID,
		AgentID:    "dev-rf-0",
		ExitCode:   0,
		ClaimEpoch: tk.ClaimEpoch,
	})

	rec = rfDo(t, mux, http.MethodGet, "/api/v1/tasks/batch/"+created.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("batch status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		Status    string `json:"status"`
		Succeeded int    `json:"succeeded"`
		Failed    int    `json:"failed"`
		Total     int    `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode: %v; body=%s", err, rec.Body.String())
	}
	if status.Status != "completed" {
		t.Fatalf("status = %q, want completed（T-4 词表：全成功=completed）; body=%s",
			status.Status, rec.Body.String())
	}
	if status.Succeeded != 1 || status.Failed != 0 || status.Total != 1 {
		t.Fatalf("计数异常: %+v", status)
	}
}
