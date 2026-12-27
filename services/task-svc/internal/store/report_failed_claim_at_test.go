package store

import (
	"database/sql/driver"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/Levango7/OpsMesh/services/task-svc/internal/models"
)

// TestReportResultFailureResetsClaimedAtToNull 防回归（2026-12-27 出厂 compose 改 sql 后
// 由 e2e-real 真栈抓出的一枚真缺陷）：
//
// 任务失败且还有重试预算时，reportResult 把任务重置回 pending 并把 ClaimedAt 清成
// time.Time{}；但 UPDATE 直接把零值 time.Time 传给 MySQL ⇒ driver 序列化成
// '0000-00-00'，MySQL 8 严格模式报 Error 1292 (22007) Incorrect datetime value，
// 导致 agent 上报结果失败、任务卡在 running（memory store 下永远不会暴露）。
// 修法是写库前经 nullTime() 转 NULL（同文件 CreateTask/SaveResult 的既有做法）。
//
// 本用例用 sqlmock 钉住 UPDATE 的 claimed_at 实参必须为 nil；不依赖真库 DSN，本地默认跑。
func TestReportResultFailureResetsClaimedAtToNull(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	s := &MySQLStore{db: db}

	now := time.Now()
	mock.ExpectBegin()
	cols := []string{
		"task_id", "agent_id", "tenant_id", "type", "command", "content", "path", "status",
		"claimed_by", "claimed_at", "claim_epoch", "created_at", "retry_count", "max_retries",
		"dead_letter", "timeout", "retry_delay", "schedule", "parent_id", "depends_on",
		"approval_required", "approved_by", "approved_at", "batch_id", "version",
	}
	mock.ExpectQuery(regexp.QuoteMeta("SELECT task_id, agent_id, tenant_id, type, command, content, path, status, claimed_by, claimed_at, claim_epoch, created_at, retry_count, max_retries, dead_letter, timeout, retry_delay, schedule, parent_id, depends_on, approval_required, approved_by, approved_at, batch_id, version FROM tasks WHERE task_id = ? FOR UPDATE")).
		WithArgs("t-fail").
		WillReturnRows(sqlmock.NewRows(cols).AddRow(
			"t-fail", "a1", "t1", "shell", "false", nil, nil, "running",
			"a1", now, int64(1), now, 0, 3,
			0, 0, 0, "", "", []byte("[]"),
			0, nil, nil, nil, int64(1),
		))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(1) FROM task_results WHERE task_id = ? AND claim_epoch = ? AND exit_code != 0")).
		WithArgs("t-fail", int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"c"}).AddRow(0))

	insertArgs := make([]driver.Value, 15)
	for i := range insertArgs {
		insertArgs[i] = sqlmock.AnyArg()
	}
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_results")).
		WithArgs(insertArgs...).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// 关键判据：claimed_at 必须是 NULL（nil），不是零值 time.Time。
	mock.ExpectExec(regexp.QuoteMeta("UPDATE tasks SET status = ?, retry_count = ?, dead_letter = ?, claimed_by = ?, claimed_at = ?, version = version + 1 WHERE task_id = ?")).
		WithArgs(models.TaskStatusPending, 1, false, "", nil, "t-fail").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res := &models.TaskResult{TaskID: "t-fail", AgentID: "a1", ExitCode: 1, ClaimEpoch: 1}
	if err := s.ReportResult(res); err != nil {
		t.Fatalf("ReportResult(failed, retry budget left): %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL expectations not met（claimed_at 参数不是 NULL？）: %v", err)
	}
}
