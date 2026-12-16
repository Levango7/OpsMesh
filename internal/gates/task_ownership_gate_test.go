package gates

// task_ownership_gate_test.go — 任务归属门禁（TD-60 #4 方案 A 收口项）。
//
// 为什么需要它：控制面的 scheduleLoop / reclaimLoop 是**第二个调度引擎**。
// 任务归属移交 task-svc（TASK_SVC_OWNS_NEW_TASKS=true）后，若这两条 loop 仍无条件
// 启动，两侧会各自派生定时实例、各自复位失联任务——双写没有编译错误、没有单测红灯，
// 只在生产表现为重复任务与状态抖动。这个门禁把「两条 loop 必须被归属开关门控」
// 变成构建期红。
//
// 判据：
//  1. 两条 loop 在启动文件里各只出现一次（防止有人另起一处无条件启动）；
//  2. 两处启动都位于 `if !s.taskOwnsNewTasks() {` 的块内。
//
// 与 authz_wiring_gate_test.go 同一种做法：扫描源码而不是跑行为——行为测试
// （internal/controlplane/task_ownership_test.go）只能证明开关函数对，证不了接线对。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const taskLoopStartsFile = "server_lifecycle.go"

func TestTaskSchedulingLoopsAreGatedByOwnership(t *testing.T) {
	path := filepath.Join("..", "..", "internal", "controlplane", taskLoopStartsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败（扫描面失效或文件被移动）: %v", taskLoopStartsFile, err)
	}
	src := string(raw)

	starts := []string{"go s.reclaimLoop(ctx)", "go s.scheduleLoop(ctx)"}
	for _, s := range starts {
		if n := strings.Count(src, s); n != 1 {
			t.Fatalf("%s 出现 %d 次，want 1（新增启动点必须同样受归属门控）", s, n)
		}
	}

	guard := "if !s.taskOwnsNewTasks() {"
	gi := strings.Index(src, guard)
	if gi < 0 {
		t.Fatalf("缺少归属门控 %q：任务移交 task-svc 后控制面仍在本地调度", guard)
	}
	block, ok := bracedBlock(src[gi:])
	if !ok {
		t.Fatalf("%q 的大括号不配对", guard)
	}
	for _, s := range starts {
		if !strings.Contains(block, s) {
			t.Fatalf("%s 不在 %q 块内——归属移交后两条调度 loop 会双跑", s, guard)
		}
	}
}

// bracedBlock 返回从第一个 '{' 起、到配对 '}' 为止的子串（含括号）。
func bracedBlock(s string) (string, bool) {
	open := strings.Index(s, "{")
	if open < 0 {
		return "", false
	}
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[open : i+1], true
			}
		}
	}
	return "", false
}
