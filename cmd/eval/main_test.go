// main_test.go — cmd/eval 真实 provider 接线（AI_EVAL_ENDPOINT）的最小 httptest 锚。
//
// 覆盖：
//   - 真实模式端到端：httptest 假网关（OpenAI 兼容 /chat/completions）→
//     newEndpointComplete → eval 管线全跑，报告与请求形状（路径/模型/鉴权头）断言；
//   - SSRF 防线：构造期拒绝非 http(s) URL、云元数据地址（allowPrivate 也恒拒）；
//   - endpoint 缺失/非法：显式报错（绝不静默降级为 mock——防"假绿"）；
//   - 非 200 / 空 choices：错误透出。
//
// httptest 监听 127.0.0.1：测试用 allowPrivate=true 构造（egress 语义=放行私网
// 与环回，链路本地/元数据仍恒拒），与生产默认 false（恒拒私网）在测试中显式区分。
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Levango7/OpsMesh/internal/ai/eval"
	gateway "github.com/Levango7/OpsMesh/internal/ai/gateway"
)

// miniCaseSet 最小评估集：1 条工具命中 + 要点覆盖样本。
func miniCaseSet() eval.CaseSet {
	return eval.CaseSet{
		Version: "test-v1",
		Cases: []eval.Case{
			{
				ID:           "case-1",
				Category:     "nlquery",
				Input:        "device-1 现在的 CPU 使用率是多少？",
				ExpectTools:  []string{"query_metrics"},
				ExpectPoints: []string{"cpu"},
			},
		},
	}
}

// openAIReply 构造 OpenAI 兼容响应体（choices[0].message + tool_calls）。
func openAIReply(content string, tools ...string) string {
	tcs := make([]map[string]any, 0, len(tools))
	for i, name := range tools {
		tcs = append(tcs, map[string]any{
			"id":   "call-" + name,
			"type": "function",
			"function": map[string]any{
				"name":      name,
				"arguments": "{}",
			},
			"index": i,
		})
	}
	body := map[string]any{
		"id":     "chatcmpl-test",
		"object": "chat.completion",
		"model":  "served-model",
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
				// 本仓 gateway 的 wire 契约：tool_calls 在 choice 层
				// （gateway.Choice.ToolCalls，providers.go 同款），非标准 OpenAI 的
				// message 层——Message 结构体无该字段，放错位置会被静默丢弃。
				"tool_calls":    tcs,
				"finish_reason": "stop",
			},
		},
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// TestEndpointComplete_RealEvalRoundTrip 真实模式端到端：
// 假网关返回与期望一致的工具/要点 → 评估 100% 通过；
// 请求形状（路径 /chat/completions、model 兜底、Bearer 头）被网关侧捕获断言。
func TestEndpointComplete_RealEvalRoundTrip(t *testing.T) {
	var gotPath, gotAuth, gotModel, gotInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req gateway.CompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("网关侧解码请求失败: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		gotModel = req.Model
		if len(req.Messages) > 0 {
			gotInput = req.Messages[len(req.Messages)-1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(openAIReply("CPU 使用率 87%", "query_metrics")))
	}))
	defer srv.Close()

	complete, err := newEndpointComplete(srv.URL, "test-key", "eval-model", true)
	if err != nil {
		t.Fatalf("构造 provider: %v", err)
	}
	ev, err := eval.New(complete, eval.Options{})
	if err != nil {
		t.Fatalf("eval.New: %v", err)
	}
	rep, err := ev.Run(context.Background(), miniCaseSet())
	if err != nil {
		t.Fatalf("eval.Run: %v", err)
	}
	if rep.Passed != 1 || rep.Accuracy < 0.99 {
		t.Fatalf("真实评估应 100%% 通过: passed=%d accuracy=%.2f results=%+v", rep.Passed, rep.Accuracy, rep.Results)
	}
	if gotPath != "/chat/completions" {
		t.Errorf("请求路径 = %q, want /chat/completions（OpenAI 兼容）", gotPath)
	}
	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", gotAuth)
	}
	if gotModel != "eval-model" {
		t.Errorf("请求 model = %q, want eval-model（CLI 兜底模型名）", gotModel)
	}
	if !strings.Contains(gotInput, "CPU 使用率") {
		t.Errorf("末条消息应携带评估样本输入，got %q", gotInput)
	}
}

// TestEndpointComplete_RequestModelWins 请求自带 model 时不得被 CLI 兜底覆盖。
func TestEndpointComplete_RequestModelWins(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gateway.CompletionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotModel = req.Model
		_, _ = w.Write([]byte(openAIReply("ok")))
	}))
	defer srv.Close()

	complete, err := newEndpointComplete(srv.URL, "", "fallback-model", true)
	if err != nil {
		t.Fatalf("构造 provider: %v", err)
	}
	resp, err := complete(context.Background(), gateway.CompletionRequest{Model: "explicit", Messages: []gateway.Message{{Role: gateway.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "ok" {
		t.Fatalf("响应解析不对: %+v", resp)
	}
	if gotModel != "explicit" {
		t.Errorf("请求自带 model 被覆盖: got %q, want explicit", gotModel)
	}
}

// TestEndpointComplete_RejectsBadEndpoint 构造期校验：非法 URL / 空值显式报错。
func TestEndpointComplete_RejectsBadEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint string
	}{
		{"空值", "  "},
		{"非 http 协议", "ftp://example.com"},
		{"缺 host", "http://"},
		{"带 userinfo", "http://user:pass@example.com/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := newEndpointComplete(tc.endpoint, "", "m", true); err == nil {
				t.Fatalf("endpoint=%q 应报错", tc.endpoint)
			}
		})
	}
}

// TestEndpointComplete_SSFGuardBlocksMetadata 云元数据地址（169.254.169.254）
// 属"任何开关都不放行"段——allowPrivate=true 也必须被 SSRF 防线拒绝。
func TestEndpointComplete_SSFGuardBlocksMetadata(t *testing.T) {
	_, err := newEndpointComplete("http://169.254.169.254/v1", "", "m", true)
	if err == nil {
		t.Fatal("云元数据地址应被 egress SSRF 防线拒绝（allowPrivate 不可越过该段）")
	}
	if !strings.Contains(err.Error(), "SSRF") {
		t.Errorf("错误应指明 SSRF 防线拒绝: %v", err)
	}
}

// TestEndpointComplete_Non200AndEmptyChoices 上游错误/畸形响应显式失败。
func TestEndpointComplete_Non200AndEmptyChoices(t *testing.T) {
	t.Run("HTTP 500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()
		complete, err := newEndpointComplete(srv.URL, "", "m", true)
		if err != nil {
			t.Fatalf("构造 provider: %v", err)
		}
		_, err = complete(context.Background(), gateway.CompletionRequest{Messages: []gateway.Message{{Role: gateway.RoleUser, Content: "hi"}}})
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Fatalf("非 200 应报错并带状态码: %v", err)
		}
	})
	t.Run("空 choices", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"id":"x","choices":[]}`))
		}))
		defer srv.Close()
		complete, err := newEndpointComplete(srv.URL, "", "m", true)
		if err != nil {
			t.Fatalf("构造 provider: %v", err)
		}
		_, err = complete(context.Background(), gateway.CompletionRequest{Messages: []gateway.Message{{Role: gateway.RoleUser, Content: "hi"}}})
		if err == nil || !strings.Contains(err.Error(), "no choices") {
			t.Fatalf("空 choices 应报错: %v", err)
		}
	})
}

// TestSelftestModeUnchanged —— --selftest 默认路径零网络依赖：selftestComplete
// 对未知输入回退空响应（管线自检语义保持不变，本次改动未触碰）。
func TestSelftestModeUnchanged(t *testing.T) {
	set := miniCaseSet()
	complete := selftestComplete(set)
	// 期望输入命中期望答案 → 管线可给满分。
	resp, err := complete(context.Background(), gateway.CompletionRequest{
		Messages: []gateway.Message{{Role: gateway.RoleUser, Content: set.Cases[0].Input}},
	})
	if err != nil {
		t.Fatalf("selftest complete: %v", err)
	}
	if len(resp.Choices) == 0 || len(resp.Choices[0].ToolCalls) != 1 || resp.Choices[0].ToolCalls[0].Function.Name != "query_metrics" {
		t.Fatalf("selftest 应按期望答案构造响应: %+v", resp)
	}
}
