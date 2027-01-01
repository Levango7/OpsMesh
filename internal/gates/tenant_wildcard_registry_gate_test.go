package gates

// tenant_wildcard_registry_gate_test.go —— 空租户通配写法登记式门禁（审计 §六）。
//
// 背景：docs/audit-empty-tenant-wildcard-2026-12-31.md 二期审计确认全仓非测试 Go
// 有数百处 `tenant... != ""` / `tenant... == "" ||` 的空值比较；它们绝大多数是
// store/engine 的显式「空=不过滤」可选过滤契约或 fail-closed 守卫，不能一刀切拉红。
// 但 #369 门禁只覆盖 internal/controlplane 与 services 的 `TenantID != "" &&` 字面写法，
// 仍有盲区（小写 tenantID、store 层、其它包），新增同类写法也不会被拦。
//
// 本门禁采用登记式白名单（棘轮）：
//  1. 全仓扫描非测试 Go（跳过 .git/vendor/node_modules/web/deploy）里两种空值通配形：
//     A) `[Tt]enant\w* != ""`（空=跳过过滤）
//     B) `[Tt]enant\w* == "" ||`（空=通配/归一分支）
//     注释行不算；`== ""` 单独的 fail-closed 必填校验不在判据内（由 #369 门禁/代码审阅兜底）。
//  2. 每个命中文件（或 store 包目录聚合）必须在 tenantWildcardRegistry 中登记
//     neq/eqOr 命中数 + 理由；新增文件、或既有文件命中数变化 ⇒ 红。
//  3. 登记项已无命中（债务已还清或文件已删） ⇒ 红，必须删行（债务不许藏在豁免里）。
//  4. 登记表统一复核截止日 tenantWildcardReviewBy 到期 ⇒ 红（防「曾经合理」变永久免检）。
//
// 自检：探测器对合成样例（含注释/字符串/单独 == "" 守卫）必须判准；
// 评估器对未登记/计数增加/计数减少/过期日期四类违规必须分别报错。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

type tenantWildcardRule struct {
	neq    int
	eqOr   int
	reason string
}

// tenantWildcardReviewBy 是整张登记表的统一复核截止日：到期必须逐条复核
// （而不是让存量豁免永久有效）。对齐 scanSiteExemptions / jsonErrorExempt 的棘轮纪律。
const tenantWildcardReviewBy = "2027-06-30"

// tenantWildcardRegistry 记录允许保留的存量命中。
// 键为文件路径（精确）或以 "/" 结尾的目录前缀（仅用于 store 层按包聚合，见审计 §六）。
var tenantWildcardRegistry = map[string]tenantWildcardRule{
	"internal/agent/log_push.go":                            {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/ai/agent/handler.go":                          {neq: 2, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/ai/agent/tools.go":                            {neq: 2, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/ai/gateway/circuitbreaker.go":                 {neq: 2, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/aiops/handler.go":                             {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/alertengine/engine.go":                        {neq: 1, eqOr: 0, reason: "engine/approval 可选过滤或归属守卫存量（审计 §五）"},
	"internal/approval/engine.go":                           {neq: 2, eqOr: 0, reason: "engine/approval 可选过滤或归属守卫存量（审计 §五）"},
	"internal/cmdb/handler.go":                              {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/cmdb/memory.go":                               {neq: 11, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/cmdb/search.go":                               {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/cmdb/sql.go":                                  {neq: 6, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/controlplane/abac_engine.go":                  {neq: 2, eqOr: 1, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/abac_persistence.go":             {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/alert_inhibit_candidates.go":     {neq: 2, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/auth_users.go":                   {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/cmdb_approval.go":                {neq: 2, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/federation.go":                   {neq: 2, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/federation_device.go":            {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/grpc/grpc.go":                    {neq: 3, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/http_infra.go":                   {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/internal_ingest.go":              {neq: 2, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/middleware_template_store.go":    {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/os_template_store.go":            {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_alert_assessments.go":     {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_alerts.go":                {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_batch_proxy.go":           {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_devices.go":               {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_lifecycle.go":             {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/server_security.go":              {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/service_proxy.go":                {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/sse.go":                          {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/controlplane/tenantguard/guard.go":            {neq: 1, eqOr: 0, reason: "控制面身份/守卫/兼容分支存量（审计 §五；复核日统一）"},
	"internal/cost/handler.go":                              {neq: 4, eqOr: 2, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/cron/manager.go":                              {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/k8slifecycle/handler.go":                      {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/logstore/elasticsearch.go":                    {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/logstore/handler.go":                          {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/logstore/loki.go":                             {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/logstore/memory.go":                           {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/logstore/sql.go":                              {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/orchestration/handler.go":                     {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/orchestration/sql.go":                         {neq: 3, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/orchestration/store.go":                       {neq: 4, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/proto/alert_resolution_contract.go":           {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"internal/store/memory/":                                {neq: 104, eqOr: 8, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"internal/store/multischema/":                           {neq: 8, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"internal/store/sqlstore/":                              {neq: 36, eqOr: 2, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"scripts/loadtest/loadgen.go":                           {neq: 1, eqOr: 0, reason: "其它存量（审计 §五 分类；复核日统一）"},
	"services/alert-svc/internal/engine/engine.go":          {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/alert-svc/internal/engine/evaluate.go":        {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/alert-svc/internal/escalation/escalation.go":  {neq: 3, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/alert-svc/internal/incident/client.go":        {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/alert-svc/internal/server/escalation_http.go": {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/alert-svc/internal/store/":                    {neq: 4, eqOr: 3, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/config-svc/cmd/config-svc/main.go":            {neq: 0, eqOr: 1, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/config-svc/internal/rotation/rotation.go":     {neq: 0, eqOr: 1, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/config-svc/internal/service/service.go":       {neq: 0, eqOr: 12, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/config-svc/internal/store/":                   {neq: 12, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/device-svc/internal/http/federation.go":       {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/device-svc/internal/http/gateway.go":          {neq: 2, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/device-svc/internal/store/":                   {neq: 14, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/gpu-svc/internal/handler/handler.go":          {neq: 3, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/log-svc/internal/store/":                      {neq: 2, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/portal-svc/internal/store/":                   {neq: 6, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/task-svc/internal/approval/engine.go":         {neq: 2, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/task-svc/internal/http/gateway.go":            {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/task-svc/internal/service/service.go":         {neq: 4, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
	"services/task-svc/internal/store/":                     {neq: 26, eqOr: 0, reason: "store 可选过滤契约（空=不过滤；审计 §五 归档）"},
	"services/tf-provider/internal/client/client.go":        {neq: 1, eqOr: 0, reason: "服务面守卫/兼容分支存量（审计 §五；Finding A 后复核）"},
}

var (
	tenantWildcardNeqRe  = regexp.MustCompile(`\b[Tt]enant[A-Za-z0-9_]*\s*!=\s*""`)
	tenantWildcardEqOrRe = regexp.MustCompile(`\b[Tt]enant[A-Za-z0-9_]*\s*==\s*""\s*\|\|`)
)

type tenantWildcardHits struct {
	neq  []int
	eqOr []int
}

// scanTenantWildcardLines 返回内容中两类命中的行号（1-based）；纯注释行跳过。
func scanTenantWildcardLines(content string) tenantWildcardHits {
	var h tenantWildcardHits
	for i, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if tenantWildcardNeqRe.MatchString(line) {
			h.neq = append(h.neq, i+1)
		}
		if tenantWildcardEqOrRe.MatchString(line) {
			h.eqOr = append(h.eqOr, i+1)
		}
	}
	return h
}

func matchTenantWildcardKey(file string, registry map[string]tenantWildcardRule) (tenantWildcardRule, string, bool) {
	if r, ok := registry[file]; ok {
		return r, file, true
	}
	// 目录条目以 "/" 结尾：只做前缀匹配（按包聚合的 store 层）。
	for key, r := range registry {
		if strings.HasSuffix(key, "/") && strings.HasPrefix(file, key) {
			return r, key, true
		}
	}
	return tenantWildcardRule{}, "", false
}

func joinInts(xs []int) string {
	parts := make([]string, len(xs))
	for i, x := range xs {
		parts[i] = strconv.Itoa(x)
	}
	return strings.Join(parts, ",")
}

// evaluateTenantWildcardRegistry 返回全部违规项（空切片=通过）。
func evaluateTenantWildcardRegistry(actual map[string]tenantWildcardHits, registry map[string]tenantWildcardRule, reviewBy string, now time.Time) []string {
	var issues []string
	if t, err := time.Parse("2006-01-02", reviewBy); err != nil {
		issues = append(issues, fmt.Sprintf("登记表复核日期无法解析（%q）：%v", reviewBy, err))
	} else if now.After(t) {
		issues = append(issues, fmt.Sprintf("登记表复核日期已过（%s）：必须逐条复核存量后更新 tenantWildcardReviewBy", reviewBy))
	}

	type agg struct {
		neq, eqOr int
		detail    []string
	}
	sums := map[string]*agg{}
	for file, hits := range actual {
		if len(hits.neq) == 0 && len(hits.eqOr) == 0 {
			continue
		}
		_, key, ok := matchTenantWildcardKey(file, registry)
		if !ok {
			issues = append(issues, fmt.Sprintf("未登记命中：%s（neq=%d 行 %s；eqOr=%d 行 %s）",
				file, len(hits.neq), joinInts(hits.neq), len(hits.eqOr), joinInts(hits.eqOr)))
			continue
		}
		a := sums[key]
		if a == nil {
			a = &agg{}
			sums[key] = a
		}
		a.neq += len(hits.neq)
		a.eqOr += len(hits.eqOr)
		if len(hits.neq) > 0 {
			a.detail = append(a.detail, fmt.Sprintf("%s:neq@%s", file, joinInts(hits.neq)))
		}
		if len(hits.eqOr) > 0 {
			a.detail = append(a.detail, fmt.Sprintf("%s:eqOr@%s", file, joinInts(hits.eqOr)))
		}
	}

	keys := make([]string, 0, len(registry))
	for k := range registry {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		rule := registry[key]
		a := sums[key]
		actualNeq, actualEqOr := 0, 0
		var detail []string
		if a != nil {
			actualNeq, actualEqOr, detail = a.neq, a.eqOr, a.detail
		}
		if actualNeq == 0 && actualEqOr == 0 {
			issues = append(issues, fmt.Sprintf("登记过期：%s 已无命中，必须从 tenantWildcardRegistry 删除（原因：%s）", key, rule.reason))
			continue
		}
		if actualNeq != rule.neq || actualEqOr != rule.eqOr {
			issues = append(issues, fmt.Sprintf("计数不符：%s 登记 neq=%d eqOr=%d，实际 neq=%d eqOr=%d（实际命中：%s）——新增/删除/改形后必须同步登记表；若新增属于新缺陷应改代码而不是登记",
				key, rule.neq, rule.eqOr, actualNeq, actualEqOr, strings.Join(detail, " ; ")))
		}
	}
	sort.Strings(issues)
	return issues
}

func scanTenantWildcardTree(root string) (map[string]tenantWildcardHits, int, error) {
	actual := map[string]tenantWildcardHits{}
	scanned := 0
	skipDir := map[string]bool{
		".git": true, "vendor": true, "node_modules": true, "web": true, "deploy": true,
	}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && skipDir[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		scanned++
		h := scanTenantWildcardLines(string(raw))
		if len(h.neq) > 0 || len(h.eqOr) > 0 {
			actual[filepath.ToSlash(rel)] = h
		}
		return nil
	})
	return actual, scanned, err
}

func TestTenantWildcardDetector(t *testing.T) {
	sample := strings.Join([]string{
		`if tenantID != "" && dev.TenantID != tenantID {`, // 1: neq
		`if tenant != "" {`,                             // 2: neq
		`if tenantID == "" || tenantID == "default" {`,  // 3: eqOr (非注释)
		`// 旧写法 tenantID != "" 与 tenantID == "" || 已废弃`, // 4: 注释，不算
		`if tenantID == "" {`,                           // 5: 单独 == "" fail-closed 守卫，不在判据内
		`	return`,
		`}`,
	}, "\n")
	h := scanTenantWildcardLines(sample)
	if fmt.Sprint(h.neq) != "[1 2]" {
		t.Fatalf("neq 命中错误： got=%v want=[1 2]", h.neq)
	}
	if fmt.Sprint(h.eqOr) != "[3]" {
		t.Fatalf("eqOr 命中错误： got=%v want=[3]", h.eqOr)
	}
}

func TestTenantWildcardRegistryEvaluator(t *testing.T) {
	registry := map[string]tenantWildcardRule{
		"pkg/a.go": {neq: 1, eqOr: 0, reason: "test"},
		"store/":   {neq: 2, eqOr: 0, reason: "test-store"},
	}
	okActual := map[string]tenantWildcardHits{
		"pkg/a.go":     {neq: []int{10}},
		"store/x.go":   {neq: []int{3, 9}},
		"store/sub.go": {},
	}
	future := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if issues := evaluateTenantWildcardRegistry(okActual, registry, "2027-06-30", future); len(issues) != 0 {
		t.Fatalf("基线样例不应报错：%v", issues)
	}

	containsIssue := func(issues []string, substr string) bool {
		for _, s := range issues {
			if strings.Contains(s, substr) {
				return true
			}
		}
		return false
	}

	// 1) 未登记文件
	unreg := map[string]tenantWildcardHits{
		"pkg/a.go":   {neq: []int{10}},
		"pkg/new.go": {neq: []int{7}},
		"store/x.go": {neq: []int{3, 9}},
	}
	if issues := evaluateTenantWildcardRegistry(unreg, registry, "2027-06-30", future); !containsIssue(issues, "未登记命中：pkg/new.go") {
		t.Fatalf("未登记文件必须判红：%v", issues)
	}

	// 2) 计数增加
	inc := map[string]tenantWildcardHits{
		"pkg/a.go":   {neq: []int{10, 12}},
		"store/x.go": {neq: []int{3, 9}},
	}
	if issues := evaluateTenantWildcardRegistry(inc, registry, "2027-06-30", future); !containsIssue(issues, "计数不符：pkg/a.go") {
		t.Fatalf("计数增加必须判红：%v", issues)
	}

	// 3) 计数减少（登记过期/count 过期）
	dec := map[string]tenantWildcardHits{
		"pkg/a.go":   {},
		"store/x.go": {neq: []int{3, 9}},
	}
	if issues := evaluateTenantWildcardRegistry(dec, registry, "2027-06-30", future); !containsIssue(issues, "登记过期：pkg/a.go") {
		t.Fatalf("命中清零必须判红并要求删登记：%v", issues)
	}

	// 4) 目录聚合计数变化（eqOr 新增）
	e := map[string]tenantWildcardHits{
		"pkg/a.go":   {neq: []int{10}},
		"store/x.go": {neq: []int{3, 9}, eqOr: []int{15}},
	}
	if issues := evaluateTenantWildcardRegistry(e, registry, "2027-06-30", future); !containsIssue(issues, "计数不符：store/") {
		t.Fatalf("目录聚合 eqOr 变化必须判红：%v", issues)
	}

	// 5) 登记复核日期过期
	if issues := evaluateTenantWildcardRegistry(okActual, registry, "2026-01-01", future); !containsIssue(issues, "复核日期已过") {
		t.Fatalf("复核日期过期必须判红：%v", issues)
	}

	// 6) 复核日期格式错误
	if issues := evaluateTenantWildcardRegistry(okActual, registry, "not-a-date", future); !containsIssue(issues, "无法解析") {
		t.Fatalf("复核日期格式错误必须判红：%v", issues)
	}
}

// TestTenantWildcardRegistryGate 是全仓棘轮门禁本体。
func TestTenantWildcardRegistryGate(t *testing.T) {
	root := repoRoot(t)
	actual, scanned, err := scanTenantWildcardTree(root)
	if err != nil {
		t.Fatalf("扫描仓库失败: %v", err)
	}
	// 判据 1：扫描面自证——文件数/命中文件数低于地板说明路径或正则坏了，
	// 此时「0 违规」是假绿。
	const minGoFiles = 500
	if scanned < minGoFiles {
		t.Fatalf("扫描面自证失败：只扫到 %d 个非测试 .go 文件（地板 %d），门禁不许空转", scanned, minGoFiles)
	}
	if len(actual) < 50 {
		t.Fatalf("扫描面自证失败：只命中 %d 个文件（地板 50）——探测器/路径可能坏了", len(actual))
	}
	if len(tenantWildcardRegistry) < 50 {
		t.Fatalf("登记表自证失败：只有 %d 条（地板 50）——登记表被清空或读不到", len(tenantWildcardRegistry))
	}

	// 判据 2-4：未登记/计数不符/登记过期/复核日期过期 任一 ⇒ 红。
	if issues := evaluateTenantWildcardRegistry(actual, tenantWildcardRegistry, tenantWildcardReviewBy, time.Now()); len(issues) > 0 {
		t.Fatalf("空租户通配登记门禁失败（%d 项）：\n  %s\n\n"+
			"处理方式：新增空值通配写法优先改用 tenant.SameTenant/AuthorizedTenant 或其它 fail-closed 归一；"+
			"确属 store/engine 可选过滤契约时，在 tenantWildcardRegistry 登记 neq/eqOr 命中数 + 理由；"+
			"删除/收编存量后同步删改登记（债务不许藏在豁免里）。",
			len(issues), strings.Join(issues, "\n  "))
	}
}
