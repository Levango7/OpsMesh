package alertengine

import (
	"reflect"
	"testing"
	"time"
)

// inhibitGenBaseTime 测试用基准触发时刻。
var inhibitGenBaseTime = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// inhibitGenEvent 构造测试告警事件。
func inhibitGenEvent(ruleID, deviceID, severity string, offset time.Duration) *AlertEvent {
	return &AlertEvent{
		RuleID:   ruleID,
		TenantID: "t1",
		DeviceID: deviceID,
		Severity: severity,
		Labels: map[string]string{
			"ruleID":   ruleID,
			"deviceID": deviceID,
			"severity": severity,
		},
		FiredAt: inhibitGenBaseTime.Add(offset),
	}
}

// TestInhibitGenTable 表驱动测试：
// 空序列、无频繁项集、单一抑制关系、多对多、确定性方向。
func TestInhibitGenTable(t *testing.T) {
	defaultCfg := InhibitGenConfig{MinSupport: 0.5, MinConfidence: 0.8}

	cases := []struct {
		name    string
		evs     []*AlertEvent
		cfg     InhibitGenConfig
		want    []InhibitRule
		isEmpty bool
	}{
		{
			name:    "空序列 nil",
			evs:     nil,
			isEmpty: true,
		},
		{
			name:    "空序列 空切片",
			evs:     []*AlertEvent{},
			isEmpty: true,
		},
		{
			name:    "空序列 全部事件可跳过",
			evs:     []*AlertEvent{nil, {RuleID: "r1"}, {DeviceID: "d1"}},
			isEmpty: true,
		},
		{
			name: "无频繁项集 支持度不足",
			evs: []*AlertEvent{
				inhibitGenEvent("host-down", "d1", "critical", 0),
				inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
				inhibitGenEvent("host-down", "d2", "critical", 0),
				inhibitGenEvent("host-down", "d3", "critical", 0),
			},
			isEmpty: true,
		},
		{
			name: "无频繁项集 置信度不足",
			evs: []*AlertEvent{
				inhibitGenEvent("host-down", "d1", "critical", 0),
				inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
				inhibitGenEvent("host-down", "d2", "critical", 0),
				inhibitGenEvent("svc-down", "d2", "warning", time.Minute),
				inhibitGenEvent("host-down", "d3", "critical", 0),
			},
			cfg:     InhibitGenConfig{MinSupport: 0.5, MinConfidence: 0.99},
			isEmpty: true,
		},
		{
			name: "单一抑制关系 时序定向",
			evs: []*AlertEvent{
				inhibitGenEvent("host-down", "d1", "critical", 0),
				inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
				inhibitGenEvent("host-down", "d2", "critical", 0),
				inhibitGenEvent("svc-down", "d2", "warning", time.Minute),
				inhibitGenEvent("host-down", "d3", "critical", 0),
				inhibitGenEvent("svc-down", "d3", "warning", time.Minute),
				inhibitGenEvent("host-down", "d4", "critical", 0),
			},
			// support(host-down,svc-down)=3/4=0.75>=0.5；
			// 时序 host-down 先触发 → source=host-down；
			// confidence=3/4=0.75，需放宽置信度阈值。
			cfg: InhibitGenConfig{MinSupport: 0.5, MinConfidence: 0.7},
			want: []InhibitRule{
				{
					Name:        "auto-host-down-suppress-svc-down",
					SourceMatch: map[string]string{"ruleID": "host-down", "severity": "critical"},
					TargetMatch: map[string]string{"ruleID": "svc-down", "severity": "warning"},
					Equal:       []string{"deviceID"},
				},
			},
		},
		{
			name: "多对多 多个抑制对",
			evs: []*AlertEvent{
				inhibitGenEvent("host-down", "d1", "critical", 0),
				inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
				inhibitGenEvent("disk-fail", "d1", "critical", 2*time.Minute),
				inhibitGenEvent("host-down", "d2", "critical", 0),
				inhibitGenEvent("svc-down", "d2", "warning", time.Minute),
				inhibitGenEvent("disk-fail", "d2", "critical", 2*time.Minute),
			},
			// 三个规则两两共现（support=1.0），时序均为
			// host-down → svc-down → disk-fail，故
			// host-down 抑制 svc-down/disk-fail，
			// svc-down 抑制 disk-fail。
			want: []InhibitRule{
				{
					Name:        "auto-host-down-suppress-disk-fail",
					SourceMatch: map[string]string{"ruleID": "host-down", "severity": "critical"},
					TargetMatch: map[string]string{"ruleID": "disk-fail", "severity": "critical"},
					Equal:       []string{"deviceID"},
				},
				{
					Name:        "auto-host-down-suppress-svc-down",
					SourceMatch: map[string]string{"ruleID": "host-down", "severity": "critical"},
					TargetMatch: map[string]string{"ruleID": "svc-down", "severity": "warning"},
					Equal:       []string{"deviceID"},
				},
				{
					Name:        "auto-svc-down-suppress-disk-fail",
					SourceMatch: map[string]string{"ruleID": "svc-down", "severity": "warning"},
					TargetMatch: map[string]string{"ruleID": "disk-fail", "severity": "critical"},
					Equal:       []string{"deviceID"},
				},
			},
		},
		{
			name: "同时刻共现按字典序定向",
			evs: []*AlertEvent{
				inhibitGenEvent("b-rule", "d1", "warning", 0),
				inhibitGenEvent("a-rule", "d1", "critical", 0),
				inhibitGenEvent("b-rule", "d2", "warning", 0),
				inhibitGenEvent("a-rule", "d2", "critical", 0),
			},
			// 共现时刻完全相同，时序无法定方向 → 按规则 ID
			// 字典序确定性选向（a-rule 为 source）。
			want: []InhibitRule{
				{
					Name:        "auto-a-rule-suppress-b-rule",
					SourceMatch: map[string]string{"ruleID": "a-rule", "severity": "critical"},
					TargetMatch: map[string]string{"ruleID": "b-rule", "severity": "warning"},
					Equal:       []string{"deviceID"},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testCfg := tc.cfg
			if testCfg == (InhibitGenConfig{}) {
				testCfg = defaultCfg
			}
			got := GenerateInhibitRules(tc.evs, testCfg)
			if tc.isEmpty {
				if len(got) != 0 {
					t.Fatalf("GenerateInhibitRules() = %v, want empty", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("GenerateInhibitRules() =\n%v\nwant\n%v", got, tc.want)
			}
		})
	}
}

// TestInhibitGenDeterministic 守护：相同输入（乱序）必然得到
// 相同输出；重复调用结果一致；输出按字典序排序。
func TestInhibitGenDeterministic(t *testing.T) {
	base := []*AlertEvent{
		inhibitGenEvent("host-down", "d1", "critical", 0),
		inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
		inhibitGenEvent("host-down", "d2", "critical", 0),
		inhibitGenEvent("svc-down", "d2", "warning", time.Minute),
		inhibitGenEvent("host-down", "d3", "critical", 0),
		inhibitGenEvent("disk-fail", "d3", "critical", time.Minute),
		inhibitGenEvent("svc-down", "d3", "warning", 2*time.Minute),
	}

	// support 0.3 覆盖 1/3 共现对；confidence 0.3 覆盖 1/3 置信度方向。
	cfg := InhibitGenConfig{MinSupport: 0.3, MinConfidence: 0.3}

	// 输入乱序
	shuffled := []*AlertEvent{
		base[6], base[2], base[4], base[0], base[5], base[3], base[1],
	}
	first := GenerateInhibitRules(base, cfg)
	if len(first) == 0 {
		t.Fatal("expected non-empty candidates")
	}
	if got := GenerateInhibitRules(shuffled, cfg); !reflect.DeepEqual(first, got) {
		t.Fatalf("output depends on input order:\n%v\nvs\n%v", first, got)
	}
	// 重复调用
	if got := GenerateInhibitRules(base, cfg); !reflect.DeepEqual(first, got) {
		t.Fatalf("repeated call differs:\n%v\nvs\n%v", first, got)
	}

	// 输出必须按 (source ruleID, target ruleID) 字典序排序
	for i := 1; i < len(first); i++ {
		prevSrc := first[i-1].SourceMatch["ruleID"]
		prevTgt := first[i-1].TargetMatch["ruleID"]
		curSrc := first[i].SourceMatch["ruleID"]
		curTgt := first[i].TargetMatch["ruleID"]
		if prevSrc > curSrc || (prevSrc == curSrc && prevTgt > curTgt) {
			t.Fatalf("output not sorted: %v before %v", first[i-1].Name, first[i].Name)
		}
	}
}

// TestInhibitGenDefaults 守护：默认阈值下共现对被保留；
// 零事件返回 nil。
func TestInhibitGenDefaults(t *testing.T) {
	evs := []*AlertEvent{
		inhibitGenEvent("host-down", "d1", "critical", 0),
		inhibitGenEvent("svc-down", "d1", "warning", time.Minute),
	}
	got := GenerateInhibitRules(evs, InhibitGenConfig{})
	if len(got) != 1 {
		t.Fatalf("default config: got %d rules, want 1", len(got))
	}
	if got[0].Name != "auto-host-down-suppress-svc-down" {
		t.Fatalf("unexpected rule: %v", got[0])
	}
	if got := GenerateInhibitRules(nil, InhibitGenConfig{}); got != nil {
		t.Fatalf("nil events must yield nil, got %v", got)
	}
}
