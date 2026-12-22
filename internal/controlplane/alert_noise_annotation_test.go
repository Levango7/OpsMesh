// alert_noise_annotation_test.go — AI-02 候选降噪标注（查询面接线）测试。
//
// 覆盖目标（对应 docs/ai-design.md AI-02 接线语义）：
//   - 未启用（aiopsEngine 为 nil 或 Enabled=false）：输入原样返回
//     （同一底层数组、零拷贝、无 aiCluster 字段）——零行为变化；
//   - 启用：DBSCAN 候选簇 + 相似度窗口判重正确产出，且**只写在响应
//     副本上**，store 返回的原始告警不被触碰；
//   - HTTP 层：启用时响应多出 aiCluster 字段，禁用时响应逐字节不含该字段。
package controlplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// newNoiseTestServer 构造 AI-02 标注测试 Server：enabled=true 时挂
// AIOpsEnabled 引擎（纯函数核不依赖模型，Enabled 即门控）。
func newNoiseTestServer(enabled bool) *Server {
	s := newAlertsTestServer()
	if enabled {
		s.aiopsEngine = aiops.NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, nil)
		s.inhibitMining = newInhibitMining()
	}
	return s
}

// noiseTestAlerts 构造两条近似重复（同设备、仅尾号不同）+ 一条无关告警。
func noiseTestAlerts(base time.Time) []*proto.Alert {
	return []*proto.Alert{
		{AlertID: "a1", TenantID: "t1", DeviceID: "d1", Severity: "critical",
			Message: "CPU usage high on node 7", Metric: "cpu.usage", CreatedAt: base},
		{AlertID: "a2", TenantID: "t1", DeviceID: "d1", Severity: "critical",
			Message: "CPU usage high on node 8", Metric: "cpu.usage", CreatedAt: base.Add(time.Minute)},
		{AlertID: "a3", TenantID: "t1", DeviceID: "d9", Severity: "warning",
			Message: "Disk array degraded", Metric: "disk.io", CreatedAt: base.Add(2 * time.Minute)},
	}
}

// TestAnnotateAlertNoiseDisabledReturnsInputUnchanged 守护：未启用时输入
// 原样返回（同一切片），无任何拷贝与改写——禁用路径零行为变化。
func TestAnnotateAlertNoiseDisabledReturnsInputUnchanged(t *testing.T) {
	s := newNoiseTestServer(false)
	alerts := noiseTestAlerts(time.Now())

	got := s.annotateAlertNoiseCandidates(context.Background(), alerts)

	if len(got) != len(alerts) {
		t.Fatalf("len = %d, want %d", len(got), len(alerts))
	}
	for i := range alerts {
		if got[i] != alerts[i] {
			t.Fatalf("禁用路径必须原样返回同一指针：got[%d] != alerts[%d]", i, i)
		}
		if got[i].AICluster != nil {
			t.Fatalf("禁用路径不应有 aiCluster 标注：alerts[%d] = %+v", i, got[i].AICluster)
		}
	}
}

// TestAnnotateAlertNoiseEnabledClusters 守护：启用时候选簇正确产出，
// 代表/关联/相似度语义正确，噪声告警无簇标注。
func TestAnnotateAlertNoiseEnabledClusters(t *testing.T) {
	s := newNoiseTestServer(true)
	alerts := noiseTestAlerts(time.Now())

	got := s.annotateAlertNoiseCandidates(context.Background(), alerts)

	if len(got) != len(alerts) {
		t.Fatalf("len = %d, want %d", len(got), len(alerts))
	}
	byID := map[string]*proto.Alert{}
	for _, a := range got {
		byID[a.AlertID] = a
	}
	// a1 最早触发 → 候选簇代表。
	a1 := byID["a1"]
	if a1 == nil || a1.AICluster == nil {
		t.Fatalf("a1 应有 aiCluster 标注，got %+v", a1)
	}
	if !a1.AICluster.IsRepresentative || a1.AICluster.ClusterID != "a1" {
		t.Fatalf("a1 应为候选簇代表：IsRepresentative=%v ClusterID=%q",
			a1.AICluster.IsRepresentative, a1.AICluster.ClusterID)
	}
	if len(a1.AICluster.RelatedAlertIDs) != 1 || a1.AICluster.RelatedAlertIDs[0] != "a2" {
		t.Fatalf("a1 关联应为 [a2]，got %v", a1.AICluster.RelatedAlertIDs)
	}
	if a1.AICluster.SimilarityScore <= 0 || a1.AICluster.SimilarityScore > 1 {
		t.Fatalf("相似度应在 (0,1]，got %v", a1.AICluster.SimilarityScore)
	}
	// a2 同簇关联成员。
	a2 := byID["a2"]
	if a2 == nil || a2.AICluster == nil {
		t.Fatalf("a2 应有 aiCluster 标注，got %+v", a2)
	}
	if a2.AICluster.IsRepresentative || a2.AICluster.ClusterID != "a1" {
		t.Fatalf("a2 应为 a1 簇的非代表成员：IsRepresentative=%v ClusterID=%q",
			a2.AICluster.IsRepresentative, a2.AICluster.ClusterID)
	}
	if len(a2.AICluster.RelatedAlertIDs) != 1 || a2.AICluster.RelatedAlertIDs[0] != "a1" {
		t.Fatalf("a2 关联应为 [a1]，got %v", a2.AICluster.RelatedAlertIDs)
	}
	// a3 语义无关 → 噪声，无簇标注（DBSCAN minPts=2 单点成噪）。
	a3 := byID["a3"]
	if a3.AICluster != nil {
		t.Fatalf("a3 为噪声不应有簇标注，got %+v", a3.AICluster)
	}
}

// TestAnnotateAlertNoiseEnabledSimilarDuplicate 守护：相似度窗口判重只做
// 候选标注（后到者 SimilarDuplicate=true），不影响任何通知侧去重行为。
func TestAnnotateAlertNoiseEnabledSimilarDuplicate(t *testing.T) {
	s := newNoiseTestServer(true)
	alerts := noiseTestAlerts(time.Now())

	got := s.annotateAlertNoiseCandidates(context.Background(), alerts)
	byID := map[string]*proto.Alert{}
	for _, a := range got {
		byID[a.AlertID] = a
	}
	if byID["a1"].AICluster != nil && byID["a1"].AICluster.SimilarDuplicate {
		t.Fatal("先放行的 a1 不应被判为近似重复")
	}
	if byID["a2"].AICluster == nil || !byID["a2"].AICluster.SimilarDuplicate {
		t.Fatalf("窗口内后到的近似告警 a2 应标注 SimilarDuplicate=true，got %+v", byID["a2"].AICluster)
	}
	if byID["a3"].AICluster != nil && byID["a3"].AICluster.SimilarDuplicate {
		t.Fatal("语义无关的 a3 不应被判为近似重复")
	}
}

// TestAnnotateAlertNoiseDoesNotMutateStoreAlerts 守护：标注只写响应副本，
// store 返回的原始告警指针与内容不被触碰（查询面只读语义）。
func TestAnnotateAlertNoiseDoesNotMutateStoreAlerts(t *testing.T) {
	s := newNoiseTestServer(true)
	alerts := noiseTestAlerts(time.Now())
	// 记录原始快照。
	type snap struct {
		ptr   *proto.Alert
		aiNil bool
		msg   string
	}
	orig := make([]snap, 0, len(alerts))
	for _, a := range alerts {
		orig = append(orig, snap{ptr: a, aiNil: a.AICluster == nil, msg: a.Message})
	}

	got := s.annotateAlertNoiseCandidates(context.Background(), alerts)

	for i, o := range orig {
		if got[i] == o.ptr {
			t.Fatalf("启用路径必须返回副本而非原指针：got[%d] == alerts[%d]", i, i)
		}
		if !o.aiNil || alerts[i].AICluster != nil {
			t.Fatalf("store 原始告警被改写：alerts[%d].AICluster = %+v", i, alerts[i].AICluster)
		}
		if alerts[i].Message != o.msg {
			t.Fatalf("store 原始告警内容被改写：alerts[%d].Message = %q", i, alerts[i].Message)
		}
	}
}

// TestHandleAlerts_AnnotationInResponseWhenEnabled HTTP 层：启用时响应
// 出现 aiCluster 字段（只增不改），store 告警仍无标注。
func TestHandleAlerts_AnnotationInResponseWhenEnabled(t *testing.T) {
	s := newNoiseTestServer(true)
	base := time.Now().Add(-time.Hour)
	for _, a := range noiseTestAlerts(base) {
		s.store.AddAlert(context.Background(), a)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/alerts", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	s.handleAlerts(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"aiCluster"`) {
		t.Fatalf("启用时响应应包含 aiCluster 标注：%s", rec.Body.String())
	}
	// store 数据不被触碰。
	for _, a := range s.store.Alerts(context.Background(), "t1") {
		if a.AICluster != nil {
			t.Fatalf("store 告警不应被标注：%+v", a.AICluster)
		}
	}
}

// TestHandleAlerts_NoAIFieldWhenDisabled HTTP 层：禁用时响应逐字节不含
// aiCluster 字段（omitempty + 未启用原样返回的双保险）。
func TestHandleAlerts_NoAIFieldWhenDisabled(t *testing.T) {
	s := newNoiseTestServer(false)
	base := time.Now().Add(-time.Hour)
	for _, a := range noiseTestAlerts(base) {
		s.store.AddAlert(context.Background(), a)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/alerts", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	s.handleAlerts(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "aiCluster") {
		t.Fatalf("禁用时响应不得包含 aiCluster 字段：%s", rec.Body.String())
	}
	var arr []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(arr) != 3 {
		t.Fatalf("alerts = %d, want 3", len(arr))
	}
}

// TestAnnotateAlertNoiseEmptyList 守护：空列表原样返回（不 panic、不拷贝）。
func TestAnnotateAlertNoiseEmptyList(t *testing.T) {
	s := newNoiseTestServer(true)
	in := []*proto.Alert{}
	got := s.annotateAlertNoiseCandidates(context.Background(), in)
	if len(got) != 0 {
		t.Fatalf("got = %d, want 0", len(got))
	}
	if s.aiopsEngine == nil || !s.aiNoiseCandidatesEnabled() {
		t.Fatal("enabled server 前置失败")
	}
}
