// gateway_metrics.go API 网关路由级 Prometheus 埋点（TD-66 P3）。
//
// 为什么不用通用的 RecordHTTP：那套把路径归一化（数字段折叠、基数上限 2000），
// 网关的 `/gw/<path>` 天然带大量可变前缀，归一化会把不同路由折叠成同一个键——
// 路由级区分度全无。网关的**键是路由 ID**（管理员配的有界集合，天然有基数上限），
// 所以单独一套：counter（按 status 标签）+ gauge（最近一次延迟）。
//
// 时序形状：
//
//	opsmesh_gateway_requests_total{route,tenant,status}  counter（单调累加）
//	opsmesh_gateway_latency_ms{route,tenant}              gauge（最近一次）
package metrics

import (
	"fmt"
	"sort"
	"strconv"
)

// RecordGatewayRequest 记录一次网关请求（counter + 最近延迟 gauge + 延迟直方图，秒）。
// status 用 HTTP 状态码文本；latencyMs 为毫秒。
func (m *M) RecordGatewayRequest(route, tenant string, status int, latencyMs float64) {
	key := route + "|" + tenant + "|" + itoa(int64(status))
	lk := route + "|" + tenant
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gatewayReqs == nil {
		m.gatewayReqs = make(map[string]int64)
	}
	if m.gatewayLat == nil {
		m.gatewayLat = make(map[string]float64)
	}
	m.gatewayReqs[key]++
	m.gatewayLat[lk] = latencyMs
	// TD-66 T1/G3：延迟直方图（秒；桶边界复用 defBuckets，与 HTTP 延迟直方图同口径）。
	if m.gatewayLatHist == nil {
		m.gatewayLatHist = make(map[string]*httpHistStats)
	}
	h := m.gatewayLatHist[lk]
	if h == nil {
		h = &httpHistStats{bucketCounts: make([]uint64, len(defBuckets)+1)}
		m.gatewayLatHist[lk] = h
	}
	sec := latencyMs / 1000
	idx := len(defBuckets) // 默认 +Inf 桶
	for i, b := range defBuckets {
		if sec <= b {
			idx = i
			break
		}
	}
	h.bucketCounts[idx]++
	h.sum += sec
	h.count++
}

// RecordGatewayCircuit 记录路由熔断器的最近状态（TD-66 T1/G3 熔断状态指标）。
// state 取 extension.CircuitState 的字符串形态（closed/open/half-open）；
// 渲染为 gauge opsmesh_gateway_circuit_open{route,tenant}：open=1，其余=0。
func (m *M) RecordGatewayCircuit(route, tenant, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gatewayCircuit == nil {
		m.gatewayCircuit = make(map[string]string)
	}
	m.gatewayCircuit[route+"|"+tenant] = state
}

// gwLabel 收紧网关标签值：非白名单字符或超长一律换成 :other。
//
// 为什么必须做：Prometheus 文本格式没有转义，标签值里的 `"` 会**闭合自己的标签**、
// 把后面的内容顶成一对新标签（peer 独立验收时提出该疑点，我一度以为
// 「ID 是服务端生成」就够了——但兜底必须在渲染处，不能依赖调用方传得对）。
// 本包是自渲染（不经 pkg/metrics 的 sanitizeLabelValue），故自带同口径白名单：
// 与 internal/metrics 的其他标签取值（见 metrics.go 的 pathSegmentSafe 家族）一致。
func gwLabel(v string) string {
	if v == "" {
		return v
	}
	if len(v) > 64 {
		return ":other"
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.' || c == '_' || c == '~' || c == '-' || c == ':':
			// ':' 在 Prometheus 标签值里是安全字符（不属于需要转义的 "、\、换行）；
			// 放行它是为了让哨兵值 route=":noroute"（未命中路由）保留原样、不被
			// 折叠成 ":other"（TD-66 T1/G3：与其它非法标签值可区分）。
		default:
			return ":other"
		}
	}
	return v
}

// appendGatewayMetrics 渲染网关时序（由 Render 调用；key 排序保证输出稳定）。
// appendGatewayMetrics 渲染网关时序。**调用方须已持锁**（与包内其余 append 系列
// 同一约定：Render 全程持锁，append 内再 Lock 即自锁死）。
func (m *M) appendGatewayMetrics(b []byte) []byte {
	keys := make([]string, 0, len(m.gatewayReqs))
	for k := range m.gatewayReqs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		route, tenant, status := splitGatewayReqKey(k)
		line := `opsmesh_gateway_requests_total{route="` + gwLabel(route) +
			`",tenant="` + gwLabel(tenant) + `",status="` + gwLabel(status) + `"} ` + itoa(m.gatewayReqs[k]) + "\n"
		b = append(b, line...)
	}
	latKeys := make([]string, 0, len(m.gatewayLat))
	for k := range m.gatewayLat {
		latKeys = append(latKeys, k)
	}
	sort.Strings(latKeys)
	for _, k := range latKeys {
		route, tenant := splitGatewayLatKey(k)
		line := `opsmesh_gateway_latency_ms{route="` + gwLabel(route) +
			`",tenant="` + gwLabel(tenant) + `"} ` + fmtFloat(m.gatewayLat[k]) + "\n"
		b = append(b, line...)
	}
	// TD-66 T1/G3：延迟直方图（秒，累积桶；可算 P95/P99）+ 熔断状态 gauge。
	if len(m.gatewayLatHist) > 0 {
		b = append(b, "# HELP opsmesh_gateway_latency_seconds 网关路由延迟直方图（秒）\n"...)
		b = append(b, "# TYPE opsmesh_gateway_latency_seconds histogram\n"...)
		hkeys := make([]string, 0, len(m.gatewayLatHist))
		for k := range m.gatewayLatHist {
			hkeys = append(hkeys, k)
		}
		sort.Strings(hkeys)
		for _, k := range hkeys {
			route, tenant := splitGatewayLatKey(k)
			h := m.gatewayLatHist[k]
			var cumulative uint64
			for i, le := range defBuckets {
				cumulative += h.bucketCounts[i]
				b = append(b, fmt.Sprintf("opsmesh_gateway_latency_seconds_bucket{route=%q,tenant=%q,le=%q} %d\n",
					gwLabel(route), gwLabel(tenant), formatBucketLabel(le), cumulative)...)
			}
			cumulative += h.bucketCounts[len(defBuckets)]
			b = append(b, fmt.Sprintf("opsmesh_gateway_latency_seconds_bucket{route=%q,tenant=%q,le=\"+Inf\"} %d\n",
				gwLabel(route), gwLabel(tenant), cumulative)...)
			b = append(b, fmt.Sprintf("opsmesh_gateway_latency_seconds_sum{route=%q,tenant=%q} %f\n",
				gwLabel(route), gwLabel(tenant), h.sum)...)
			b = append(b, fmt.Sprintf("opsmesh_gateway_latency_seconds_count{route=%q,tenant=%q} %d\n",
				gwLabel(route), gwLabel(tenant), h.count)...)
		}
	}
	if len(m.gatewayCircuit) > 0 {
		b = append(b, "# HELP opsmesh_gateway_circuit_open 网关路由熔断器状态（1=open 熔断中，0=closed/half-open）\n"...)
		b = append(b, "# TYPE opsmesh_gateway_circuit_open gauge\n"...)
		ckeys := make([]string, 0, len(m.gatewayCircuit))
		for k := range m.gatewayCircuit {
			ckeys = append(ckeys, k)
		}
		sort.Strings(ckeys)
		for _, k := range ckeys {
			route, tenant := splitGatewayLatKey(k)
			open := 0
			if m.gatewayCircuit[k] == "open" {
				open = 1
			}
			b = append(b, fmt.Sprintf("opsmesh_gateway_circuit_open{route=%q,tenant=%q} %d\n",
				gwLabel(route), gwLabel(tenant), open)...)
		}
	}
	return b
}

// splitGatewayReqKey 拆 route|tenant|status（渲染期用；tenant/route/status 均不含 |）。
func splitGatewayReqKey(k string) (route, tenant, status string) {
	parts := splitPipe(k, 3)
	if len(parts) < 3 {
		return ":unknown", ":unknown", "0"
	}
	return parts[0], parts[1], parts[2]
}

// splitGatewayLatKey 拆 route|tenant。
func splitGatewayLatKey(k string) (route, tenant string) {
	parts := splitPipe(k, 2)
	if len(parts) < 2 {
		return ":unknown", ":unknown"
	}
	return parts[0], parts[1]
}

// splitPipe 按分隔符切分（固定段数，超出段并入末段——路由 ID 本身不含 |）。
func splitPipe(s string, n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n-1; i++ {
		idx := indexPipe(s)
		if idx < 0 {
			return append(out, s)
		}
		out = append(out, s[:idx])
		s = s[idx+1:]
	}
	return append(out, s)
}

func indexPipe(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '|' {
			return i
		}
	}
	return -1
}

// fmtFloat 毫秒值的紧凑格式（strconv 最短表示，与包内其他渲染一致）。
func fmtFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
