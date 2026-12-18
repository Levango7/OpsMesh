// provider.go — cmd/eval 真实 provider 接线（AI_EVAL_ENDPOINT）。
//
// 协议：OpenAI 兼容 `POST {endpoint}/chat/completions`——与 internal/ai/gateway
// providers.go 的 OpenAI wire 完全一致：gateway.CompletionRequest /
// gateway.CompletionResponse 直接 JSON 序列化（tools/tool_calls/usage 全字段
// 透传），vLLM / Ollama OpenAI 端点 / 各云厂商兼容网关均可直连。
//
// 安全出网（任务裁决：优先 SSRF-safe egress，禁止裸 http.Get/DefaultClient）：
// 走 internal/egress——构造期 ValidateURL（协议白名单 + DNS 逐 IP 校验）+
// egress.NewClient（DialContext 建连时逐 IP 复检抗 rebinding、每跳重定向复检、
// Client.Timeout 兜底、Proxy 恒 nil）。allowPrivate 默认 false（安全基线）；
// 内网推理网关（vLLM/Ollama）用 AI_EVAL_ALLOW_PRIVATE=true 显式放行私网/环回，
// 链路本地/云元数据/0.0.0.0/8 恒拒（IsRestrictedEvenWhenAllowed，开关不可越过）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/ai/eval"
	gateway "github.com/Levango7/OpsMesh/internal/ai/gateway"
	"github.com/Levango7/OpsMesh/internal/egress"
)

// endpointTimeout 单次补全超时（与 internal/ai/gateway OpenAIProvider 的 120s 对齐：
// 工具调用类补全在慢模型上可达分钟级；CLI 侧由 Client.Timeout 兜底防黑洞挂起）。
const endpointTimeout = 120 * time.Second

// newEndpointComplete 构造走真实模型网关的 eval.CompleteFn。
//
// 入参契约：
//   - endpoint：AI_EVAL_ENDPOINT，OpenAI 兼容网关 base URL（如 https://llm.corp/v1）；
//     必须是绝对 http/https URL 且不得内嵌 userinfo（与 gateway
//     validateProviderBaseURL 同规则），并通过 egress.ValidateURL 的 SSRF 基线；
//   - apiKey：AI_EVAL_API_KEY，可空（本地/私网推理通常无鉴权；非空时带
//     Authorization: Bearer，与 OpenAIProvider 同口径）；
//   - model：AI_EVAL_MODEL / --model，评估请求未带 model 时的兜底
//     （OpenAI 兼容服务端普遍要求非空 model）；
//   - allowPrivate：AI_EVAL_ALLOW_PRIVATE，true 时放行私网/环回（内网网关场景）。
//
// 返回 error 的情形（main 以 exit 2 呈现，绝不静默降级为 mock——防"假绿"）：
// endpoint 为空 / 非法 URL / SSRF 防线拒绝。
func newEndpointComplete(endpoint, apiKey, model string, allowPrivate bool) (eval.CompleteFn, error) {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		return nil, errors.New("eval: AI_EVAL_ENDPOINT is empty; 真实评估需要模型网关地址，未配置时请使用 --selftest")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, fmt.Errorf("eval: AI_EVAL_ENDPOINT %q 必须是绝对 http/https URL 且不带 userinfo", endpoint)
	}
	// 构造期 SSRF 基线（"保存时刻"校验；抗 rebinding 由 egress client 的
	// DialContext 建连复检兜底，二者缺一不可——见 egress.ValidateURL 注释）。
	if err := egress.ValidateURL(endpoint, allowPrivate); err != nil {
		return nil, fmt.Errorf("eval: AI_EVAL_ENDPOINT 被 SSRF 防线拒绝: %w", err)
	}
	client := egress.NewClient(endpointTimeout, allowPrivate)
	return func(ctx context.Context, req gateway.CompletionRequest) (*gateway.CompletionResponse, error) {
		if req.Model == "" {
			req.Model = model
		}
		body, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("eval: marshal completion request: %w", err)
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/chat/completions", bytes.NewReader(body)) // #nosec G704 -- endpoint is operator config (AI_EVAL_ENDPOINT) validated at construction (http/https, no userinfo, egress SSRF baseline); never request-controlled.
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := client.Do(httpReq) // #nosec G704 -- request URL built from validated operator-config endpoint; egress client re-checks every dial/redirect.
		if err != nil {
			return nil, fmt.Errorf("eval: endpoint request failed: %w", err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // 8MiB 上限：评估响应不会更大，防异常端点撑爆内存
		if err != nil {
			return nil, fmt.Errorf("eval: read endpoint response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			// 截断错误体（防超长响应刷屏），保留排障所需的首段。
			snippet := string(data)
			if len(snippet) > 512 {
				snippet = snippet[:512]
			}
			return nil, fmt.Errorf("eval: endpoint returned HTTP %d: %s", resp.StatusCode, snippet)
		}
		var result gateway.CompletionResponse
		if err := json.Unmarshal(data, &result); err != nil {
			return nil, fmt.Errorf("eval: decode endpoint response: %w", err)
		}
		if len(result.Choices) == 0 {
			return nil, errors.New("eval: endpoint response has no choices")
		}
		return &result, nil
	}, nil
}

// envOr 读环境变量，空值回退 fallback（--model 缺省值用）。
func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
