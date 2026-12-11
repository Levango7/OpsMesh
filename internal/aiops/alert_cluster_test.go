package aiops

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAlertSimilarityIdentical(t *testing.T) {
	a := AlertPoint{Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{90}}
	b := AlertPoint{Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{90}}
	if s := AlertSimilarity(a, b); !approx(s, 1) {
		t.Fatalf("identical similarity = %v, want 1", s)
	}
}

func TestAlertSimilarityComponents(t *testing.T) {
	// 仅文本不同：标签/指标相同。
	base := AlertPoint{Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{90}}
	other := AlertPoint{Message: "Disk space low", Labels: map[string]string{"severity": "critical"}, Values: []float64{90}}
	// 文本相似度 = 1 - edit("CPU usage high","Disk space low")/max(len)
	// 仅断言低于相同文本的情形。
	sameText := AlertSimilarity(base, base)
	diffText := AlertSimilarity(base, other)
	if diffText >= sameText {
		t.Fatalf("diff text similarity %v should be < same %v", diffText, sameText)
	}

	// 仅标签不同。
	otherLabels := AlertPoint{Message: "CPU usage high", Labels: map[string]string{"severity": "warning"}, Values: []float64{90}}
	diffLabels := AlertSimilarity(base, otherLabels)
	if diffLabels >= sameText {
		t.Fatalf("diff labels similarity %v should be < same %v", diffLabels, sameText)
	}

	// 仅指标不同。
	otherValues := AlertPoint{Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{10}}
	diffValues := AlertSimilarity(base, otherValues)
	if diffValues >= sameText {
		t.Fatalf("diff values similarity %v should be < same %v", diffValues, sameText)
	}
}

func TestClusterAlertsBasicGroup(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	alerts := []AlertPoint{
		{ID: "a1", Message: "CPU usage high", Labels: map[string]string{"severity": "critical", "device": "d1"}, Values: []float64{90}, FiredAt: t0, Severity: 5},
		{ID: "a2", Message: "CPU usage high", Labels: map[string]string{"severity": "critical", "device": "d1"}, Values: []float64{91}, FiredAt: t0.Add(time.Second), Severity: 4},
		{ID: "a3", Message: "Disk full", Labels: map[string]string{"severity": "warning", "device": "d2"}, Values: []float64{10}, FiredAt: t0.Add(2 * time.Second), Severity: 3},
	}
	groups, err := ClusterAlerts(alerts, 0.8, 2)
	if err != nil {
		t.Fatalf("ClusterAlerts: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1", len(groups))
	}
	if groups[0].Representative.ID != "a1" {
		t.Fatalf("representative = %v, want a1", groups[0].Representative.ID)
	}
	if len(groups[0].Related) != 1 || groups[0].Related[0].ID != "a2" {
		t.Fatalf("related = %+v, want [a2]", groups[0].Related)
	}
	// sim(a1,a2): text 1, labels 1, values 1/(1+1)=0.5 => 0.5+0.3+0.1=0.9
	if !approx(groups[0].SimilarityScore, 0.9) {
		t.Fatalf("similarity score = %v, want 0.9", groups[0].SimilarityScore)
	}
}

func TestClusterAlertsAllNoise(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	alerts := []AlertPoint{
		{ID: "a1", Message: "CPU usage high", Labels: map[string]string{"device": "d1"}, Values: []float64{90}, FiredAt: t0, Severity: 5},
		{ID: "a2", Message: "Disk full", Labels: map[string]string{"device": "d2"}, Values: []float64{10}, FiredAt: t0, Severity: 5},
		{ID: "a3", Message: "Memory leak", Labels: map[string]string{"device": "d3"}, Values: []float64{50}, FiredAt: t0, Severity: 5},
	}
	groups, err := ClusterAlerts(alerts, 0.9, 2)
	if err != nil {
		t.Fatalf("ClusterAlerts: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("got %d groups, want 0 (all noise)", len(groups))
	}
}

func TestClusterAlertsChainTransitivity(t *testing.T) {
	// DBSCAN 密度可达：A1~A2、A2~A3，但 A1 与 A3 直接相似度 < 阈值。
	// 100 字符文本使编辑距离步长足够小，阈值 0.987 落在
	// sim(A2,A3)=0.99 与 sim(A1,A3)=0.985 之间，留足浮点余量。
	t0 := time.Unix(1700000000, 0)
	a1 := strings.Repeat("a", 100)
	a2 := strings.Repeat("a", 99) + "b"
	a3 := strings.Repeat("a", 97) + strings.Repeat("b", 3)
	alerts := []AlertPoint{
		{ID: "a1", Message: a1, Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 1},
		{ID: "a2", Message: a2, Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 1},
		{ID: "a3", Message: a3, Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 1},
	}
	// 直接验证 A1-A3 低于阈值、A2-A3 高于阈值。
	if s := AlertSimilarity(alerts[0], alerts[2]); s >= 0.987 {
		t.Fatalf("A1-A3 similarity %v should be < 0.987", s)
	}
	if s := AlertSimilarity(alerts[1], alerts[2]); s < 0.987 {
		t.Fatalf("A2-A3 similarity %v should be >= 0.987", s)
	}
	groups, err := ClusterAlerts(alerts, 0.987, 2)
	if err != nil {
		t.Fatalf("ClusterAlerts: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1 (density-reachable chain)", len(groups))
	}
	if len(groups[0].Related) != 2 {
		t.Fatalf("related = %d, want 2", len(groups[0].Related))
	}
}

func TestClusterAlertsRepresentativeTieBreak(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	// 同触发时刻：最高严重度胜出。
	alerts := []AlertPoint{
		{ID: "b", Message: "CPU usage high", Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 3},
		{ID: "a", Message: "CPU usage high", Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 5},
	}
	groups, err := ClusterAlerts(alerts, 0.8, 2)
	if err != nil {
		t.Fatalf("ClusterAlerts: %v", err)
	}
	if groups[0].Representative.ID != "a" {
		t.Fatalf("representative = %v, want a (higher severity)", groups[0].Representative.ID)
	}

	// 同触发时刻且同严重度：最小 ID 胜出。
	alerts2 := []AlertPoint{
		{ID: "z", Message: "CPU usage high", Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 5},
		{ID: "a", Message: "CPU usage high", Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: t0, Severity: 5},
	}
	groups2, err := ClusterAlerts(alerts2, 0.8, 2)
	if err != nil {
		t.Fatalf("ClusterAlerts2: %v", err)
	}
	if groups2[0].Representative.ID != "a" {
		t.Fatalf("representative = %v, want a (smallest ID)", groups2[0].Representative.ID)
	}
}

func TestClusterAlertsDeterministic(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	alerts := []AlertPoint{
		{ID: "a1", Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{90}, FiredAt: t0, Severity: 5},
		{ID: "a2", Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{91}, FiredAt: t0.Add(time.Second), Severity: 4},
		{ID: "a3", Message: "CPU usage high", Labels: map[string]string{"severity": "critical"}, Values: []float64{92}, FiredAt: t0.Add(2 * time.Second), Severity: 3},
		{ID: "a4", Message: "Disk full", Labels: map[string]string{"severity": "warning"}, Values: []float64{10}, FiredAt: t0, Severity: 5},
	}
	first, err := ClusterAlerts(alerts, 0.8, 2)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 20; i++ {
		second, err := ClusterAlerts(alerts, 0.8, 2)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		if len(first) != len(second) {
			t.Fatalf("run%v group count differs", i)
		}
		for g := range first {
			if first[g].Representative.ID != second[g].Representative.ID ||
				len(first[g].Related) != len(second[g].Related) ||
				first[g].SimilarityScore != second[g].SimilarityScore {
				t.Fatalf("run%v non-deterministic", i)
			}
		}
	}
}

func TestClusterAlertsErrors(t *testing.T) {
	a := AlertPoint{ID: "a1", Message: "m", Labels: map[string]string{"k": "v"}, Values: []float64{1}, FiredAt: time.Unix(1700000000, 0), Severity: 1}
	if _, err := ClusterAlerts(nil, 0.8, 2); !errors.Is(err, ErrClusterEmpty) {
		t.Fatalf("empty err = %v, want ErrClusterEmpty", err)
	}
	if _, err := ClusterAlerts([]AlertPoint{a}, 1.5, 2); !errors.Is(err, ErrClusterInvalidThreshold) {
		t.Fatalf("threshold err = %v, want ErrClusterInvalidThreshold", err)
	}
	if _, err := ClusterAlerts([]AlertPoint{a}, 0.8, 1); !errors.Is(err, ErrClusterInvalidMinPts) {
		t.Fatalf("minPts err = %v, want ErrClusterInvalidMinPts", err)
	}
}
