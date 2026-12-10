package alertengine

import (
	"strings"
	"time"
)

// SimilarDeduplicator 相似度告警去重器（AI-02 降噪的相似度部分）。
//
// 为什么有这个文件：Aggregator 按标签精确分组、Deduplicator
// （notify 包）按消息指纹精确 hash 去重，二者都无法捕捉
// 「标题相近、仅时间戳或个别字段不同」的近似重复告警。
// 本去重器在告警引擎层补上相似度维度：同一来源的近似告警
// 在时间窗内只放行第一条，其余判为重复。
//
// 纯函数组件，无 I/O、无全局状态；并发由调用方保证（或外部加锁）。

// similarDedupDefaultWindow 默认去重时间窗。
const similarDedupDefaultWindow = 5 * time.Minute

// similarDedupDefaultThreshold 默认相似度阈值（Jaccard，[0,1]）。
const similarDedupDefaultThreshold = 0.6

// SimilarDeduplicator 相似度去重器。
type SimilarDeduplicator struct {
	window    time.Duration
	threshold float64
	// seen 按归一化签名记录最近放行时刻。签名是归一化后的消息，
	// 相似度比较在签名之间做。
	seen map[string]time.Time
	now  func() time.Time
}

// NewSimilarDeduplicator 构造去重器。
//
//   - window <= 0 时使用默认 5 分钟；
//   - threshold <= 0 或 > 1 时使用默认 0.6。
func NewSimilarDeduplicator(window time.Duration, threshold float64) *SimilarDeduplicator {
	if window <= 0 {
		window = similarDedupDefaultWindow
	}
	if threshold <= 0 || threshold > 1 {
		threshold = similarDedupDefaultThreshold
	}
	return &SimilarDeduplicator{
		window:    window,
		threshold: threshold,
		seen:      make(map[string]time.Time),
		now:       time.Now,
	}
}

// normalizeMessage 归一化告警消息：转小写、只保留字母数字与空格、
// 折叠连续空白。归一化消除大小写、标点与空白差异，使「CPU 使用率
// 过高」与「cpu 使用率 过高！」判为同一签名。
func normalizeMessage(msg string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(msg) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// tokenSet 把归一化消息切成词集合。
func tokenSet(normalized string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, w := range strings.Fields(normalized) {
		set[w] = struct{}{}
	}
	return set
}

// jaccard 计算两词集合的 Jaccard 相似度。两边都为空时返回 1
// （视为相同，避免空消息误判为不重复）。
func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for w := range a {
		if _, ok := b[w]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// IsDuplicate 判断事件是否与时间窗内已放行的某条告警相似。
//
// 相似（Jaccard >= threshold）返回 true（视为重复，不放行）；
// 否则记录该事件签名并返回 false（放行）。
//
// 行为约定：
//   - nil 事件返回 false（不放行也不记录）；
//   - 窗口外（超过 window 未再出现）的旧签名被清理后，新事件
//     重新放行——去重是「窗口内」语义，不是永久去重；
//   - 相同签名重复出现会刷新其放行时刻（滑动窗口）。
func (d *SimilarDeduplicator) IsDuplicate(ev *AlertEvent) bool {
	if ev == nil {
		return false
	}
	now := d.now()
	sig := normalizeMessage(ev.Message)

	// 清理过期签名，避免无限增长。
	for k, t := range d.seen {
		if now.Sub(t) > d.window {
			delete(d.seen, k)
		}
	}

	target := tokenSet(sig)
	for k, t := range d.seen {
		if now.Sub(t) > d.window {
			continue
		}
		if jaccard(target, tokenSet(k)) >= d.threshold {
			// 相似：刷新命中签名的放行时刻（滑动窗口），判重复。
			d.seen[k] = now
			return true
		}
	}
	d.seen[sig] = now
	return false
}

// Dedupe 批量去重：返回与输入等长的布尔切片，true 表示对应
// 事件判为重复（不放行）。顺序敏感——按输入顺序先放行者
// 优先，后续相似者判重。
func (d *SimilarDeduplicator) Dedupe(events []*AlertEvent) []bool {
	out := make([]bool, len(events))
	for i, ev := range events {
		out[i] = d.IsDuplicate(ev)
	}
	return out
}
