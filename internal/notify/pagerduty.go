// Package notify 通知渠道扩展（PagerDuty 部分）。
//
// 本文件实现 PagerDutyEvents API v2 统一渠道（PagerDutyChannel），
// 与 DingTalk/WeChatWork/Feishu/Slack/Email 实现同一 Channel 接口，
// 由 Notifier 统一调度（去重 + 重试 + 多渠道聚合）。
//
// PagerDuty Events API v2 信封（routing_key / event_action / dedup_key / payload）：
//
//	{
//	  "routing_key": "<集成密钥>",
//	  "event_action": "trigger",
//	  "dedup_key": "<消息指纹>",
//	  "payload": {
//	    "summary":  "告警标题",
//	    "source":   "来源标识",
//	    "severity": "critical|error|warning|info",
//	    "custom_details": { "body": "正文" }
//	  }
//	}
//
// 说明：
//   - 鉴权：Events API v2 通过信封内 routing_key 鉴权，**请求本身无需签名**
//     （不同于钉钉/飞书 webhook 的 HMAC 加签），故本渠道无加签分支。
//   - event_action：Events API v2 字段名（v1 的 event_type 在 v2 已更名为
//     event_action，值仍为 trigger/acknowledge/resolve）。统一渠道的
//     Send 契约只有"发送"语义，故固定为 trigger（创建/更新事故）。
//   - webhookURL 为空或 routingKey 为空时 Send 静默返回 nil（参照 DingTalkChannel 模式）。
package notify

// pagerDutyEventActionTrigger 是 Send 固定使用的事件动作（创建/更新事故）。
const pagerDutyEventActionTrigger = "trigger"

// PagerDutyChannel PagerDuty Events API v2 统一通知渠道。
//
// 字段语义：
//   - webhookURL：PagerDuty Events API v2 端点
//     （https://events.pagerduty.com/v2/enqueue）
//   - routingKey：Events API 集成密钥（信封 routing_key），等同其他渠道的
//     "secret" 角色；空值视为未配置，Send 静默跳过。
type PagerDutyChannel struct {
	webhookURL string // PagerDuty Events API v2 端点
	routingKey string // 集成密钥（Events API v2 鉴权凭据）
}

// NewPagerDutyChannel 构造 PagerDuty 渠道。
// webhookURL 或 routingKey 为空时 Send 直接返回 nil（静默跳过）。
func NewPagerDutyChannel(webhookURL, routingKey string) *PagerDutyChannel {
	return &PagerDutyChannel{webhookURL: webhookURL, routingKey: routingKey}
}

// Send 推送 PagerDuty Events API v2 trigger 事件。
// webhookURL 为空、routingKey 为空或 msg 为 nil 时静默返回 nil。
//
// 去重：dedup_key 取消息指纹（见 dedup.go messageHash），相同告警在
// PagerDuty 侧按 dedup_key 归并为同一事故，避免通知风暴。
func (c *PagerDutyChannel) Send(msg *Message) error {
	if c.webhookURL == "" || c.routingKey == "" || msg == nil {
		return nil
	}
	envelope := c.buildEnvelope(msg)
	return postJSON(c.webhookURL, envelope)
}

// buildEnvelope 构造 Events API v2 信封。
//
// 字段映射：
//   - routing_key：渠道集成密钥
//   - event_action：固定 trigger（Send 契约只有发送语义）
//   - dedup_key：消息指纹（Title/Body/Format/Severity/Source 的 SHA-256）
//   - payload.summary：msg.Title（空=OpsMesh 通知）
//   - payload.source：msg.Source（空=OpsMesh）
//   - payload.severity：按 PagerDuty 枚举映射（见 pagerDutySeverity）
//   - payload.custom_details.body：msg.Body（空则省略该键）
func (c *PagerDutyChannel) buildEnvelope(msg *Message) *pagerDutyEvent {
	summary := msg.Title
	if summary == "" {
		summary = "OpsMesh 通知"
	}
	source := msg.Source
	if source == "" {
		source = "OpsMesh"
	}
	payload := &pagerDutyPayload{
		Summary:  summary,
		Source:   source,
		Severity: pagerDutySeverity(msg.Severity),
	}
	if msg.Body != "" {
		payload.CustomDetails = map[string]interface{}{"body": msg.Body}
	}
	return &pagerDutyEvent{
		RoutingKey:  c.routingKey,
		EventAction: pagerDutyEventActionTrigger,
		DedupKey:    messageHash(msg),
		Payload:     payload,
	}
}

// pagerDutyEvent Events API v2 请求信封。
//
// 字段说明：
//   - RoutingKey：集成密钥（鉴权凭据，必填）
//   - EventAction：trigger / acknowledge / resolve（本渠道固定 trigger）
//   - DedupKey：去重键（相同值的事故归并为同一 incident）
//   - Payload：事件负载
type pagerDutyEvent struct {
	RoutingKey  string            `json:"routing_key"`
	EventAction string            `json:"event_action"`
	DedupKey    string            `json:"dedup_key,omitempty"`
	Payload     *pagerDutyPayload `json:"payload"`
}

// pagerDutyPayload Events API v2 负载。
//
// Severity 带 omitempty：空字符串是非法枚举值，序列化成 "" 会被真实端点
// 判 400——空字符串比缺字段更糟，故宁可不发该键（与 alert-svc 的
// EventPayload 同一口径）。
type pagerDutyPayload struct {
	Summary       string                 `json:"summary"`
	Source        string                 `json:"source"`
	Severity      string                 `json:"severity,omitempty"`
	CustomDetails map[string]interface{} `json:"custom_details,omitempty"`
}

// pagerDutySeverity 将通用级别映射为 PagerDuty severity 枚举。
//
// 映射规则（与 alert-svc mapSeverity 同一口径）：
//   - critical/error/warning/info 原样透传
//   - 空=info（遵循 Message 字段语义"空=info"）
//   - 其他未知值=warning（PagerDuty 默认级别，防御性兜底）
func pagerDutySeverity(severity string) string {
	switch severity {
	case "critical", "error", "warning", "info":
		return severity
	case "":
		return "info"
	default:
		return "warning"
	}
}

// 确保 PagerDutyChannel 满足 Channel 接口（编译期契约检查）。
var _ Channel = (*PagerDutyChannel)(nil)
