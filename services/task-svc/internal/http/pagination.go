// pagination.go — 任务列表分页（TD-60 T-5）。
//
// 语义与 internal/controlplane/paginate（ParsePagination / PaginateResult / PaginateSlice）
// 逐条对齐；不直接 import 该包：它位于控制面模块 internal/ 树内，services/task-svc 作为
// 独立模块引入会把控制面内部包拉进服务依赖面（与 device-svc D-1 修复同理，镜像 + 测试钉住）。
//
// 对外契约（与 controlplane GET /api/v1/tasks 同形）：
//   - 不传 page：不分页，返回裸数组（向后兼容——前端 tasks.js 只传 limit 的既有行为不变）；
//   - 传 page：返回 {data,total,page,pageSize,hasMore} 信封；
//   - page 从 1 起、<1 收敛为 1；pageSize 默认 20、非正值回默认、>200 收敛 200；
//   - page/pageSize 任一存在但非整数 ⇒ invalid（调用方回 400 invalid page/pageSize，
//     与 controlplane handleListTasks 的 B1 行为一致，不静默回退默认值）；
//   - 越界页返回空切片（JSON 序列化为 [] 而非 null）、hasMore=false。
package http

import (
	"net/url"
	"strconv"
)

// listDefaultPageSize / listMaxPageSize 与 controlplane paginate 常量逐字一致。
const (
	listDefaultPageSize = 20
	listMaxPageSize     = 200
)

// listPageResult 分页信封（字段名/键序与 controlplane paginate.PaginateResult 一致）。
type listPageResult struct {
	Data     any  `json:"data"`
	Total    int  `json:"total"`
	Page     int  `json:"page"`
	PageSize int  `json:"pageSize"`
	HasMore  bool `json:"hasMore"`
}

// parseListPage 解析并校验 page/pageSize。
// 返回 (page, pageSize, active, invalid)：
//   - active=false：请求未携带 page（保持裸数组形态；仅 pageSize 存在时不启用——B1 行为）；
//   - invalid=true：任一存在的参数不是合法整数（调用方必须回 400）；
//   - 其余：page>=1、pageSize∈[1,200]，溢出防护同 clampListPage。
func parseListPage(q url.Values) (page, pageSize int, active, invalid bool) {
	pageStr, sizeStr := q.Get("page"), q.Get("pageSize")
	for _, v := range []string{pageStr, sizeStr} {
		if v != "" {
			if _, err := strconv.Atoi(v); err != nil {
				return 0, 0, true, true
			}
		}
	}
	if pageStr == "" {
		return 0, 0, false, false
	}
	page = 1
	if n, err := strconv.Atoi(pageStr); err == nil && n >= 1 {
		page = n
	}
	pageSize = listDefaultPageSize
	if sizeStr != "" {
		if n, err := strconv.Atoi(sizeStr); err == nil && n > 0 {
			pageSize = n
		}
	}
	if pageSize > listMaxPageSize {
		pageSize = listMaxPageSize
	}
	return clampListPage(page, pageSize), pageSize, true, false
}

// clampListPage 防止 (page-1)*pageSize 整数溢出（同 controlplane paginate.clampPage）。
func clampListPage(page, pageSize int) int {
	const maxInt = (1 << 62) - 1
	maxPage := maxInt / pageSize
	if maxPage < 1 {
		maxPage = 1
	}
	if page > maxPage {
		return maxPage
	}
	return page
}

// paginateList 按 page/pageSize（1 起始）切分 items，返回本页数据与 hasMore。
// 越界页返回非 nil 空切片（JSON 序列化为 [] 而非 null）。同 controlplane paginate.PaginateSlice。
func paginateList[T any](items []T, page, pageSize int) ([]T, bool) {
	total := len(items)
	start := (page - 1) * pageSize
	if start >= total {
		return []T{}, false
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return items[start:end], end < total
}
