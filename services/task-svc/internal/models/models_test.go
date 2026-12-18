// models_test.go 钉住 task-svc 与 controlplane 的任务状态词表契约（TD-60 T-6）。
//
// controlplane 侧白名单见 internal/controlplane/server_tasks.go handleCreateTask
// 的 statusMachine switch（"pending",…,"dead_letter" 共 10 值）。
// 两侧词表漂移会导致：controlplane 接受的 statusMachine 在 task-svc 无常量可引、
// 前端按词表渲染 badge 出现未知状态。本测试以镜像清单逐字对齐；任何一侧增删
// 状态词都必须同步改这里与对侧白名单。
package models

import "testing"

// controlplaneTaskStatusVocabulary 是 controlplane server_tasks.go statusMachine
// 白名单的镜像（2026-12-17 复核），增删须与对侧同步。
var controlplaneTaskStatusVocabulary = []string{
	"pending",
	"claimed",
	"running",
	"done",
	"failed",
	"cancelled",
	"blocked",
	"pending_approval",
	"rejected",
	"dead_letter",
}

// taskStatusConstants 把 task-svc 常量值与词表值逐一配对：
// 缺常量即编译失败；值漂移由本测试判红。
var taskStatusConstants = []struct{ name, value string }{
	{"pending", TaskStatusPending},
	{"claimed", TaskStatusClaimed},
	{"running", TaskStatusRunning},
	{"done", TaskStatusDone},
	{"failed", TaskStatusFailed},
	{"cancelled", TaskStatusCancelled},
	{"blocked", TaskStatusBlocked},
	{"pending_approval", TaskStatusPendingApproval},
	{"rejected", TaskStatusRejected},
	{"dead_letter", TaskStatusDeadLetter},
}

func TestTaskStatusVocabularyMatchesControlplane(t *testing.T) {
	if len(taskStatusConstants) != len(controlplaneTaskStatusVocabulary) {
		t.Fatalf("词表长度漂移: task-svc %d 值 vs controlplane %d 值", len(taskStatusConstants), len(controlplaneTaskStatusVocabulary))
	}
	for i, c := range taskStatusConstants {
		want := controlplaneTaskStatusVocabulary[i]
		if c.name != want {
			t.Errorf("词表顺序/成员漂移: index %d task-svc=%q controlplane=%q", i, c.name, want)
			continue
		}
		if c.value != want {
			t.Errorf("常量值漂移: %s = %q, want %q", c.name, c.value, want)
		}
	}
}
