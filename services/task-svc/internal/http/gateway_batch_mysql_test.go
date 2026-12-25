// gateway_batch_mysql_test.go — HTTP batch 持久化真库回归（D-1 前置）。
//
// 门控：OPSMESH_TEST_MYSQL_DSN 缺失时 t.Skip。测试在独立临时库中建表——避免与
// services/task-svc/internal/store 的 DSN 门控用例（会 DROP tasks/task_results）
// 在 go test 并行调度不同包时互相干扰——结束时 DROP DATABASE。
//
// 判据：同一 DSN 上 NewMySQLStore → Gateway → POST batch-exec（多设备）→ 关闭
// store 重新 NewMySQLStore（模拟重启）→ GET batch/{id} 仍 200 且字段与创建时
// 一致；随后把一个任务经 service 置为 done，GET 的状态与统计实时反映变化。
package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	taskv1 "github.com/Levango7/OpsMesh/services/task-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/service"
	"github.com/Levango7/OpsMesh/services/task-svc/internal/store"
)

type httpBatchStatusResp struct {
	BatchID   string    `json:"batchID"`
	TaskType  string    `json:"taskType"`
	Command   string    `json:"command"`
	CreatedAt time.Time `json:"createdAt"`
	CreatedBy string    `json:"createdBy"`
	Total     int       `json:"total"`
	Succeeded int       `json:"succeeded"`
	Failed    int       `json:"failed"`
	Pending   int       `json:"pending"`
	Status    string    `json:"status"`
	Tasks     []struct {
		DeviceID string `json:"deviceID"`
		TaskID   string `json:"taskID"`
		Status   string `json:"status"`
		Error    string `json:"error"`
	} `json:"tasks"`
}

// createTempBatchTestDB 在 DSN 所在 MySQL 上建唯一临时库并返回指向它的 DSN；
// t.Cleanup 负责 DROP DATABASE（需要建/删临时库权限，与既有真库用例的 root DSN 约定一致）。
func createTempBatchTestDB(t *testing.T, baseDSN string) string {
	t.Helper()
	cfg, err := mysql.ParseDSN(baseDSN)
	if err != nil {
		t.Fatalf("解析 OPSMESH_TEST_MYSQL_DSN 失败: %v", err)
	}
	if cfg.DBName == "" {
		t.Fatal("OPSMESH_TEST_MYSQL_DSN 必须包含数据库名（临时库用例需要）")
	}
	admin, err := sql.Open("mysql", baseDSN)
	if err != nil {
		t.Fatalf("打开测试 MySQL 失败: %v", err)
	}
	if err := admin.Ping(); err != nil {
		_ = admin.Close()
		t.Fatalf("连接测试 MySQL 失败: %v", err)
	}
	dbName := fmt.Sprintf("opsmesh_http_batch_%d", time.Now().UTC().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE `" + dbName + "` CHARACTER SET utf8mb4"); err != nil {
		_ = admin.Close()
		t.Fatalf("CREATE DATABASE %s 失败（需要建/删临时库权限，请用 root DSN）: %v", dbName, err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + dbName + "`"); err != nil {
			t.Logf("DROP DATABASE %s 失败（不影响判据）: %v", dbName, err)
		}
		_ = admin.Close()
	})
	cfg.DBName = dbName
	return cfg.FormatDSN()
}

func TestBatchExecPersistsAcrossRestartMySQL(t *testing.T) {
	baseDSN, ok := os.LookupEnv("OPSMESH_TEST_MYSQL_DSN")
	if !ok {
		t.Skip("skipping MySQL integration test: missing OPSMESH_TEST_MYSQL_DSN env; set it to a real MySQL DSN to run")
	}
	dsn := createTempBatchTestDB(t, baseDSN)

	uniq := fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	tenant := "itest-d1-" + uniq
	dev1 := "d1-dev-1-" + uniq
	dev2 := "d1-dev-2-" + uniq
	command := "echo d1-batch-" + uniq
	const taskType = "shell"

	st1, err := store.NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore #1: %v", err)
	}
	t.Cleanup(func() { _ = st1.Close() })
	svc1 := service.NewService(st1, st1, st1, st1)
	g1 := NewGateway(svc1, "")
	mux1 := http.NewServeMux()
	g1.RegisterRoutes(mux1)

	body, err := json.Marshal(map[string]any{
		"deviceIDs": []string{dev1, dev2},
		"taskType":  taskType,
		"command":   command,
		"timeout":   30,
	})
	if err != nil {
		t.Fatalf("marshal 请求体: %v", err)
	}
	rec := td60Do(t, mux1, tenant, http.MethodPost, "/api/v1/tasks/batch-exec", string(body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("batch-exec create: got %d, want 201; body=%s", rec.Code, rec.Body.String())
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
		t.Fatalf("解析 batch-exec 响应: %v; body=%s", err, rec.Body.String())
	}
	if createResp.BatchID == "" || len(createResp.Tasks) != 2 {
		t.Fatalf("batch-exec 响应不符: %+v", createResp)
	}
	for i, wantDev := range []string{dev1, dev2} {
		if createResp.Tasks[i].DeviceID != wantDev || createResp.Tasks[i].TaskID == "" {
			t.Fatalf("tasks[%d] = %+v, want device=%s 且 taskID 非空", i, createResp.Tasks[i], wantDev)
		}
	}

	// 重启前快照（用于与重启后逐字段比对）。
	rec = td60Do(t, mux1, tenant, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("重启前 GET: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var before httpBatchStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &before); err != nil {
		t.Fatalf("解析重启前 GET: %v", err)
	}

	// 模拟重启：关闭 store #1，重新 NewMySQLStore（内存全空，只能靠库读回）。
	if err := st1.Close(); err != nil {
		t.Fatalf("关闭 store #1: %v", err)
	}
	st2, err := store.NewMySQLStore(dsn)
	if err != nil {
		t.Fatalf("NewMySQLStore #2: %v", err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	svc2 := service.NewService(st2, st2, st2, st2)
	g2 := NewGateway(svc2, "")
	mux2 := http.NewServeMux()
	g2.RegisterRoutes(mux2)

	rec = td60Do(t, mux2, tenant, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("重启后 GET: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var after httpBatchStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil {
		t.Fatalf("解析重启后 GET: %v", err)
	}
	if after.BatchID != createResp.BatchID || after.BatchID != before.BatchID {
		t.Fatalf("batchID 漂移: create=%s before=%s after=%s", createResp.BatchID, before.BatchID, after.BatchID)
	}
	if after.TaskType != taskType || after.TaskType != before.TaskType {
		t.Fatalf("taskType = %q, want %q（before=%q）", after.TaskType, taskType, before.TaskType)
	}
	if after.Command != command || after.Command != before.Command {
		t.Fatalf("command = %q, want %q（before=%q）", after.Command, command, before.Command)
	}
	if after.CreatedBy != before.CreatedBy {
		t.Fatalf("createdBy 重启后变化: before=%q after=%q", before.CreatedBy, after.CreatedBy)
	}
	if !after.CreatedAt.Equal(before.CreatedAt) {
		t.Fatalf("createdAt 重启后变化: before=%v after=%v", before.CreatedAt, after.CreatedAt)
	}
	if after.Total != 2 || after.Succeeded != 0 || after.Failed != 0 || after.Pending != 2 || after.Status != "running" {
		t.Fatalf("重启后统计不符: %+v", after)
	}
	if len(after.Tasks) != len(before.Tasks) || len(after.Tasks) != 2 {
		t.Fatalf("重启后 tasks 数量不符: before=%d after=%d", len(before.Tasks), len(after.Tasks))
	}
	for i := range after.Tasks {
		if after.Tasks[i].DeviceID != before.Tasks[i].DeviceID ||
			after.Tasks[i].TaskID != before.Tasks[i].TaskID ||
			after.Tasks[i].TaskID != createResp.Tasks[i].TaskID {
			t.Fatalf("tasks[%d] 重启后不一致: before=%+v after=%+v create=%+v",
				i, before.Tasks[i], after.Tasks[i], createResp.Tasks[i])
		}
	}

	// 把一个任务经 service 置为 done：claim + report exit 0。
	claimed, err := svc2.ClaimTask(context.Background(), &taskv1.ClaimTaskRequest{AgentId: dev1})
	if err != nil {
		t.Fatalf("ClaimTask(%s): %v", dev1, err)
	}
	if claimed.GetTaskId() != createResp.Tasks[0].TaskID {
		t.Fatalf("claim 到的任务不是批次首个任务: got %s, want %s", claimed.GetTaskId(), createResp.Tasks[0].TaskID)
	}
	if _, err := svc2.ReportResult(context.Background(), &taskv1.ReportResultRequest{
		Result: &taskv1.TaskResult{
			TaskId:     claimed.GetTaskId(),
			AgentId:    dev1,
			ExitCode:   0,
			ClaimEpoch: claimed.GetClaimEpoch(),
		},
	}); err != nil {
		t.Fatalf("ReportResult: %v", err)
	}

	rec = td60Do(t, mux2, tenant, http.MethodGet, "/api/v1/tasks/batch/"+createResp.BatchID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("更新后 GET: got %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var updated httpBatchStatusResp
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("解析更新后 GET: %v", err)
	}
	if updated.Total != 2 || updated.Succeeded != 1 || updated.Failed != 0 || updated.Pending != 1 || updated.Status != "running" {
		t.Fatalf("更新后统计不符: %+v", updated)
	}
	if len(updated.Tasks) != 2 || updated.Tasks[0].Status != "done" || updated.Tasks[1].Status != "pending" {
		t.Fatalf("更新后任务状态未刷新: %+v", updated.Tasks)
	}
}
