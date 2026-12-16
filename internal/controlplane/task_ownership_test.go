// task_ownership_test.go — 任务归属移交后控制面停本地调度 loop 的裁决单元测试。
//
// 判据：TD-60 #4 方案 A（docs/adr/2026-12-16-task-svc-event-authority.md）。
// 行为面：taskOwnsNewTasks() 只在路由裁决器存在且开关为字面量 "true" 时成立；
// 结构面（「loop 确实被它门控」）由 internal/gates 的源码门禁守卫。
package controlplane

import (
	"testing"

	"github.com/Levango7/OpsMesh/internal/controlplane/cutover"
)

func TestTaskOwnsNewTasksGate(t *testing.T) {
	s := &Server{}
	if s.taskOwnsNewTasks() {
		t.Fatal("无 cutoverRouter 时应为 false（默认本地调度）")
	}

	s.cutoverRouter = cutover.NewRouter(nil)

	t.Setenv("TASK_SVC_OWNS_NEW_TASKS", "false")
	if s.taskOwnsNewTasks() {
		t.Fatal("开关为 false 时应为 false")
	}

	t.Setenv("TASK_SVC_OWNS_NEW_TASKS", "true")
	if !s.taskOwnsNewTasks() {
		t.Fatal("开关为 true 时应为 true（本地循环必须让位给 task-svc scheduler）")
	}

	// 只认字面量 true：与 cutover.Router 其它域开关同一约定，避免 "1"/"yes" 这类漂移写法。
	t.Setenv("TASK_SVC_OWNS_NEW_TASKS", "1")
	if s.taskOwnsNewTasks() {
		t.Fatal(`"1" 不应被视为开启`)
	}
}
