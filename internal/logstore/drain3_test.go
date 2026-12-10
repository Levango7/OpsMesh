package logstore

import (
	"reflect"
	"testing"
)

// TestDrain3EmptyInput 守护：空输入不产生模板。
func TestDrain3EmptyInput(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
	}{
		{"nil", nil},
		{"empty", []string{}},
		{"blank", []string{""}},
		{"spaces", []string{"   "}},
		{"tabs", []string{"\t"}},
		{"mixed blank", []string{"", "   ", "\t", "  \t  "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseDrain3Templates(tt.lines, Drain3Config{})
			if len(got) != 0 {
				t.Fatalf("want 0 templates, got %d: %#v", len(got), got)
			}
		})
	}
	// Parse 单行空输入同样不产生模板。
	p := NewDrain3Parser(Drain3Config{})
	for _, line := range []string{"", "   ", "\t"} {
		if _, ok := p.Parse(line); ok {
			t.Fatalf("Parse(%q) must not yield a template", line)
		}
	}
}

// TestDrain3SingleLine 守护：单条日志生成一个模板。
func TestDrain3SingleLine(t *testing.T) {
	got := ParseDrain3Templates([]string{"User alice login from 10.0.0.1"}, Drain3Config{})
	if len(got) != 1 {
		t.Fatalf("want 1 template, got %d", len(got))
	}
	want := "User alice login from <*>"
	// 注意：单条日志不会把非数值 token 变为 <*>——通配符只来自
	// 数值归一化或与同类日志合并后的差异位。
	if got[0].Text != want {
		t.Fatalf("Text=%q, want %q", got[0].Text, want)
	}
	if got[0].Count != 1 {
		t.Fatalf("Count=%d, want 1", got[0].Count)
	}
}

// TestDrain3SameTemplateMultipleLines 守护：多条同模板日志
// 聚为一个模板，计数累加。
func TestDrain3SameTemplateMultipleLines(t *testing.T) {
	// 用户名/地址均为数值 token，归一化后路径相同，
	// 差异位在深度之外，由相似度比较聚类。
	lines := []string{
		"User 1001 login from 10.0.0.1",
		"User 1002 login from 192.168.1.2",
		"User 1003 login from 172.16.0.3",
	}
	got := ParseDrain3Templates(lines, Drain3Config{})
	if len(got) != 1 {
		t.Fatalf("want 1 template, got %d: %#v", len(got), got)
	}
	if got[0].Text != "User <*> login from <*>" {
		t.Fatalf("Text=%q", got[0].Text)
	}
	if got[0].Count != 3 {
		t.Fatalf("Count=%d, want 3", got[0].Count)
	}
	// 逐条 Parse 时 Count 依次递增。
	p := NewDrain3Parser(Drain3Config{})
	for i, line := range lines {
		tpl, ok := p.Parse(line)
		if !ok {
			t.Fatalf("Parse(%q) ok=false", line)
		}
		if tpl.Count != i+1 {
			t.Fatalf("Parse[%d].Count=%d, want %d", i, tpl.Count, i+1)
		}
	}
}

// TestDrain3VariableTokenNormalization 守护：数值/变量 token
// 归一化为 <*>，含字母的 token 保留原样。
func TestDrain3VariableTokenNormalization(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{"pure number", "retry 3 times", "retry <*> times"},
		{"ip address", "from 10.0.0.1", "from <*>"},
		{"date time", "2023-01-01 10:00:00 ERROR", "<*> <*> ERROR"},
		{"hex literal", "req 0x1F handled", "req <*> handled"},
		{"duration", "elapsed 00:01:23", "elapsed <*>"},
		{"version keeps letters", "version v1.2.3 on db01", "version v1.2.3 on db01"},
		{"unit keeps letters", "timeout after 3000ms", "timeout after 3000ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseDrain3Templates([]string{tt.line}, Drain3Config{})
			if len(got) != 1 {
				t.Fatalf("want 1 template, got %d", len(got))
			}
			if got[0].Text != tt.want {
				t.Fatalf("Text=%q, want %q", got[0].Text, tt.want)
			}
		})
	}
}

// TestDrain3SimilarityThresholdBoundary 守护：相似度阈值边界
// （>= 阈值并入，严格低于阈值另立模板）。
func TestDrain3SimilarityThresholdBoundary(t *testing.T) {
	tests := []struct {
		name      string
		threshold float64
		lines     []string
		wantText  string
		wantCnt   int
		wantNum   int
	}{
		{
			name:      "sim 0.75 merges at threshold 0.75",
			threshold: 0.75,
			lines:     []string{"A B C D", "A B C E"},
			wantText:  "A B C <*>",
			wantCnt:   2,
			wantNum:   1,
		},
		{
			name:      "sim 0.75 splits at threshold 0.80",
			threshold: 0.80,
			lines:     []string{"A B C D", "A B C E"},
			wantNum:   2,
		},
		{
			name:      "identical lines merge at threshold 1.0",
			threshold: 1.0,
			lines:     []string{"A B C D", "A B C D"},
			wantText:  "A B C D",
			wantCnt:   2,
			wantNum:   1,
		},
		{
			name:      "sim 0.75 splits at threshold 0.99",
			threshold: 0.99,
			lines:     []string{"A B C D", "A B C E"},
			wantNum:   2,
		},
		{
			// 差异位在深度（3）之外，相似度 3/6 = 0.5 恰好达标。
			name:      "sim 0.5 merges at threshold 0.5",
			threshold: 0.5,
			lines:     []string{"A B C D E F", "A B C X Y Z"},
			wantText:  "A B C <*> <*> <*>",
			wantCnt:   2,
			wantNum:   1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 深度取 3，使差异位（第 4 个 token）落在树索引之外，
			// 由相似度比较而非路径分歧决定聚类。
			got := ParseDrain3Templates(tt.lines, Drain3Config{Depth: 3, Threshold: tt.threshold})
			if len(got) != tt.wantNum {
				t.Fatalf("templates=%d, want %d: %#v", len(got), tt.wantNum, got)
			}
			if tt.wantNum == 1 {
				if got[0].Text != tt.wantText {
					t.Fatalf("Text=%q, want %q", got[0].Text, tt.wantText)
				}
				if got[0].Count != tt.wantCnt {
					t.Fatalf("Count=%d, want %d", got[0].Count, tt.wantCnt)
				}
			}
		})
	}
}

// TestDrain3FixedDepthTree 守护：固定深度解析树语义——
// 前 depth 个 token 决定路径；前缀在深度内分歧的日志
// 即使整体相似度高也分属不同模板。
func TestDrain3FixedDepthTree(t *testing.T) {
	cfg := Drain3Config{Depth: 4, Threshold: 0.5}
	// 前 4 token 相同 → 同路径 → 聚类。
	got := ParseDrain3Templates([]string{"A B C D x", "A B C D y"}, cfg)
	if len(got) != 1 || got[0].Text != "A B C D <*>" || got[0].Count != 2 {
		t.Fatalf("want 1 merged template, got %#v", got)
	}
	// 第 4 个 token 分歧（前 depth 个内）→ 不同路径 → 不聚类。
	got = ParseDrain3Templates([]string{"A B C D x", "A B C Z x"}, cfg)
	if len(got) != 2 {
		t.Fatalf("want 2 templates, got %d: %#v", len(got), got)
	}
}

// TestDrain3DifferentLengthsNotMerged 守护：token 长度不同的
// 日志不互相聚类（相似度为 0）。
func TestDrain3DifferentLengthsNotMerged(t *testing.T) {
	got := ParseDrain3Templates([]string{"A B C", "A B C D"}, Drain3Config{})
	if len(got) != 2 {
		t.Fatalf("want 2 templates, got %d: %#v", len(got), got)
	}
}

// TestDrain3Determinism 守护：同一输入恒得同一输出（含模板 ID）。
func TestDrain3Determinism(t *testing.T) {
	lines := []string{
		"User 1001 login from 10.0.0.1",
		"User 1002 login from 192.168.1.2",
		"disk full on /dev/sda1",
		"disk full on /dev/sdb2",
	}
	// 深度取 3，差异位（第 4 个 token）由相似度比较聚类。
	cfg := Drain3Config{Depth: 3, Threshold: 0.5}
	first := ParseDrain3Templates(lines, cfg)
	second := ParseDrain3Templates(lines, cfg)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("ParseDrain3Templates not deterministic:\nfirst=%#v\nsecond=%#v", first, second)
	}
	// 两个独立解析器实例结果一致。
	p1, p2 := NewDrain3Parser(cfg), NewDrain3Parser(cfg)
	for _, line := range lines {
		p1.Parse(line)
		p2.Parse(line)
	}
	if !reflect.DeepEqual(p1.Templates(), p2.Templates()) {
		t.Fatalf("independent parsers diverge:\np1=%#v\np2=%#v", p1.Templates(), p2.Templates())
	}
	// 模板文本确定则 ID 确定：同一演化过程在独立解析器上
	// 得到同一 ID（合并改变模板文本，故合并后 ID 与合并前不同）。
	p := NewDrain3Parser(cfg)
	tpl1, ok := p.Parse("disk full on /dev/sda1")
	if !ok {
		t.Fatal("first Parse ok=false")
	}
	if tpl1.Text != "disk full on /dev/sda1" {
		t.Fatalf("tpl1.Text=%q", tpl1.Text)
	}
	tpl2, ok := p.Parse("disk full on /dev/sdb2")
	if !ok {
		t.Fatal("second Parse ok=false")
	}
	if tpl2.Text != "disk full on <*>" {
		t.Fatalf("tpl2.Text=%q, want merged template", tpl2.Text)
	}
	if tpl2.Count != 2 {
		t.Fatalf("Count=%d, want 2", tpl2.Count)
	}
	fresh := NewDrain3Parser(cfg)
	if _, ok := fresh.Parse("disk full on /dev/sda1"); !ok {
		t.Fatal("fresh Parse ok=false")
	}
	freshTpl, ok := fresh.Parse("disk full on /dev/sdb2")
	if !ok {
		t.Fatal("fresh second Parse ok=false")
	}
	if freshTpl.ID != tpl2.ID {
		t.Fatalf("ID not deterministic across parsers: %q vs %q", freshTpl.ID, tpl2.ID)
	}
}

// TestDrain3TemplateIDProperties 守护：模板 ID 为 16 位小写
// 十六进制；不同模板文本得到不同 ID。
func TestDrain3TemplateIDProperties(t *testing.T) {
	got := ParseDrain3Templates([]string{
		"User alice login from 10.0.0.1",
		"disk full on /dev/sda1",
	}, Drain3Config{})
	if len(got) != 2 {
		t.Fatalf("want 2 templates, got %d", len(got))
	}
	seen := map[string]bool{}
	for _, tpl := range got {
		if len(tpl.ID) != 16 {
			t.Fatalf("ID %q not 16 hex chars", tpl.ID)
		}
		for _, c := range tpl.ID {
			if !drainIsHexDigit(c) {
				t.Fatalf("ID %q contains non-hex char %q", tpl.ID, c)
			}
		}
		if seen[tpl.ID] {
			t.Fatalf("duplicate template ID %q", tpl.ID)
		}
		seen[tpl.ID] = true
	}
}

// TestDrain3ConfigDefaults 守护：非法配置回退默认值。
func TestDrain3ConfigDefaults(t *testing.T) {
	tests := []struct {
		name  string
		cfg   Drain3Config
		depth int
		thr   float64
	}{
		{"zero", Drain3Config{}, drain3DefaultDepth, drain3DefaultThreshold},
		{"negative depth", Drain3Config{Depth: -1}, drain3DefaultDepth, drain3DefaultThreshold},
		{"zero threshold", Drain3Config{Threshold: 0}, drain3DefaultDepth, drain3DefaultThreshold},
		{"over threshold", Drain3Config{Threshold: 1.5}, drain3DefaultDepth, drain3DefaultThreshold},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewDrain3Parser(tt.cfg)
			if p.depth != tt.depth {
				t.Fatalf("depth=%d, want %d", p.depth, tt.depth)
			}
			if p.threshold != tt.thr {
				t.Fatalf("threshold=%v, want %v", p.threshold, tt.thr)
			}
		})
	}
}
