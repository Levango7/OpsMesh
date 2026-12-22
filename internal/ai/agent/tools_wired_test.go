package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/knowledge"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// fakeDeviceStore 只实现 DeviceReader 的内存桩（store.Store 方法子集的测试替身）。
type fakeDeviceStore struct {
	devices map[string]*proto.DeviceInfo
	latest  map[string]*proto.DeviceMetrics
	history map[string][]proto.DeviceMetrics
}

func (f *fakeDeviceStore) Device(ctx context.Context, id string) *proto.DeviceInfo {
	return f.devices[id]
}

func (f *fakeDeviceStore) DeviceMetrics(ctx context.Context, id string) *proto.DeviceMetrics {
	return f.latest[id]
}

func (f *fakeDeviceStore) DeviceMetricsHistory(ctx context.Context, id string, since time.Time) []proto.DeviceMetrics {
	var out []proto.DeviceMetrics
	for _, m := range f.history[id] {
		if m.CollectedAt.After(since) {
			out = append(out, m)
		}
	}
	return out
}

// stubKnowledge 只实现 KnowledgeSearcher 的桩（不真打 LLM/Embed）。
type stubKnowledge struct {
	docs []knowledge.KnowledgeDoc
	err  error
}

func (s *stubKnowledge) Retrieve(ctx context.Context, query string, filter map[string]interface{}) ([]knowledge.KnowledgeDoc, error) {
	return s.docs, s.err
}

// wiredDeps 构造一份已接线的只读依赖：t1 租户设备 d1（有指标+历史）、
// t2 租户设备 d2（跨租户用例）、无指标设备 d3。
func wiredDeps() *ToolDeps {
	now := time.Now()
	return &ToolDeps{
		Devices: &fakeDeviceStore{
			devices: map[string]*proto.DeviceInfo{
				"d1": {DeviceID: "d1", TenantID: "t1", Hostname: "h1", State: "online", Managed: true},
				"d2": {DeviceID: "d2", TenantID: "t2", Hostname: "h2", State: "online", Managed: true},
				"d3": {DeviceID: "d3", TenantID: "t1", Hostname: "h3", State: "online", Managed: true},
			},
			latest: map[string]*proto.DeviceMetrics{
				"d1": {DeviceID: "d1", CPU: proto.CPUMetrics{Cores: 8, Usage: 42.5, Model: "test-cpu"}, CollectedAt: now},
			},
			history: map[string][]proto.DeviceMetrics{
				"d1": {
					{DeviceID: "d1", CPU: proto.CPUMetrics{Cores: 8, Usage: 10}, CollectedAt: now.Add(-2 * time.Hour)},
					{DeviceID: "d1", CPU: proto.CPUMetrics{Cores: 8, Usage: 20}, CollectedAt: now.Add(-30 * time.Minute)},
				},
			},
		},
		Knowledge: &stubKnowledge{docs: []knowledge.KnowledgeDoc{
			{ID: "kb-1", Source: knowledge.SourceRunbook, Title: "nginx 502 处置",
				Content: strings.Repeat("步骤", 200), Score: 0.8,
				Citation: &knowledge.Citation{Source: knowledge.SourceRunbook, SourceID: "kb-1", Relevance: 0.8}},
			{ID: "kb-2", Source: knowledge.SourceManual, Title: "磁盘扩容", Content: "short", Score: 0.5},
		}},
	}
}

// 依赖判空即开关：有依赖的只读三件套自报已接线，未注入依赖则与旧 notWired 完全一致。
func TestBuiltinToolsWiredFlagsFollowDeps(t *testing.T) {
	wired := map[string]bool{
		"query_device": true, "query_metrics": true, "search_knowledge": true,
		"execute_command": false, "web_search": false, "create_ticket": false,
	}
	for _, tool := range NewBuiltinToolRegistry(wiredDeps()).List() {
		if IsToolWired(tool) != wired[tool.Name()] {
			t.Errorf("%s IsToolWired = %v, want %v", tool.Name(), IsToolWired(tool), wired[tool.Name()])
		}
	}
	// nil 依赖（DefaultToolRegistry）⇒ 全部未接线，旧行为逐字保留。
	for _, tool := range DefaultToolRegistry().List() {
		if IsToolWired(tool) {
			t.Errorf("%s 在 nil 依赖下不应自报已接线", tool.Name())
		}
	}
}

func TestQueryDeviceToolWired(t *testing.T) {
	tool := &QueryDeviceTool{deps: wiredDeps()}

	out, err := tool.Execute(context.Background(), map[string]interface{}{"device_id": "d1"}, AgentContext{TenantID: "t1"})
	if err != nil {
		t.Fatalf("本租户设备查询失败: %v", err)
	}
	res := out.(map[string]interface{})
	dev := res["device"].(*proto.DeviceInfo)
	if dev.DeviceID != "d1" || dev.TenantID != "t1" {
		t.Fatalf("device = %+v", dev)
	}
	if res["metrics"] == nil {
		t.Fatal("已上报指标的设备应带回最新 metrics")
	}

	// 未上报指标的设备：metrics 如实为 nil，不报错。
	out, err = tool.Execute(context.Background(), map[string]interface{}{"device_id": "d3"}, AgentContext{TenantID: "t1"})
	if err != nil {
		t.Fatalf("无指标设备不应报错: %v", err)
	}
	if out.(map[string]interface{})["metrics"] != nil {
		t.Fatal("未上报指标时 metrics 应为 nil")
	}

	// 跨租户：错误文案不区分「不存在/无权」，不泄露他租户设备存在性。
	if _, err = tool.Execute(context.Background(), map[string]interface{}{"device_id": "d2"}, AgentContext{TenantID: "t1"}); err == nil {
		t.Fatal("跨租户设备查询应被拒绝")
	}
	if _, err = tool.Execute(context.Background(), map[string]interface{}{"device_id": "d1"}, AgentContext{TenantID: "t9"}); err == nil {
		t.Fatal("非本租户设备查询应被拒绝")
	}
	// 不存在。
	if _, err = tool.Execute(context.Background(), map[string]interface{}{"device_id": "d404"}, AgentContext{TenantID: "t1"}); err == nil {
		t.Fatal("不存在的设备应报错")
	}
	// 缺必填。
	if _, err = tool.Execute(context.Background(), map[string]interface{}{}, AgentContext{TenantID: "t1"}); err == nil {
		t.Fatal("缺 device_id 应报错")
	}
}

func TestQueryMetricsToolWired(t *testing.T) {
	tool := &QueryMetricsTool{deps: wiredDeps()}
	actx := AgentContext{TenantID: "t1"}

	// 不带 range：返回最新值投影。
	out, err := tool.Execute(context.Background(), map[string]interface{}{"target": "d1", "metric": "cpu"}, actx)
	if err != nil {
		t.Fatalf("最新值查询失败: %v", err)
	}
	res := out.(map[string]interface{})
	if res["count"] != 1 {
		t.Fatalf("count = %v, want 1", res["count"])
	}
	latest := res["latest"].(map[string]interface{})
	if latest["usage"].(float64) != 42.5 || latest["cores"].(int) != 8 {
		t.Fatalf("latest = %v", latest)
	}

	// 带 range：只返回窗口内样本（-2h 的样本落在 1h 窗口外）。
	out, err = tool.Execute(context.Background(), map[string]interface{}{"target": "d1", "metric": "cpu", "range": "1h"}, actx)
	if err != nil {
		t.Fatalf("历史查询失败: %v", err)
	}
	res = out.(map[string]interface{})
	if res["count"] != 1 {
		t.Fatalf("1h 窗口应只含 1 条样本，got %v", res["count"])
	}
	sample := res["samples"].([]interface{})[0].(map[string]interface{})
	if sample["usage"].(float64) != 20 {
		t.Fatalf("窗口内样本 = %v, want usage 20", sample)
	}

	// 失败路径：非法 range / 非法指标 / 跨租户 / 缺必填 / 无数据。
	for _, tc := range []struct {
		name, target, metric, rangeStr string
		actx                           AgentContext
	}{
		{"非法 range", "d1", "cpu", "7d", actx},
		{"非法指标", "d1", "gpu", "", actx},
		{"跨租户设备", "d2", "cpu", "", actx},
		{"缺 target", "", "cpu", "", actx},
		{"缺 metric", "d1", "", "", actx},
		{"无指标数据", "d3", "cpu", "", actx},
		{"窗口内无历史", "d1", "cpu", "15m", actx},
	} {
		if _, err = tool.Execute(context.Background(), map[string]interface{}{
			"target": tc.target, "metric": tc.metric, "range": tc.rangeStr,
		}, tc.actx); err == nil {
			t.Errorf("%s 应报错", tc.name)
		}
	}
}

func TestSearchKnowledgeToolWired(t *testing.T) {
	tool := &SearchKnowledgeTool{deps: wiredDeps()}

	out, err := tool.Execute(context.Background(), map[string]interface{}{"query": "nginx 502"}, AgentContext{TenantID: "t1"})
	if err != nil {
		t.Fatalf("检索失败: %v", err)
	}
	res := out.(map[string]interface{})
	if res["count"].(int) != 2 {
		t.Fatalf("count = %v, want 2", res["count"])
	}
	first := res["documents"].([]map[string]interface{})[0]
	if first["id"] != "kb-1" || first["source"] != string(knowledge.SourceRunbook) {
		t.Fatalf("documents[0] = %v", first)
	}
	// 摘要按 rune 截断到 300 + "..."（内容为 400 个 rune 的「步骤」）。
	if got := first["excerpt"].(string); len([]rune(got)) != knowledgeExcerptRunes+3 {
		t.Fatalf("excerpt 长度 = %d, want %d", len([]rune(got)), knowledgeExcerptRunes+3)
	}
	if _, has := first["citation"]; !has {
		t.Fatal("带 Citation 的文档应回传引用溯源")
	}

	// top_k 收窄与上限夹紧。
	out, _ = tool.Execute(context.Background(), map[string]interface{}{"query": "q", "top_k": float64(1)}, AgentContext{})
	if got := out.(map[string]interface{})["count"].(int); got != 1 {
		t.Fatalf("top_k=1 应只回 1 条, got %d", got)
	}
	out, _ = tool.Execute(context.Background(), map[string]interface{}{"query": "q", "top_k": float64(999)}, AgentContext{})
	if got := out.(map[string]interface{})["count"].(int); got != 2 {
		t.Fatalf("top_k 超上限应夹紧到可用结果数, got %d", got)
	}

	// 失败路径：缺 query / 检索器错误透传。
	if _, err = tool.Execute(context.Background(), map[string]interface{}{}, AgentContext{}); err == nil {
		t.Fatal("缺 query 应报错")
	}
	tool2 := &SearchKnowledgeTool{deps: &ToolDeps{Knowledge: &stubKnowledge{err: errors.New("embed down")}}}
	if _, err = tool2.Execute(context.Background(), map[string]interface{}{"query": "q"}, AgentContext{}); err == nil || !strings.Contains(err.Error(), "知识检索失败") {
		t.Fatalf("检索器错误应透传, got %v", err)
	}
}

// 副作用三件套即使装配方传了依赖也必须保持未接线（501 面），不得被顺手打开。
func TestSideEffectToolsStayNotWired(t *testing.T) {
	for _, tool := range []Tool{&ExecuteCommandTool{}, &WebSearchTool{}, &CreateTicketTool{}} {
		if IsToolWired(tool) {
			t.Errorf("%s 不得自报已接线", tool.Name())
		}
		out, err := tool.Execute(context.Background(), map[string]interface{}{"device_id": "d1", "command": "id"}, AgentContext{TenantID: "t1", Metadata: map[string]interface{}{"permissions": []string{"task:write"}}})
		if !errors.Is(err, ErrToolNotWired) {
			t.Errorf("%s err = %v, want ErrToolNotWired", tool.Name(), err)
		}
		if out != nil {
			t.Errorf("%s 未接线却返回了数据: %+v", tool.Name(), out)
		}
	}
}

// /tools 的 implemented 标记必须来自 handler 持有的注册表：
// 已接线的注册表不再把只读三件套标成未实现。
func TestHandleToolsReflectsWiredRegistry(t *testing.T) {
	h := NewAgentHandler(nil, nil, NewMemoryManager(), NewBuiltinToolRegistry(wiredDeps()))
	w := httptest.NewRecorder()
	h.HandleTools(w, httptest.NewRequest(http.MethodGet, "/api/v1/ai/agent/tools", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Tools []struct {
			Name        string `json:"name"`
			Implemented bool   `json:"implemented"`
		} `json:"tools"`
		Count int `json:"count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解码: %v", err)
	}
	if resp.Count != 6 {
		t.Fatalf("tools 数量 = %d, want 6", resp.Count)
	}
	wantWired := map[string]bool{
		"query_device": true, "query_metrics": true, "search_knowledge": true,
		"execute_command": false, "web_search": false, "create_ticket": false,
	}
	for _, tc := range resp.Tools {
		if tc.Implemented != wantWired[tc.Name] {
			t.Errorf("%s implemented = %v, want %v", tc.Name, tc.Implemented, wantWired[tc.Name])
		}
	}
}

// search_knowledge 的租户作用域：检索 ctx 必须携带调用方租户（与知识库 HTTP 面同口径），
// 裸 ctx 只会命中 default 租户。
func TestSearchKnowledgeTenantScope(t *testing.T) {
	var gotTenant string
	tool := &SearchKnowledgeTool{deps: &ToolDeps{Knowledge: knowledgeSearcherFunc(func(ctx context.Context, query string, filter map[string]interface{}) ([]knowledge.KnowledgeDoc, error) {
		gotTenant = authctx.FromContext(ctx).TenantID
		return nil, nil
	})}}
	if _, err := tool.Execute(context.Background(), map[string]interface{}{"query": "q"}, AgentContext{TenantID: "t1"}); err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if gotTenant != "t1" {
		t.Fatalf("检索 ctx 租户 = %q, want t1", gotTenant)
	}
}

// knowledgeSearcherFunc 函数形态的 KnowledgeSearcher 适配器（测试用）。
type knowledgeSearcherFunc func(ctx context.Context, query string, filter map[string]interface{}) ([]knowledge.KnowledgeDoc, error)

func (f knowledgeSearcherFunc) Retrieve(ctx context.Context, query string, filter map[string]interface{}) ([]knowledge.KnowledgeDoc, error) {
	return f(ctx, query, filter)
}
