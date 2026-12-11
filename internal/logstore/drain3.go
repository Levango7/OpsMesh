package logstore

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// Drain3 日志模板解析（AI-10 Phase 3 规划项的算法核）。
//
// 为什么有这个文件：AI-10 日志智能分析需要把海量原始日志行
// 在线聚类为少量模板（如 "User <*> login from <*>"），供后续
// 异常模板提取 / 日志分类 / RCA 关联使用。本文件实现 Drain3
// 的纯函数算法核：固定深度解析树 + token 序列相似度阈值。
//
// 纯函数组件：无 I/O、无全局状态、无外部依赖；同一输入恒得
// 同一输出（含模板 ID）。并发由调用方保证（或外部加锁）。

const (
	// drain3DefaultDepth 解析树固定深度（与 Drain3 原实现默认一致）。
	drain3DefaultDepth = 4
	// drain3DefaultThreshold 相似度阈值（[0,1]）：token 匹配率
	// >= 阈值才并入已有模板。
	drain3DefaultThreshold = 0.5
	// drain3Wildcard 模板中可变位置的占位符，也是数值/变量 token
	// 归一化后的形态。
	drain3Wildcard = "<*>"
)

// Drain3Config 解析器配置。
type Drain3Config struct {
	// Depth 解析树深度（>0；<=0 取默认 4）。
	Depth int
	// Threshold 相似度阈值（(0,1]；<=0 或 >1 取默认 0.5）。
	Threshold float64
}

// Drain3Template 是一条日志模板。
type Drain3Template struct {
	// ID 模板 ID：模板文本的 FNV-1a 64 位哈希（16 字符小写
	// 十六进制），跨运行/跨平台确定。
	ID string
	// Text 模板文本，可变位置为 <*>，如 "User <*> login from <*>"。
	Text string
	// Count 归入该模板的日志条数。
	Count int
}

// Drain3Parser 固定深度解析树 + 相似度阈值的 Drain3 解析器。
//
// 解析器持有在线聚类状态（解析树 + 模板簇）。它本身无 I/O、
// 无全局状态；多 goroutine 共享时由调用方加锁。
type Drain3Parser struct {
	depth     int
	threshold float64
	root      *drainNode
	// clusters 按模板创建顺序保存所有簇，Templates() 据此返回。
	clusters []*drainCluster
}

// NewDrain3Parser 构造解析器。
//
//   - Depth <= 0 时使用默认 4；
//   - Threshold <= 0 或 > 1 时使用默认 0.5。
func NewDrain3Parser(cfg Drain3Config) *Drain3Parser {
	depth := cfg.Depth
	if depth <= 0 {
		depth = drain3DefaultDepth
	}
	threshold := cfg.Threshold
	if threshold <= 0 || threshold > 1 {
		threshold = drain3DefaultThreshold
	}
	return &Drain3Parser{
		depth:     depth,
		threshold: threshold,
		root:      &drainNode{children: map[string]*drainNode{}},
	}
}

// drainNode 解析树节点：第 i 层按第 i 个 token 索引子节点。
// 叶节点（到达深度上限或日志 token 提前耗尽）持有模板簇。
type drainNode struct {
	children map[string]*drainNode
	clusters []*drainCluster
}

// drainCluster 一个模板簇：模板 token 序列 + 归入条数。
// 可变位置为 drain3Wildcard。
type drainCluster struct {
	tokens []string
	count  int
}

// Parse 解析单条原始日志行，返回其模板（含模板 ID 与计数）。
//
// ok=false 表示该行无有效 token（空行/纯空白），不产生模板。
//
// 行为约定：
//   - 命中已有模板簇时返回合并后的模板快照（Count 已含本条）；
//   - 未命中时新建模板簇并返回；
//   - 模板文本由 token 以单空格拼接，可变位置为 <*>。
func (p *Drain3Parser) Parse(line string) (Drain3Template, bool) {
	tokens := drainTokenize(line)
	if len(tokens) == 0 {
		return Drain3Template{}, false
	}
	node := p.treeWalk(tokens)
	c := p.mergeOrAdd(node, tokens)
	return Drain3Template{
		ID:    drainTemplateID(c.tokens),
		Text:  strings.Join(c.tokens, " "),
		Count: c.count,
	}, true
}

// Templates 返回当前所有模板（按创建顺序）。
// 返回副本：调用方修改不影响解析器内部状态。
func (p *Drain3Parser) Templates() []Drain3Template {
	out := make([]Drain3Template, 0, len(p.clusters))
	for _, c := range p.clusters {
		out = append(out, Drain3Template{
			ID:    drainTemplateID(c.tokens),
			Text:  strings.Join(c.tokens, " "),
			Count: c.count,
		})
	}
	return out
}

// treeWalk 沿解析树下行：每层优先精确 token 匹配，其次 <*> 子节点；
// 均无则提前停止（返回当前节点）。下行深度固定为 p.depth 层，
// 日志 token 提前耗尽时同样停止。
func (p *Drain3Parser) treeWalk(tokens []string) *drainNode {
	node := p.root
	for i := 0; i < len(tokens) && i < p.depth; i++ {
		next, ok := node.children[tokens[i]]
		if !ok {
			next, ok = node.children[drain3Wildcard]
		}
		if !ok {
			break
		}
		node = next
	}
	return node
}

// mergeOrAdd 在节点簇中找最佳匹配：等长且 token 匹配率 >= 阈值。
// 命中则并入（差异位置归一化为 <*>，Count+1）；未命中则新建簇。
func (p *Drain3Parser) mergeOrAdd(node *drainNode, tokens []string) *drainCluster {
	best := -1
	bestSim := 0.0
	for i, c := range node.clusters {
		if len(c.tokens) != len(tokens) {
			continue
		}
		sim := drainSimilarity(c.tokens, tokens)
		if sim >= p.threshold && sim > bestSim {
			best = i
			bestSim = sim
		}
	}
	if best >= 0 {
		c := node.clusters[best]
		for i, tok := range tokens {
			if c.tokens[i] != tok {
				c.tokens[i] = drain3Wildcard
			}
		}
		c.count++
		return c
	}
	return p.addSeqToTree(tokens)
}

// addSeqToTree 为新模板创建解析树路径并挂载模板簇：
// 从根按前 depth 个 token 逐层下行，已存在的层复用，
// 缺失的层新建。路径与 treeWalk 的下行规则一致，
// 保证后续同类日志能沿同一路径找到该簇。
func (p *Drain3Parser) addSeqToTree(tokens []string) *drainCluster {
	node := p.root
	for i := 0; i < len(tokens) && i < p.depth; i++ {
		child, ok := node.children[tokens[i]]
		if !ok {
			child = &drainNode{children: map[string]*drainNode{}}
			node.children[tokens[i]] = child
		}
		node = child
	}
	c := &drainCluster{tokens: append([]string(nil), tokens...), count: 1}
	node.clusters = append(node.clusters, c)
	p.clusters = append(p.clusters, c)
	return c
}

// ParseDrain3Templates 纯函数入口：输入原始日志行，输出模板列表
// （按模板创建顺序）。同一输入（含顺序）恒得同一输出，无 I/O、
// 无全局状态。空行/纯空白行被跳过。
func ParseDrain3Templates(lines []string, cfg Drain3Config) []Drain3Template {
	p := NewDrain3Parser(cfg)
	for _, line := range lines {
		p.Parse(line)
	}
	return p.Templates()
}

// drainTokenize 切分并归一化：按空白切词，数值/变量 token 归一化为 <*>。
func drainTokenize(line string) []string {
	fields := strings.Fields(line)
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		if drainIsVariable(f) {
			tokens = append(tokens, drain3Wildcard)
		} else {
			tokens = append(tokens, f)
		}
	}
	return tokens
}

// drainIsVariable 判定 token 是否为可变参数（数值/时间/IP/十六进制等），
// 解析时归一化为 <*>。规则：
//   - 十六进制字面量（0x1F / 0XFF）→ 可变；
//   - 仅由数字与数值分隔符（. : - / , +）组成且至少含一个数字
//     （时间 10:23:45、IP 10.0.0.1、日期 2023-01-01、纯数字 404）→ 可变；
//   - 含字母或其他字符（v1.2.3、db01、3000ms）→ 不归一化。
func drainIsVariable(tok string) bool {
	if tok == "" {
		return false
	}
	if strings.HasPrefix(tok, "0x") || strings.HasPrefix(tok, "0X") {
		hexPart := tok[2:]
		if hexPart == "" {
			return false
		}
		for _, r := range hexPart {
			if !drainIsHexDigit(r) {
				return false
			}
		}
		return true
	}
	hasDigit := false
	for _, r := range tok {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '.' || r == ':' || r == '-' || r == '/' || r == ',' || r == '+':
			// 数值分隔符。
		default:
			return false
		}
	}
	return hasDigit
}

// drainIsHexDigit 判定十六进制数字字符。
func drainIsHexDigit(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
}

// drainSimilarity 计算两等长 token 序列的相似度（匹配位置数 / 长度）。
// 模板侧 <*> 视为通配，匹配任意 token。长度不等时返回 0。
func drainSimilarity(tpl, log []string) float64 {
	if len(tpl) != len(log) || len(tpl) == 0 {
		return 0
	}
	match := 0
	for i, tk := range tpl {
		if tk == drain3Wildcard || tk == log[i] {
			match++
		}
	}
	return float64(match) / float64(len(tpl))
}

// drainTemplateID 由模板 token 序列派生确定性模板 ID：
// 模板文本的 FNV-1a 64 位哈希（16 字符小写十六进制）。
// 同一模板文本在任何运行/平台上得到同一 ID。
func drainTemplateID(tokens []string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(tokens, " ")))
	return fmt.Sprintf("%016x", h.Sum64())
}
