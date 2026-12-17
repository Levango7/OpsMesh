package store

import "strings"

// ensureParseTime 保证 DSN 带 parseTime=true（否则 DATETIME/TIMESTAMP 列无法 Scan 进
// time.Time，报 "unsupported Scan ... into *time.Time"），且对「已带查询参数」的 DSN 幂等——
// 避免拼出 "...?parseTime=true?parseTime=true" 让 sql.Open 失败、服务静默退回内存存储
// （见 alert-svc/config-svc 2026-09-25 线上缺陷）。
func ensureParseTime(dsn string) string {
	if strings.Contains(dsn, "parseTime=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		return dsn + "&parseTime=true"
	}
	return dsn + "?parseTime=true"
}
