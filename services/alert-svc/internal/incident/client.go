// Package incident 把 alert-svc 触发的告警转发到 incident-svc 的 ingest 端点。
//
// 背景：alert-svc（规则引擎 + 通知）与 incident-svc（事件聚合 + 响应指标）此前是
// 两座互不相连的孤岛——告警只在 alert-svc 落库并经 PagerDuty 外发，incident-svc
// 永远收不到，于是事件面/MTTD/MTTR 全空。本包把两者接成一条链：
//
//	alert-svc Evaluate ⇒ 触发告警 ⇒ POST incident-svc /api/v1/alerts/ingest
//
// 契约对齐 incident-svc/internal/handler.handleAlertIngest：
//   - 请求体是 incident models.Alert 的 JSON；
//   - 租户由请求体 tenant_id 携带（缺失时上游会回退网关注入的 X-Tenant-ID，都没有则 400）。
//     这里两者都带：body 带 tenant_id，同时补 X-Tenant-ID 头，双保险且不产生无主数据。
//
// 该转发是**尽力而为**的旁路：失败只记指标/日志，绝不能让告警评估本身失败，
// 否则 incident-svc 抖动会反噬告警主链（与 PagerDuty 外发失败同一处理原则）。
package incident

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/services/alert-svc/internal/store"
)

const ingestPath = "/api/v1/alerts/ingest"

// Client 是 incident-svc append-only 的告警 ingest 客户端。
type Client struct {
	baseURL string
	hc      *http.Client
}

// NewClient 构造客户端；baseURL 形如 http://incident-svc:8104。
func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		hc:      &http.Client{Timeout: timeout},
	}
}

// ingestAlert 是 incident models.Alert 的线上 JSON 形状（只取本转发用到的字段）。
type ingestAlert struct {
	ID        string            `json:"id"`
	TenantID  string            `json:"tenant_id"`
	Source    string            `json:"source"`
	DeviceID  string            `json:"device_id"`
	Severity  string            `json:"severity"`
	Message   string            `json:"message"`
	Metric    string            `json:"metric"`
	Timestamp time.Time         `json:"timestamp"`
	Labels    map[string]string `json:"labels"`
}

// IngestAlert 把一条已落库的告警转发给 incident-svc。
func (c *Client) IngestAlert(ctx context.Context, a *store.Alert) error {
	if a == nil {
		return fmt.Errorf("nil alert")
	}
	labels := map[string]string{}
	if a.RuleID != "" {
		labels["rule_id"] = a.RuleID
	}
	payload := ingestAlert{
		ID:        a.AlertID,
		TenantID:  a.TenantID,
		Source:    "alert-svc",
		DeviceID:  a.DeviceID,
		Severity:  mapSeverity(a.Severity),
		Message:   a.Message,
		Metric:    a.Metric,
		Timestamp: a.CreatedAt,
		Labels:    labels,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal alert: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+ingestPath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if a.TenantID != "" {
		req.Header.Set("X-Tenant-ID", a.TenantID)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("post ingest: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		if readErr != nil {
			snippet = nil
		}
		return fmt.Errorf("ingest rejected: status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	// 排空响应体以便连接复用；排空失败不影响本次 ingest 结果。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) //nolint:errcheck // 尽力而为的排空
	return nil
}

// mapSeverity 把 alert-svc 的严重度字符串映射到 incident-svc 的枚举
// （critical/high/medium/low/info）。未知值收敛到 medium，避免把非法枚举发过去。
func mapSeverity(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "fatal":
		return "critical"
	case "high", "error":
		return "high"
	case "warning", "warn", "medium":
		return "medium"
	case "low":
		return "low"
	case "info", "debug":
		return "info"
	default:
		return "medium"
	}
}
