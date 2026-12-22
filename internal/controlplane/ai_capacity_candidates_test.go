// ai_capacity_candidates_test.go — AI-07/AI-11/AI-12 只读候选查询面测试。
//
// 覆盖目标（对应 docs/ai-design.md AI-07/AI-11/AI-12 接线语义）：
//   - 未启用（aiopsEngine 为 nil 或 Enabled=false）：路由不注册（HTTP 404）、
//     handler 直调也回 404——零行为变化、不 panic；
//   - 启用：候选预测/评估/特征正确产出（真实算法核，无占位值）；
//   - 只读不变性：请求前后 store 指标历史与最新值逐字段一致（查询面不动存储）。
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

// newAICandidateTestServer 构造 AI 候选查询面测试 Server：enabled=true 时挂
// AIOpsEnabled 引擎（纯函数核不依赖模型，Enabled 即门控）。
func newAICandidateTestServer(enabled bool) *Server {
	s := newAlertsTestServer()
	if enabled {
		s.aiopsEngine = aiops.NewEngine(&config.Config{AIOpsEnabled: true, AIOpsModel: "test-model"}, nil)
	}
	return s
}

// seedAICandidateMetrics 预置设备 + n 条线性上升的 CPU 指标历史（1 分钟间隔）。
func seedAICandidateMetrics(s *Server, deviceID string, n int) {
	s.store.UpsertDevice(context.Background(), &proto.DeviceInfo{
		DeviceID: deviceID, Segment: "seg-a", TenantID: "t1",
		IP: "10.0.0.9", State: "online", Managed: true,
	})
	base := time.Now().Add(-time.Hour)
	for i := 0; i < n; i++ {
		s.store.StoreDeviceMetrics(context.Background(), deviceID, &proto.DeviceMetrics{
			DeviceID:    deviceID,
			CPU:         proto.CPUMetrics{Cores: 4, Usage: 10 + float64(i)*2},
			CollectedAt: base.Add(time.Duration(i) * time.Minute),
		})
	}
}

// aiCandidateServe 经 registerAICandidateRoutes 注册后发 GET 请求（覆盖
// 「Enabled 才注册」的门控路径：未启用时路由不存在 → 404）。
func aiCandidateServe(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.registerAICandidateRoutes(mux)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestAICapacityForecastDisabledRouteAbsent 守护：未启用时三个候选路由均
// 不注册（404），既有响应面零交集。
func TestAICapacityForecastDisabledRouteAbsent(t *testing.T) {
	s := newAICandidateTestServer(false)
	seedAICandidateMetrics(s, "ai-dev", 12)
	for _, path := range []string{
		"/api/v1/ai/capacity-forecast?device=ai-dev",
		"/api/v1/ai/model-eval-candidates?device=ai-dev",
		"/api/v1/ai/metric-features?device=ai-dev",
	} {
		rec := aiCandidateServe(t, s, path)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: 未启用时应 404（路由不注册），got %d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

// TestAICapacityForecastDisabledHandlerDirect 守护：未启用时直调 handler
// 也回 404（防「注册后引擎被关闭」窗口期泄漏候选面）。
func TestAICapacityForecastDisabledHandlerDirect(t *testing.T) {
	s := newAICandidateTestServer(false)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ai/capacity-forecast?device=d", nil)
	req.Header.Set("X-Tenant-ID", "t1")
	rec := httptest.NewRecorder()
	s.handleAICapacityForecast(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未启用 handler 直调应 404, got %d", rec.Code)
	}
}

// TestAICapacityForecastEnabled 守护：启用时候选预测正确产出——真实算法核
// （正斜率外推值大于最近观测值、置信度 ∈ (0,1]、依据非空）。
func TestAICapacityForecastEnabled(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)

	rec := aiCandidateServe(t, s, "/api/v1/ai/capacity-forecast?device=ai-dev&metric=cpu&horizon=24h")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		DeviceID string                 `json:"deviceID"`
		Metric   string                 `json:"metric"`
		Forecast aiops.CapacityForecast `json:"forecast"`
		Notice   string                 `json:"notice"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.DeviceID != "ai-dev" || body.Metric != "cpu" {
		t.Fatalf("deviceID/metric 回显错误: %q/%q", body.DeviceID, body.Metric)
	}
	fc := body.Forecast
	if fc.SampleCount != 12 {
		t.Fatalf("SampleCount = %d, want 12", fc.SampleCount)
	}
	// 12 点线性上升（斜率 2/分钟）：24h 外推值必须显著大于最近观测值 32。
	if fc.PredictedValue <= 32 {
		t.Fatalf("正趋势外推值应 > 32, got %v", fc.PredictedValue)
	}
	if fc.UpperBound < fc.PredictedValue || fc.LowerBound > fc.PredictedValue {
		t.Fatalf("置信区间必须覆盖预测值: [%v, %v] vs %v", fc.LowerBound, fc.UpperBound, fc.PredictedValue)
	}
	if fc.Confidence <= 0 || fc.Confidence >= 1 {
		t.Fatalf("Confidence 应 ∈ (0,1), got %v", fc.Confidence)
	}
	if fc.Basis == "" || body.Notice == "" {
		t.Fatal("候选预测必须携带依据与候选语义说明")
	}
	if !strings.Contains(body.Notice, "不触发") {
		t.Fatalf("notice 应说明候选语义（不触发自动扩容）: %s", body.Notice)
	}
}

// TestAICapacityForecastDoesNotMutateStore 守护：请求前后 store 的指标历史
// 与最新值逐字段一致（查询面只读语义，不改任何存储状态）。
func TestAICapacityForecastDoesNotMutateStore(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)
	snapHist := s.store.DeviceMetricsHistory(context.Background(), "ai-dev", time.Time{})
	type snap struct {
		usage float64
		at    time.Time
	}
	orig := make([]snap, 0, len(snapHist))
	for _, m := range snapHist {
		orig = append(orig, snap{usage: m.CPU.Usage, at: m.CollectedAt})
	}

	aiCandidateServe(t, s, "/api/v1/ai/capacity-forecast?device=ai-dev")

	got := s.store.DeviceMetricsHistory(context.Background(), "ai-dev", time.Time{})
	if len(got) != len(orig) {
		t.Fatalf("store 历史条数被改: %d, want %d", len(got), len(orig))
	}
	for i := range orig {
		if got[i].CPU.Usage != orig[i].usage || !got[i].CollectedAt.Equal(orig[i].at) {
			t.Fatalf("store 历史[%d] 被改写: got (%v,%v) want (%v,%v)",
				i, got[i].CPU.Usage, got[i].CollectedAt, orig[i].usage, orig[i].at)
		}
	}
}

// TestAICapacityForecastInvalidParams 守护：缺 device / 未知 metric / 非法
// horizon / 非法 range 分别回 400；未知设备回 404。
func TestAICapacityForecastInvalidParams(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)
	cases := []struct {
		path string
		want int
	}{
		// 缺 device / 未知 metric / 非法与负 horizon / 非法 range / 未知设备。
		{"/api/v1/ai/capacity-forecast", http.StatusBadRequest},
		{"/api/v1/ai/capacity-forecast?device=ai-dev&metric=xyz", http.StatusBadRequest},
		{"/api/v1/ai/capacity-forecast?device=ai-dev&horizon=abc", http.StatusBadRequest},
		{"/api/v1/ai/capacity-forecast?device=ai-dev&horizon=-1h", http.StatusBadRequest},
		{"/api/v1/ai/capacity-forecast?device=ai-dev&range=99x", http.StatusBadRequest},
		{"/api/v1/ai/capacity-forecast?device=no-such", http.StatusNotFound},
	}
	for _, c := range cases {
		rec := aiCandidateServe(t, s, c.path)
		if rec.Code != c.want {
			t.Fatalf("%s: status = %d, want %d; body=%s", c.path, rec.Code, c.want, rec.Body.String())
		}
	}
}

// TestAIModelEvalCandidatesEnabled 守护：启用时对内置确定性模型做滚动起点
// 回测，产出候选评估指标（RMSE ≥ 0，训练/测试样本数符合 2/3 划分）。
func TestAIModelEvalCandidatesEnabled(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)

	rec := aiCandidateServe(t, s, "/api/v1/ai/model-eval-candidates?device=ai-dev&metric=cpu")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Models []struct {
			Model     string   `json:"model"`
			Kind      string   `json:"kind"`
			Evaluated bool     `json:"evaluated"`
			RMSE      *float64 `json:"rmse"`
			Train     int      `json:"trainSamples"`
			Test      int      `json:"testSamples"`
			Note      string   `json:"note"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Models) != 1 {
		t.Fatalf("models = %d, want 1（LLM 模型注册中心规划中，不得硬造条目）", len(body.Models))
	}
	m := body.Models[0]
	if m.Model != "capacity-forecast-linear-v1" || m.Kind != "builtin" {
		t.Fatalf("内置模型注册表错误: %+v", m)
	}
	if !m.Evaluated || m.RMSE == nil || *m.RMSE < 0 {
		t.Fatalf("12 点线性序列应完成回测且 RMSE ≥ 0: %+v", m)
	}
	if m.Train != 8 || m.Test != 4 {
		t.Fatalf("2/3 划分错误: train=%d test=%d, want 8/4", m.Train, m.Test)
	}
}

// TestAIModelEvalCandidatesNoDevice 守护：缺 device 时仅列出已注册模型
// （evaluated=false + 如实注明），不硬造评估指标。
func TestAIModelEvalCandidatesNoDevice(t *testing.T) {
	s := newAICandidateTestServer(true)
	rec := aiCandidateServe(t, s, "/api/v1/ai/model-eval-candidates")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"rmse"`) {
		t.Fatalf("未评估时不得产出 rmse 指标: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"evaluated":false`) {
		t.Fatalf("应如实标注 evaluated=false: %s", rec.Body.String())
	}
}

// TestAIModelEvalCandidatesInsufficientSamples 守护：采样不足时如实标注
// 未评估（不硬造指标）。
func TestAIModelEvalCandidatesInsufficientSamples(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 3)
	rec := aiCandidateServe(t, s, "/api/v1/ai/model-eval-candidates?device=ai-dev")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"rmse"`) || strings.Contains(rec.Body.String(), `"mape"`) {
		t.Fatalf("样本不足时不得产出指标: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"evaluated":false`) {
		t.Fatalf("应如实标注 evaluated=false: %s", rec.Body.String())
	}
}

// TestAIMetricFeaturesEnabled 守护：启用时候选特征向量正确产出
// （count 与采样数一致、滚动窗口非空、趋势斜率为正），并如实标注
// 「特征库待建，当前为即席计算」。
func TestAIMetricFeaturesEnabled(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)

	rec := aiCandidateServe(t, s, "/api/v1/ai/metric-features?device=ai-dev&metric=cpu")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	feats, _ := raw["features"].(map[string]any)
	if feats == nil {
		t.Fatalf("features 缺失: %s", rec.Body.String())
	}
	if int(feats["count"].(float64)) != 12 {
		t.Fatalf("count = %v, want 12", feats["count"])
	}
	if feats["trendSlope"].(float64) <= 0 {
		t.Fatalf("线性上升序列趋势斜率应为正: %v", feats["trendSlope"])
	}
	rolling, _ := feats["rolling"].([]any)
	if len(rolling) == 0 {
		t.Fatal("滚动窗口不应为空")
	}
	note, _ := raw["note"].(string)
	if !strings.Contains(note, "特征库待建") {
		t.Fatalf("note 应如实标注特征库待建: %v", raw["note"])
	}
}

// TestAIMetricFeaturesWindowTooLarge 守护：window 大于采样点数回 400
// （算法核约束前置校验，不静默改参）。
func TestAIMetricFeaturesWindowTooLarge(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 5)
	rec := aiCandidateServe(t, s, "/api/v1/ai/metric-features?device=ai-dev&window=12")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
}

// TestAICandidateRoutesRegisteredWhenEnabled 守护：启用时三个路由均注册
// 且可达（200）。
func TestAICandidateRoutesRegisteredWhenEnabled(t *testing.T) {
	s := newAICandidateTestServer(true)
	seedAICandidateMetrics(s, "ai-dev", 12)
	for _, path := range []string{
		"/api/v1/ai/capacity-forecast?device=ai-dev",
		"/api/v1/ai/model-eval-candidates?device=ai-dev",
		"/api/v1/ai/metric-features?device=ai-dev",
	} {
		rec := aiCandidateServe(t, s, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body=%s", path, rec.Code, rec.Body.String())
		}
	}
}
