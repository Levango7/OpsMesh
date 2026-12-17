package store

import "testing"

// ensureParseTime 回归守护（2026-09-25 线上缺陷同族）：生产清单（compose/Helm）给出的 DSN
// 可能已自带 "?parseTime=true"，也可能不带；一旦该函数不再幂等，就会拼出非法 DSN，
// sql.Open 失败后服务静默退回内存存储——表现为"部署成功但重启即丢数据"。
func TestEnsureParseTimeIdempotent(t *testing.T) {
	cases := []struct{ in, want string }{
		{"u:p@tcp(db:3306)/runbook", "u:p@tcp(db:3306)/runbook?parseTime=true"},
		{"u:p@tcp(db:3306)/runbook?parseTime=true", "u:p@tcp(db:3306)/runbook?parseTime=true"},
		{"u:p@tcp(db:3306)/runbook?charset=utf8mb4", "u:p@tcp(db:3306)/runbook?charset=utf8mb4&parseTime=true"},
	}
	for _, c := range cases {
		if got := ensureParseTime(c.in); got != c.want {
			t.Errorf("ensureParseTime(%q) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}
