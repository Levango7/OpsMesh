// ai_capacity_candidates.go — AI-07 容量预测 + AI-11 模型评估 + AI-12 特征工程
// 的只读候选查询面接线。
//
// 为什么是独立只读端点而不是改写既有容量/指标路径：
//   - internal/controlplane/capacity_ops.go 的 forecast 动作是向 agent 下发
//     echo 脚本的任务派发路径，把算法核塞进去会触碰任务下发行为边界；
//   - 本文件的三个端点是纯只读查询：输入只有 store.DeviceMetricsHistory
//     （既有环形缓冲读接口，不加表、不加存储），输出是候选建议 JSON；
//     aiops 未启用时路由根本不注册（404），既有响应面零交集。
//
// 候选建议语义（与 docs/ai-design.md 接线边界一致）：
//   - AI-07 aiops.CapacityForecaster（OLS 线性回归外推，#228）：产出预测值 +
//     95% 预测区间 + 置信度 + 依据说明，仅作容量规划参考，不触发任何
//     自动扩容/任务下发；ARIMA/Prophet/LSTM 仍规划中。
//   - AI-11 aiops.RMSE/MAPE 评估核（#251）：对引擎内已注册的内置确定性模型
//     （capacity-forecast-linear-v1）做滚动起点回测（expanding-window
//     backtest）产出候选评估指标。LLM 模型注册中心（Gateway 无公开 provider/
//     模型枚举面，且 LLM 评估需标注数据与真实推理）属 AI-11 规划项，就绪前
//     不评估 LLM、不硬造标注数据。
//   - AI-12 aiops.ExtractSeriesFeatures（#246）：把 DeviceMetricsHistory 喂
//     特征工程核产出特征向量，只读返回。特征库待建（时序库/特征库规划中），
//     当前为即席计算，不落特征库。
//
// 门控：aiops 引擎 Enabled（--aiops-enabled / OPSMESH_AIOPS_ENABLED，与 AI-02
// 共用 aiNoiseCandidatesEnabled 判定）。Enabled 才注册路由；handler 内二次
// 校验，防注册后引擎被关闭的窗口期泄漏候选面。纯函数核不依赖 LLM。
package controlplane

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/aiops"
	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/proto"
)

// 候选端点参数边界（固定默认值，不走配置——先观测候选质量再谈调参）。
const (
	// aiCandidateDefaultRange 未指定 range 时的历史窗口（与 device_metrics.go
	// 的 15m/1h/2h/6h/24h 词汇一致）。
	aiCandidateDefaultRange = "2h"
	// aiCandidateDefaultHorizon 未指定 horizon 时的预测时距。
	aiCandidateDefaultHorizon = 24 * time.Hour
	// aiCandidateMaxHorizon 预测时距上限：外推越远区间越宽，超长时距无参考价值。
	aiCandidateMaxHorizon = 90 * 24 * time.Hour
	// aiCandidateFeatureWindow AI-12 滚动统计默认窗口（采样点数）。
	aiCandidateFeatureWindow = 12
	// aiEvalMinSamples AI-11 回测最少采样点：训练/测试各至少 2/1 点。
	aiEvalMinSamples = 4
	// aiEvalTrainRatio 训练集占比（前 2/3 训练，后 1/3 测试）。
	aiEvalTrainRatio = 2.0 / 3.0
	// aiBuiltinForecastModel 引擎内已注册的内置确定性预测模型名。
	// AI-11 模型注册中心规划中，当前注册表即这一项；新内置模型在此追加。
	aiBuiltinForecastModel = "capacity-forecast-linear-v1"
)

// registerAICandidateRoutes 注册 AI 候选建议只读查询面。
// Enabled 才注册：aiops 未启用时这些路由不存在（404），与既有行为零交集。
func (s *Server) registerAICandidateRoutes(mux *http.ServeMux) {
	if !s.aiNoiseCandidatesEnabled() {
		return
	}
	mux.HandleFunc("/api/v1/ai/capacity-forecast", s.handleAICapacityForecast)
	mux.HandleFunc("/api/v1/ai/model-eval-candidates", s.handleAIModelEvalCandidates)
	mux.HandleFunc("/api/v1/ai/metric-features", s.handleAIMetricFeatures)
}

// aiCandidatesEnabled 返回 AI 候选查询面是否启用：与 AI-02 共用同一
// aiops Enabled 总开关（aiopsEngine 已构造且 Enabled）。
func (s *Server) aiCandidatesEnabled() bool {
	return s.aiNoiseCandidatesEnabled()
}

// aiCandidateDeviceInputs 校验公共入参并取设备指标历史：
// 设备存在 + 租户归属 + range 解析。失败时已写响应并返回 nil。
func (s *Server) aiCandidateDeviceInputs(w http.ResponseWriter, r *http.Request, device, rangeStr string) []proto.DeviceMetrics {
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return nil
	}
	if _, ok := s.requireProd(w, r, "device:read"); !ok {
		return nil
	}
	dev := s.store.Device(r.Context(), device)
	if dev == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "device not found"})
		return nil
	}
	if actx.TenantID != "" && dev.TenantID != actx.TenantID {
		paginate.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "tenant mismatch"})
		return nil
	}
	if rangeStr == "" {
		rangeStr = aiCandidateDefaultRange
	}
	since, ok := parseMetricsRange(rangeStr)
	if !ok {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid range, supported: 15m, 1h, 2h, 6h, 24h",
		})
		return nil
	}
	return s.store.DeviceMetricsHistory(r.Context(), device, since)
}

// capacityMetricExtractor 返回指标名 → DeviceMetrics 抽取器：
//   - cpu：CPU 使用率（0-100）；
//   - memory：内存使用率（0-100）；
//   - disk：各挂载点使用率的最大值（0-100）。
//
// 未知指标返回 nil（调用方回 400）。
func capacityMetricExtractor(metric string) aiops.DeviceMetricExtractor {
	switch metric {
	case "cpu":
		return func(m proto.DeviceMetrics) (float64, bool) {
			return m.CPU.Usage, true
		}
	case "memory":
		return func(m proto.DeviceMetrics) (float64, bool) {
			return m.Memory.Usage, true
		}
	case "disk":
		return func(m proto.DeviceMetrics) (float64, bool) {
			first := true
			max := 0.0
			for _, d := range m.Disks {
				if first || d.Usage > max {
					max = d.Usage
					first = false
				}
			}
			return max, !first
		}
	}
	return nil
}

// capacityMetricSupported 报告指标名是否受支持（用于 400 文案）。
func capacityMetricSupported(metric string) bool {
	switch metric {
	case "cpu", "memory", "disk":
		return true
	}
	return false
}

// handleAICapacityForecast 处理 GET /api/v1/ai/capacity-forecast（AI-07 候选面）。
//
// 查询参数：
//   - device（必填）：设备 ID；
//   - metric：cpu（默认）/ memory / disk；
//   - range：历史窗口 15m/1h/2h/6h/24h（默认 2h，与设备指标查询面同词汇）；
//   - horizon：预测时距（Go duration，如 1h/24h，默认 24h，上限 90d）。
//
// 只读：不改任何 store 状态；预测由 aiops.CapacityForecaster 纯函数产出，
// 仅作容量规划候选参考（不触发扩容/任务下发）。
func (s *Server) handleAICapacityForecast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.aiCandidatesEnabled() {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "ai candidates disabled"})
		return
	}
	q := r.URL.Query()
	device := strings.TrimSpace(q.Get("device"))
	if device == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "device parameter required"})
		return
	}
	metric := strings.TrimSpace(q.Get("metric"))
	if metric == "" {
		metric = "cpu"
	}
	extract := capacityMetricExtractor(metric)
	if extract == nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid metric, supported: cpu, memory, disk",
		})
		return
	}
	history := s.aiCandidateDeviceInputs(w, r, device, q.Get("range"))
	if history == nil {
		return // 已写响应
	}
	samples := aiops.MetricSamplesFromDeviceMetrics(history, extract)
	if len(samples) == 0 {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{
			"error": "no samples for metric " + metric + " in range",
		})
		return
	}
	horizon := aiCandidateDefaultHorizon
	if h := strings.TrimSpace(q.Get("horizon")); h != "" {
		d, err := time.ParseDuration(h)
		if err != nil || d <= 0 {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid horizon (Go duration, e.g. 1h/24h)"})
			return
		}
		horizon = d
	}
	if horizon > aiCandidateMaxHorizon {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "horizon too large (max 2160h)"})
		return
	}
	fc, err := aiops.CapacityForecaster(samples, metric, time.Now().Add(horizon))
	if err != nil {
		// 候选失败不拖垮面（失败兜底原则）：算法核拒绝（如全部采样点同刻）
		// 时如实回 422，不静默造假候选。
		paginate.WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"deviceID": device,
		"metric":   metric,
		"forecast": fc,
		"notice": "候选建议语义：预测仅作容量规划参考，不触发任何自动扩容或任务下发；" +
			"线性回归外推为现行算法，ARIMA/Prophet/LSTM 规划中（docs/ai-design.md AI-07）",
	})
}

// modelEvalCandidate 是一个模型的候选评估结果。
type modelEvalCandidate struct {
	// Model 模型名（当前仅引擎内置确定性模型；LLM 模型注册中心规划中）。
	Model string `json:"model"`
	// Kind 模型类别：builtin（内置算法模型）/ llm（暂无注册来源）。
	Kind string `json:"kind"`
	// Evaluated 是否完成了回测评估（数据不足时 false，原因见 Note）。
	Evaluated bool `json:"evaluated"`
	// RMSE 回测均方根误差（aiops.RMSE）。
	RMSE *float64 `json:"rmse,omitempty"`
	// MAPE 回测平均绝对百分比误差（aiops.MAPE；实际值含 0 时未定义，省略）。
	MAPE *float64 `json:"mape,omitempty"`
	// TrainSamples 训练采样点数。
	TrainSamples int `json:"trainSamples,omitempty"`
	// TestSamples 测试采样点数（不含因时间戳未前进被跳过的点）。
	TestSamples int `json:"testSamples,omitempty"`
	// Note 评估口径/未评估原因（人类可读）。
	Note string `json:"note"`
}

// handleAIModelEvalCandidates 处理 GET /api/v1/ai/model-eval-candidates
// （AI-11 候选面）。
//
// 查询参数：
//   - device（可选）：提供时对该设备的历史做滚动起点回测；
//   - metric：cpu（默认）/ memory / disk；
//   - range：历史窗口（默认 2h）。
//
// 现状（如实标注，不硬造）：AI 网关 Gateway 无公开 provider/模型枚举面，
// 且 LLM 评估需标注数据与真实推理——LLM 模型注册中心属 AI-11 规划项。
// 当前注册表仅含引擎内置确定性模型 capacity-forecast-linear-v1，
// 用 DeviceMetricsHistory 做 expanding-window 回测产出候选指标
// （aiops.RMSE/MAPE 评估核）。纯只读，不写任何模型/评估存储。
func (s *Server) handleAIModelEvalCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.aiCandidatesEnabled() {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "ai candidates disabled"})
		return
	}
	q := r.URL.Query()
	device := strings.TrimSpace(q.Get("device"))
	metric := strings.TrimSpace(q.Get("metric"))
	if metric == "" {
		metric = "cpu"
	}
	if !capacityMetricSupported(metric) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid metric, supported: cpu, memory, disk",
		})
		return
	}

	cand := modelEvalCandidate{
		Model: aiBuiltinForecastModel,
		Kind:  "builtin",
	}
	if device == "" {
		cand.Note = "未提供 device 参数：仅列出已注册内置模型（未评估）；" +
			"LLM 模型注册中心为 AI-11 规划项，就绪前不评估 LLM"
	} else {
		history := s.aiCandidateDeviceInputs(w, r, device, q.Get("range"))
		if history == nil {
			return // 已写响应
		}
		extract := capacityMetricExtractor(metric)
		samples := aiops.MetricSamplesFromDeviceMetrics(history, extract)
		if len(samples) < aiEvalMinSamples {
			cand.Note = "历史采样不足（<4 点），无法划分训练/测试集：未评估（不硬造指标）"
		} else {
			evalForecastCandidate(&cand, samples, metric)
		}
	}

	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"models": []modelEvalCandidate{cand},
		"notice": "候选评估语义：指标仅作模型管理参考，不参与任何模型选择/路由决策；" +
			"A/B 测试框架与模型注册中心规划中（docs/ai-design.md AI-11）",
	})
}

// evalForecastCandidate 对内置预测模型做滚动起点回测（expanding window）：
// 前 2/3 采样点为初始训练集，对测试段每个时间戳，用「全部更早的采样点」
// 训练并外推到该时间戳，实际值 vs 预测值交给 aiops.RMSE/MAPE 评估核。
// 结果写回 cand（Evaluated/RMSE/MAPE/TrainSamples/TestSamples/Note）。
func evalForecastCandidate(cand *modelEvalCandidate, samples []aiops.MetricSample, metric string) {
	trainEnd := int(float64(len(samples)) * aiEvalTrainRatio)
	if trainEnd < 2 {
		trainEnd = 2
	}
	if trainEnd >= len(samples) {
		trainEnd = len(samples) - 1
	}
	var actual, predicted []float64
	skipped := 0
	for i := trainEnd; i < len(samples); i++ {
		hist := samples[:i]
		ts := samples[i].Timestamp
		if !ts.After(hist[len(hist)-1].Timestamp) {
			// 测试点时间戳未前进（重复采集），预测核要求向前看：跳过并计数。
			skipped++
			continue
		}
		fc, err := aiops.CapacityForecaster(hist, metric, ts)
		if err != nil {
			cand.Note = "回测中断（" + err.Error() + "）：未产出指标"
			return
		}
		actual = append(actual, samples[i].Value)
		predicted = append(predicted, fc.PredictedValue)
	}
	if len(actual) == 0 {
		cand.Note = "测试集为空（采样点时间戳未前进）：未评估"
		return
	}
	rmse, err := aiops.RMSE(actual, predicted)
	if err != nil {
		cand.Note = "RMSE 评估失败（" + err.Error() + "）：未产出指标"
		return
	}
	cand.Evaluated = true
	cand.RMSE = &rmse
	cand.TrainSamples = trainEnd
	cand.TestSamples = len(actual)
	note := "滚动起点回测（expanding window，前 2/3 训练）：实际值 vs 外推值经 aiops.RMSE/MAPE 评估核；候选指标，不作模型路由决策"
	if mape, err := aiops.MAPE(actual, predicted); err == nil {
		cand.MAPE = &mape
	} else {
		note += "；MAPE 未定义（实际值含 0）"
	}
	if skipped > 0 {
		note += "；跳过 " + strconv.Itoa(skipped) + " 个时间戳未前进的测试点"
	}
	cand.Note = note
}

// metricRollingWindow 是 AI-12 候选特征里的单窗滚动统计（JSON 投影）。
type metricRollingWindow struct {
	Start int     `json:"start"`
	End   int     `json:"end"`
	Mean  float64 `json:"mean"`
	Std   float64 `json:"std"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
}

// metricFeatures 是 AI-12 候选特征向量（JSON 投影；算法核
// aiops.SeriesFeatures 无 JSON 标签，投影在这里做，算法核保持纯净）。
type metricFeatures struct {
	Count             int                   `json:"count"`
	Mean              float64               `json:"mean"`
	Std               float64               `json:"std"`
	Min               float64               `json:"min"`
	Max               float64               `json:"max"`
	TrendSlope        float64               `json:"trendSlope"`
	SeasonalityPeriod int                   `json:"seasonalityPeriod"`
	Rolling           []metricRollingWindow `json:"rolling"`
	CleanedIQR        []float64             `json:"cleanedIQR"`
}

// handleAIMetricFeatures 处理 GET /api/v1/ai/metric-features（AI-12 候选面）。
//
// 查询参数：
//   - device（必填）/ metric（cpu 默认 / memory / disk）/ range（默认 2h）；
//   - window：滚动窗口大小（默认 12，须 ≤ 采样点数）。
//
// 现状（如实标注）：特征库待建（时序库/特征库规划中），当前为**即席计算**——
// 每次请求把 DeviceMetricsHistory 喂 aiops.ExtractSeriesFeatures 即时产出
// 特征向量并只读返回，不落任何特征存储。
func (s *Server) handleAIMetricFeatures(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.aiCandidatesEnabled() {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "ai candidates disabled"})
		return
	}
	q := r.URL.Query()
	device := strings.TrimSpace(q.Get("device"))
	if device == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "device parameter required"})
		return
	}
	metric := strings.TrimSpace(q.Get("metric"))
	if metric == "" {
		metric = "cpu"
	}
	extract := capacityMetricExtractor(metric)
	if extract == nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid metric, supported: cpu, memory, disk",
		})
		return
	}
	rangeStr := q.Get("range")
	history := s.aiCandidateDeviceInputs(w, r, device, rangeStr)
	if history == nil {
		return // 已写响应
	}
	if rangeStr == "" {
		rangeStr = aiCandidateDefaultRange
	}
	samples := aiops.MetricSamplesFromDeviceMetrics(history, extract)
	if len(samples) == 0 {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{
			"error": "no samples for metric " + metric + " in range",
		})
		return
	}
	window := aiCandidateFeatureWindow
	if ws := strings.TrimSpace(q.Get("window")); ws != "" {
		n, err := strconv.Atoi(ws)
		if err != nil || n <= 0 {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid window (positive integer)"})
			return
		}
		window = n
	}
	if window > len(samples) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "window larger than sample count",
		})
		return
	}
	values := make([]float64, len(samples))
	for i, smp := range samples {
		values[i] = smp.Value
	}
	sf, err := aiops.ExtractSeriesFeatures(values, window)
	if err != nil {
		// 窗口/序列约束已在上面预检，这里兜底如实回 422。
		paginate.WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	rolling := make([]metricRollingWindow, len(sf.Rolling))
	for i, rw := range sf.Rolling {
		rolling[i] = metricRollingWindow{
			Start: rw.Start, End: rw.End,
			Mean: rw.Mean, Std: rw.Std, Min: rw.Min, Max: rw.Max,
		}
	}
	cleaned := sf.CleanedIQR
	if cleaned == nil {
		cleaned = []float64{}
	}
	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"deviceID": device,
		"metric":   metric,
		"range":    rangeStr,
		"features": metricFeatures{
			Count:             sf.Count,
			Mean:              sf.Mean,
			Std:               sf.Std,
			Min:               sf.Min,
			Max:               sf.Max,
			TrendSlope:        sf.TrendSlope,
			SeasonalityPeriod: sf.SeasonalityPeriod,
			Rolling:           rolling,
			CleanedIQR:        cleaned,
		},
		"note": "特征库待建（时序库/特征库为 AI-12 规划项），当前为即席计算：" +
			"每次请求即时提取，不落特征库；特征向量仅作候选展示，不参与训练/推理",
	})
}
