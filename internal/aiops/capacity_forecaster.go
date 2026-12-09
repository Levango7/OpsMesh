package aiops

// capacity_forecaster.go 实现 AI-07 容量预测（Phase 3 规划项）的真实算法。
//
// 背景：internal/controlplane/capacity_ops.go 的 forecast 动作目前是
// echo 占位（固定输出 "CPU growth: ~2%/month" 等），没有任何真实计算。
// 本文件提供确定性的纯函数预测器，替换该占位的算法部分；controlplane
// 的派发路径接线属于后续工作，本文件不触碰它。
//
// 算法：普通最小二乘线性回归 + 趋势外推。
//   - 自变量 x = 采样点距首个采样点的天数；
//   - 预测值 = 回归直线在预测时刻的取值；
//   - 置信区间 = 95% 预测区间（正态近似，z=1.96），宽度随预测点
//     偏离样本中心而增大——外推越远，区间越宽；
//   - 置信度由样本量与拟合优度（R²）推导，确定性可复现。
//
// 约束：纯 Go 标准库，无外部依赖；无 I/O、无全局状态；相同输入恒定
// 得到相同输出。

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// 容量预测错误。
var (
	// ErrForecastNoSamples 历史序列为空，无法预测。
	ErrForecastNoSamples = errors.New("aiops: capacity forecast requires at least one metric sample")
	// ErrForecastInvalidSample 采样点含非有限值（NaN/Inf）。
	ErrForecastInvalidSample = errors.New("aiops: metric sample value must be finite")
	// ErrForecastHorizonInPast 预测时刻不晚于最后采样点：预测必须向前看。
	ErrForecastHorizonInPast = errors.New("aiops: forecast horizon must be after the latest sample")
)

// 容量预测常量。
const (
	// forecastZ95 是 95% 预测区间的正态近似分位数。
	//
	// 注意：小样本下严格应使用 t 分布分位数；这里用固定 z 值保持
	// 实现为纯标准库且结果确定可复现，区间宽度会略偏窄。该近似在
	// 接线时通过文档说明，不引入统计依赖。
	forecastZ95 = 1.96
	// forecastConfidenceSamples 置信度样本量权重达到饱和的采样点数。
	forecastConfidenceSamples = 10
	// singleSampleConfidence 仅有一个采样点时的置信度：没有趋势证据，
	// 预测只是重复最近观测值。
	singleSampleConfidence = 0.1
)

// MetricSample 历史指标采样点：一次采集的时间戳与指标值。
type MetricSample struct {
	Timestamp time.Time
	Value     float64
}

// CapacityForecast 容量预测结果。
type CapacityForecast struct {
	// Metric 指标名（如 "cpu_usage"），由调用方传入，原样回显。
	Metric string `json:"metric"`
	// SampleCount 参与回归的采样点数。
	SampleCount int `json:"sampleCount"`
	// Horizon 预测目标时刻。
	Horizon time.Time `json:"horizon"`
	// PredictedValue 预测值。
	PredictedValue float64 `json:"predictedValue"`
	// LowerBound 置信区间下界。
	LowerBound float64 `json:"lowerBound"`
	// UpperBound 置信区间上界。
	UpperBound float64 `json:"upperBound"`
	// Confidence 置信度，取值 [0.05, 0.95]，由样本量与拟合优度推导。
	Confidence float64 `json:"confidence"`
	// SlopePerDay 趋势斜率（指标值/天），平稳序列为 0。
	SlopePerDay float64 `json:"slopePerDay"`
	// Basis 依据解释（人类可读，可直接展示给审批人）。
	Basis string `json:"basis"`
}

// CapacityForecaster 对历史指标序列做容量预测。
//
// 纯函数：输入历史采样点（时间戳+值）、指标名与预测时刻，输出预测值、
// 95% 置信区间、置信度与依据解释。相同输入恒定得到相同输出。
//
// 行为约定：
//   - 空序列 → ErrForecastNoSamples；
//   - 采样值含 NaN/Inf → ErrForecastInvalidSample；
//   - horizon 不晚于最后采样点 → ErrForecastHorizonInPast（预测必须向前看）；
//   - 仅 1 个采样点 → 预测值=该点值，区间退化为点估计，置信度取
//     singleSampleConfidence；
//   - 2 个及以上采样点 → 线性回归外推；输入会先按时间戳升序排序，
//     乱序输入与有序输入得到相同结果。
func CapacityForecaster(samples []MetricSample, metric string, horizon time.Time) (*CapacityForecast, error) {
	if len(samples) == 0 {
		return nil, ErrForecastNoSamples
	}

	clean := make([]MetricSample, 0, len(samples))
	for _, s := range samples {
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			return nil, ErrForecastInvalidSample
		}
		clean = append(clean, s)
	}
	sort.SliceStable(clean, func(i, j int) bool {
		return clean[i].Timestamp.Before(clean[j].Timestamp)
	})

	latest := clean[len(clean)-1]
	if !horizon.After(latest.Timestamp) {
		return nil, ErrForecastHorizonInPast
	}

	// 单点：无趋势可外推，预测值沿用最近观测值。
	if len(clean) == 1 {
		value := clean[0].Value
		return &CapacityForecast{
			Metric:         metric,
			SampleCount:    1,
			Horizon:        horizon,
			PredictedValue: value,
			LowerBound:     value,
			UpperBound:     value,
			Confidence:     singleSampleConfidence,
			SlopePerDay:    0,
			Basis: fmt.Sprintf(
				"仅 1 个采样点，无趋势信息可外推；预测值沿用最近观测值 %.4f，置信区间退化为点估计",
				value,
			),
		}, nil
	}

	n := len(clean)
	origin := clean[0].Timestamp
	days := func(ts time.Time) float64 {
		return ts.Sub(origin).Hours() / 24
	}

	var sumX, sumY, sumXX, sumXY float64
	for _, s := range clean {
		x := days(s.Timestamp)
		sumX += x
		sumY += s.Value
		sumXX += x * x
		sumXY += x * s.Value
	}
	meanX := sumX / float64(n)
	meanY := sumY / float64(n)
	sxx := sumXX - float64(n)*meanX*meanX
	sxy := sumXY - float64(n)*meanX*meanY

	// sxx == 0 表示所有采样点时间戳相同，无法定义趋势：退回均值模型。
	slope := 0.0
	intercept := meanY
	if sxx > 0 {
		slope = sxy / sxx
		intercept = meanY - slope*meanX
	}

	var ssRes, ssTot float64
	for _, s := range clean {
		fit := intercept + slope*days(s.Timestamp)
		res := s.Value - fit
		ssRes += res * res
		d := s.Value - meanY
		ssTot += d * d
	}
	// 残差标准差：自由度 n-2；n<3 时残差恒为 0（两点必完美拟合）。
	residualStd := 0.0
	if denom := float64(n - 2); denom > 0 {
		residualStd = math.Sqrt(ssRes / denom)
	}

	// 拟合优度 R²。常数序列（ssTot==0）视为完美拟合；数值噪声导致
	// 的负 R² 截断为 0。
	r2 := 1.0
	if ssTot > 0 {
		r2 = 1 - ssRes/ssTot
	}
	r2 = math.Max(0, math.Min(1, r2))

	// 95% 预测区间：宽度随预测点偏离样本中心而增大。
	varianceTerm := 1 + 1/float64(n)
	if sxx > 0 {
		varianceTerm += (days(horizon) - meanX) * (days(horizon) - meanX) / sxx
	}
	halfWidth := forecastZ95 * residualStd * math.Sqrt(varianceTerm)

	predicted := intercept + slope*days(horizon)

	// 置信度 = (0.2 + 0.8*R²) × 样本量权重，截断到 [0.05, 0.95]。
	sampleFactor := 1.0
	if n < forecastConfidenceSamples {
		sampleFactor = float64(n) / forecastConfidenceSamples
	}
	confidence := (0.2 + 0.8*r2) * sampleFactor
	confidence = math.Max(0.05, math.Min(0.95, confidence))

	spanDays := days(latest.Timestamp)
	basis := fmt.Sprintf(
		"%d 个采样点线性回归外推（%.1f 天窗口）：斜率 %+.4f/天，R²=%.3f，95%% 预测区间 ±%.4f",
		n, spanDays, slope, r2, halfWidth,
	)
	if n == 2 {
		basis += "；仅 2 个采样点，回归完美拟合，区间宽度为 0（不代表真实不确定性低）"
	} else if residualStd == 0 {
		basis += "；残差为 0，序列完全落在回归直线上"
	}
	basis += "；外推越远区间越宽，预测仅作容量规划参考"

	return &CapacityForecast{
		Metric:         metric,
		SampleCount:    n,
		Horizon:        horizon,
		PredictedValue: predicted,
		LowerBound:     predicted - halfWidth,
		UpperBound:     predicted + halfWidth,
		Confidence:     confidence,
		SlopePerDay:    slope,
		Basis:          basis,
	}, nil
}

// DeviceMetricExtractor 从一条 DeviceMetrics 提取一个容量指标值。
// ok=false 表示该条记录不含此指标（如某次采集缺 CPU 块）。
type DeviceMetricExtractor func(m proto.DeviceMetrics) (value float64, ok bool)

// MetricSamplesFromDeviceMetrics 把 DeviceMetrics 历史转换成
// CapacityForecaster 的输入。
//
// 行为约定：
//   - 按 CollectedAt 升序排序；
//   - 跳过不含目标指标的记录（extractor 返回 ok=false）；
//   - history 为空或 extractor 为 nil 时返回 nil。
func MetricSamplesFromDeviceMetrics(history []proto.DeviceMetrics, extract DeviceMetricExtractor) []MetricSample {
	if len(history) == 0 || extract == nil {
		return nil
	}
	samples := make([]MetricSample, 0, len(history))
	for _, m := range history {
		value, ok := extract(m)
		if !ok {
			continue
		}
		samples = append(samples, MetricSample{Timestamp: m.CollectedAt, Value: value})
	}
	sort.SliceStable(samples, func(i, j int) bool {
		return samples[i].Timestamp.Before(samples[j].Timestamp)
	})
	return samples
}
