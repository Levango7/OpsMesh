package aiops

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// forecasterBase 是测试采样点的公共起点。
var forecasterBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// forecasterSample 构造距 forecasterBase 第 day 天、值为 value 的采样点。
func forecasterSample(day int, value float64) MetricSample {
	return MetricSample{
		Timestamp: forecasterBase.Add(time.Duration(day) * 24 * time.Hour),
		Value:     value,
	}
}

// forecasterHorizon 返回距 forecasterBase 第 day 天的预测时刻。
func forecasterHorizon(day int) time.Time {
	return forecasterBase.Add(time.Duration(day) * 24 * time.Hour)
}

func TestCapacityForecaster(t *testing.T) {
	cases := []struct {
		name    string
		samples []MetricSample
		metric  string
		horizon time.Time
		wantErr error
		checkFn func(t *testing.T, got *CapacityForecast)
	}{
		{
			name:    "空序列",
			samples: nil,
			metric:  "cpu_usage",
			horizon: forecasterHorizon(30),
			wantErr: ErrForecastNoSamples,
		},
		{
			name:    "单点采样",
			samples: []MetricSample{forecasterSample(0, 42.5)},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(30),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				if got.PredictedValue != 42.5 {
					t.Fatalf("predicted=%v, want 42.5", got.PredictedValue)
				}
				if got.LowerBound != 42.5 || got.UpperBound != 42.5 {
					t.Fatalf("bounds=[%v,%v], want degenerate point estimate", got.LowerBound, got.UpperBound)
				}
				if got.Confidence != singleSampleConfidence {
					t.Fatalf("confidence=%v, want %v", got.Confidence, singleSampleConfidence)
				}
				if got.SlopePerDay != 0 {
					t.Fatalf("slope=%v, want 0", got.SlopePerDay)
				}
				if !strings.Contains(got.Basis, "1 个采样点") {
					t.Fatalf("basis=%q, want single-sample explanation", got.Basis)
				}
			},
		},
		{
			name: "上升趋势",
			samples: []MetricSample{
				forecasterSample(0, 10),
				forecasterSample(1, 12),
				forecasterSample(2, 13),
				forecasterSample(3, 16),
			},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(10),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				if got.SlopePerDay <= 0 {
					t.Fatalf("slope=%v, want positive", got.SlopePerDay)
				}
				if got.PredictedValue <= 16 {
					t.Fatalf("predicted=%v, want above last sample 16", got.PredictedValue)
				}
				if !(got.LowerBound < got.PredictedValue && got.PredictedValue < got.UpperBound) {
					t.Fatalf("bounds=[%v,%v] do not bracket predicted=%v", got.LowerBound, got.UpperBound, got.PredictedValue)
				}
				if got.SampleCount != 4 {
					t.Fatalf("sampleCount=%d, want 4", got.SampleCount)
				}
			},
		},
		{
			name: "下降趋势",
			samples: []MetricSample{
				forecasterSample(0, 80),
				forecasterSample(1, 70),
				forecasterSample(2, 60),
				forecasterSample(3, 50),
			},
			metric:  "mem_usage",
			horizon: forecasterHorizon(10),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				if got.SlopePerDay >= 0 {
					t.Fatalf("slope=%v, want negative", got.SlopePerDay)
				}
				if got.PredictedValue >= 50 {
					t.Fatalf("predicted=%v, want below last sample 50", got.PredictedValue)
				}
			},
		},
		{
			name: "平稳趋势",
			samples: []MetricSample{
				forecasterSample(0, 50),
				forecasterSample(1, 50),
				forecasterSample(2, 50),
				forecasterSample(3, 50),
			},
			metric:  "disk_usage",
			horizon: forecasterHorizon(30),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				if got.SlopePerDay != 0 {
					t.Fatalf("slope=%v, want 0", got.SlopePerDay)
				}
				if got.PredictedValue != 50 {
					t.Fatalf("predicted=%v, want 50", got.PredictedValue)
				}
				if got.LowerBound != 50 || got.UpperBound != 50 {
					t.Fatalf("bounds=[%v,%v], want [50,50]", got.LowerBound, got.UpperBound)
				}
			},
		},
		{
			name:    "置信区间随预测距离单调变宽",
			samples: noisyRisingSamples(),
			metric:  "cpu_usage",
			horizon: forecasterHorizon(30),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				widths := []float64{}
				for _, day := range []int{7, 30, 90} {
					fc, err := CapacityForecaster(noisyRisingSamples(), "cpu_usage", forecasterHorizon(day))
					if err != nil {
						t.Fatal(err)
					}
					widths = append(widths, fc.UpperBound-fc.LowerBound)
				}
				if !(widths[0] < widths[1] && widths[1] < widths[2]) {
					t.Fatalf("interval widths %v are not monotonically increasing with horizon", widths)
				}
			},
		},
		{
			name: "置信度字段范围",
			samples: []MetricSample{
				forecasterSample(0, 10),
				forecasterSample(1, 12),
				forecasterSample(2, 14),
				forecasterSample(3, 16),
			},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(30),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				if got.Confidence < 0.05 || got.Confidence > 0.95 {
					t.Fatalf("confidence=%v, want within [0.05,0.95]", got.Confidence)
				}
				if got.Basis == "" {
					t.Fatal("basis is empty")
				}
			},
		},
		{
			name: "乱序输入与有序输入结果一致",
			samples: []MetricSample{
				forecasterSample(3, 16),
				forecasterSample(0, 10),
				forecasterSample(2, 14),
				forecasterSample(1, 12),
			},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(10),
			checkFn: func(t *testing.T, got *CapacityForecast) {
				sorted, err := CapacityForecaster([]MetricSample{
					forecasterSample(0, 10),
					forecasterSample(1, 12),
					forecasterSample(2, 14),
					forecasterSample(3, 16),
				}, "cpu_usage", forecasterHorizon(10))
				if err != nil {
					t.Fatal(err)
				}
				if got.PredictedValue != sorted.PredictedValue || got.SlopePerDay != sorted.SlopePerDay {
					t.Fatalf("unsorted input differs: got (%v,%v), sorted (%v,%v)",
						got.PredictedValue, got.SlopePerDay, sorted.PredictedValue, sorted.SlopePerDay)
				}
			},
		},
		{
			name:    "预测时刻不晚于最后采样点",
			samples: []MetricSample{forecasterSample(0, 10), forecasterSample(1, 12)},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(1),
			wantErr: ErrForecastHorizonInPast,
		},
		{
			name: "采样值含 NaN",
			samples: []MetricSample{
				forecasterSample(0, 10),
				{Timestamp: forecasterBase.Add(24 * time.Hour), Value: math.NaN()},
			},
			metric:  "cpu_usage",
			horizon: forecasterHorizon(30),
			wantErr: ErrForecastInvalidSample,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CapacityForecaster(tc.samples, tc.metric, tc.horizon)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err=%v, want %v", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("result=%v, want nil on error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got == nil {
				t.Fatal("result is nil without error")
			}
			if got.Metric != tc.metric {
				t.Fatalf("metric=%q, want %q", got.Metric, tc.metric)
			}
			if !got.Horizon.Equal(tc.horizon) {
				t.Fatalf("horizon=%v, want %v", got.Horizon, tc.horizon)
			}
			if tc.checkFn != nil {
				tc.checkFn(t, got)
			}
		})
	}
}

// noisyRisingSamples 构造带噪声的上升序列，供区间宽度单调性用例复用。
func noisyRisingSamples() []MetricSample {
	return []MetricSample{
		forecasterSample(0, 20),
		forecasterSample(1, 22),
		forecasterSample(2, 21),
		forecasterSample(3, 25),
		forecasterSample(4, 26),
		forecasterSample(5, 24),
		forecasterSample(6, 28),
	}
}

func TestCapacityForecasterConfidenceScales(t *testing.T) {
	// 完美拟合下，样本量越大置信度越高。
	small, err := CapacityForecaster([]MetricSample{
		forecasterSample(0, 10),
		forecasterSample(1, 12),
	}, "cpu_usage", forecasterHorizon(30))
	if err != nil {
		t.Fatal(err)
	}
	large, err := CapacityForecaster([]MetricSample{
		forecasterSample(0, 10),
		forecasterSample(1, 12),
		forecasterSample(2, 14),
		forecasterSample(3, 16),
		forecasterSample(4, 18),
		forecasterSample(5, 20),
		forecasterSample(6, 22),
		forecasterSample(7, 24),
		forecasterSample(8, 26),
		forecasterSample(9, 28),
	}, "cpu_usage", forecasterHorizon(30))
	if err != nil {
		t.Fatal(err)
	}
	if small.Confidence >= large.Confidence {
		t.Fatalf("confidence small=%v large=%v, want large > small", small.Confidence, large.Confidence)
	}

	// 拟合越差，置信度越低。
	noisy, err := CapacityForecaster([]MetricSample{
		forecasterSample(0, 10),
		forecasterSample(1, 40),
		forecasterSample(2, 5),
		forecasterSample(3, 45),
		forecasterSample(4, 8),
		forecasterSample(5, 50),
		forecasterSample(6, 3),
		forecasterSample(7, 48),
		forecasterSample(8, 7),
		forecasterSample(9, 46),
	}, "cpu_usage", forecasterHorizon(30))
	if err != nil {
		t.Fatal(err)
	}
	if noisy.Confidence >= large.Confidence {
		t.Fatalf("confidence noisy=%v clean=%v, want clean > noisy", noisy.Confidence, large.Confidence)
	}
}

func TestMetricSamplesFromDeviceMetrics(t *testing.T) {
	cpuUsage := func(m proto.DeviceMetrics) (float64, bool) {
		if m.CPU.Cores <= 0 {
			return 0, false // 无 CPU 采集块
		}
		return m.CPU.Usage, true
	}

	history := []proto.DeviceMetrics{
		{CollectedAt: forecasterBase.Add(48 * time.Hour), CPU: proto.CPUMetrics{Cores: 4, Usage: 55}},
		{CollectedAt: forecasterBase, CPU: proto.CPUMetrics{Cores: 4, Usage: 45}},
		{CollectedAt: forecasterBase.Add(24 * time.Hour)}, // 无 CPU 数据，应跳过
	}

	got := MetricSamplesFromDeviceMetrics(history, cpuUsage)
	if len(got) != 2 {
		t.Fatalf("samples=%d, want 2", len(got))
	}
	if !got[0].Timestamp.Equal(forecasterBase) || got[0].Value != 45 {
		t.Fatalf("first sample=%v/%v, want %v/45", got[0].Timestamp, got[0].Value, forecasterBase)
	}
	if !got[1].Timestamp.Equal(forecasterBase.Add(48*time.Hour)) || got[1].Value != 55 {
		t.Fatalf("second sample=%v/%v, want +48h/55", got[1].Timestamp, got[1].Value)
	}

	// 空历史与 nil 提取器返回 nil。
	if out := MetricSamplesFromDeviceMetrics(nil, cpuUsage); out != nil {
		t.Fatalf("nil history: got %v, want nil", out)
	}
	if out := MetricSamplesFromDeviceMetrics(history, nil); out != nil {
		t.Fatalf("nil extractor: got %v, want nil", out)
	}

	// 适配器输出可直接喂给 CapacityForecaster。
	fc, err := CapacityForecaster(got, "cpu_usage", forecasterHorizon(30))
	if err != nil {
		t.Fatal(err)
	}
	if fc.SampleCount != 2 {
		t.Fatalf("sampleCount=%d, want 2", fc.SampleCount)
	}
	if fc.SlopePerDay <= 0 {
		t.Fatalf("slope=%v, want positive (45→55 over 2 days)", fc.SlopePerDay)
	}
}
