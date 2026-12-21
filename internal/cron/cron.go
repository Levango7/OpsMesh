// Package cron 提供轻量 5 字段 cron 表达式求值（分 时 日 月 周），
// 用于内核定时/周期任务调度（F4），避免引入重型第三方 cron 依赖。
// 字段语法：*（任意）、*/step（步长）、a-b（区间）、a,b,c（枚举）、纯数字，
// 且区间/步长/枚举可在同一字段内自由组合（如 "1,3-10/2,15"）；
// 周字段 0-7（0=周日，7 等价 0）。任意字段非法即返回 error。
//
// 单一实现（2026-12-21 收敛，P1 清偿）：
// 求值器只有一份实现——pkg/cron（services/task-svc 跨 go workspace 也能访问的路径）。
// 历史上 internal/cron 与 pkg/cron 是同一份 5 字段求值器的两份副本（TD-60 §5.11，
// 2026-10-01 对齐语义，2026-12-21 合并为单实现）。本包的 Match 现在薄委托
// pkg/cron.Match，不再持有自己的求值逻辑；pkg/cron 是唯一事实源，
// internal/cron/parity_test.go 继续守卫两侧结论一致（并断言语法超集被两侧接受）。
// 其余文件（schedule/manager/dag/sla）留在本包，因其与 proto/controlplane 强相关。
package cron

import (
	"time"

	pkgcron "github.com/Levango7/OpsMesh/pkg/cron"
)

// Match 判断 5 字段 cron 表达式是否匹配给定时间 t。
// 实现位于 pkg/cron（唯一实现），语义与错误口径详见 pkg/cron/cron.go。
func Match(expr string, t time.Time) (bool, error) {
	return pkgcron.Match(expr, t)
}
