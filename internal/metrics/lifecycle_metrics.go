// lifecycle_metrics.go — 控制面生命周期事件可观测性（选主/回收/派生/死信）。
//
// 背景（2026-11-23 审计「指标名清单缺口」）：leader/lease/reclaim/deadletter/schedule
// 相关指标全无——选主失败、任务卡死被回收、死信堆积、定时派生停摆在监控面上不可见。
// leader 状态与循环门控已由 leader_metrics.go 覆盖，本文件补齐四条**事件型**序列：
//   - opsmesh_leader_lease_failures_total：续租失败（store.RenewLeadership 返回 false）
//     或选主结论不可确认（electorClient RPC 失败）的累计次数；
//   - opsmesh_task_reclaimed_total：超期 running 任务被复位 pending 的累计数；
//   - opsmesh_schedule_derived_total：定时模板任务派生 pending 实例的累计数；
//   - opsmesh_task_deadletter_size：死信任务数（gauge，由 DLQ 列表请求采样刷新）。
//
// 命名与既有 opsmesh_ 前缀惯例一致；counter 单调递增配 rate() 告警，gauge 直接阈值告警。
package metrics

import "fmt"

// IncLeaderLeaseFailure 记录一次续租/选主结论失败。
// 触发点：leaderLeaseLoop 的 RenewLeadership 返回 false（租约被抢/过期），
// 以及 haCurrentInstance 的 electorClient RPC 失败（选主结论不可确认）。
// 告警建议：rate() > 0 持续即多副本竞争或存储层异常，与 opsmesh_leader_status 交叉定位。
func (m *M) IncLeaderLeaseFailure() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaderLeaseFailures++
}

// AddTaskReclaimed 累加本轮租约回收（超期 running 复位 pending）的任务数。
// 只在本轮实际回收数 > 0 时由 reclaimLoop 调用；0 不产生额外写入。
func (m *M) AddTaskReclaimed(n int) {
	if n <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.taskReclaimed += uint64(n)
}

// AddScheduleDerived 累加本轮定时派生的 pending 实例数。
// 告警建议：leader_status=1 而 rate 长期为 0 ⇒ 定时派生停摆（模板到点却不再派生）。
func (m *M) AddScheduleDerived(n int) {
	if n <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scheduleDerived += uint64(n)
}

// SetDeadLetterSize 设置死信任务数快照。
// 控制面本地路径下死信翻转发生在 store 内部（SQL 批量 UPDATE），无法零成本计数，
// 故由 DLQ 列表请求（GET /api/v1/tasks/dead-letter）采样刷新；无人访问时保持旧值。
// task-svc 侧的死信翻转另有 business_metrics_total{name="task_dead_lettered"} 事件计数。
func (m *M) SetDeadLetterSize(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deadLetterSize = int64(n)
}

// appendLifecycleMetrics 输出生命周期事件指标。调用方已持锁。
func (m *M) appendLifecycleMetrics(b []byte) []byte {
	b = append(b, "# HELP opsmesh_leader_lease_failures_total leader 租约续租失败或选主结论不可确认的累计次数\n"...)
	b = append(b, "# TYPE opsmesh_leader_lease_failures_total counter\n"...)
	b = append(b, fmt.Sprintf("opsmesh_leader_lease_failures_total %d\n", m.leaderLeaseFailures)...)

	b = append(b, "# HELP opsmesh_task_reclaimed_total 超期 running 任务被租约回收复位 pending 的累计数\n"...)
	b = append(b, "# TYPE opsmesh_task_reclaimed_total counter\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_reclaimed_total %d\n", m.taskReclaimed)...)

	b = append(b, "# HELP opsmesh_schedule_derived_total 定时模板任务派生 pending 实例的累计数（leader 正常而 rate 长期为 0 = 定时派生停摆）\n"...)
	b = append(b, "# TYPE opsmesh_schedule_derived_total counter\n"...)
	b = append(b, fmt.Sprintf("opsmesh_schedule_derived_total %d\n", m.scheduleDerived)...)

	b = append(b, "# HELP opsmesh_task_deadletter_size 死信任务数快照（控制面本地路径，由 DLQ 列表请求采样刷新；task-svc 侧翻转另见 business_metrics_total{name=\"task_dead_lettered\"}）\n"...)
	b = append(b, "# TYPE opsmesh_task_deadletter_size gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_task_deadletter_size %d\n", m.deadLetterSize)...)
	return b
}
