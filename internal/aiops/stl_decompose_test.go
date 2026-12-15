package aiops

import (
	"math"
	"testing"
)

// maxAbsDiff 返回两等长序列逐元素差的最大绝对值。
func maxAbsDiff(a, b []float64) float64 {
	m := 0.0
	for i := range a {
		d := math.Abs(a[i] - b[i])
		if d > m {
			m = d
		}
	}
	return m
}

func TestSTLDecomposeReconstruction(t *testing.T) {
	// 构造确定性混合序列：线性趋势 + 周期 4 正弦 + 噪声。
	y := make([]float64, 40)
	for i := range y {
		y[i] = 2.0 + 0.5*float64(i) + 3.0*math.Sin(2*math.Pi*float64(i)/4) + math.Sin(float64(i))
	}
	r, err := STLDecompose(y, 4, 5, 7, false)
	if err != nil {
		t.Fatalf("STLDecompose: %v", err)
	}
	if len(r.Trend) != 40 || len(r.Seasonal) != 40 || len(r.Remainder) != 40 {
		t.Fatalf("length mismatch: trend=%d seasonal=%d remainder=%d", len(r.Trend), len(r.Seasonal), len(r.Remainder))
	}
	for i := range y {
		got := r.Trend[i] + r.Seasonal[i] + r.Remainder[i]
		if math.Abs(got-y[i]) > 1e-9 {
			t.Fatalf("reconstruction failed at %d: got %v want %v", i, got, y[i])
		}
	}
}

func TestSTLDecomposeLinearTrend(t *testing.T) {
	// 纯线性趋势 + 常数：季节分量应接近 0，趋势应接近原序列。
	n := 30
	y := make([]float64, n)
	for i := range y {
		y[i] = 1.5 + 0.7*float64(i)
	}
	r, err := STLDecompose(y, 5, 5, 9, false)
	if err != nil {
		t.Fatalf("STLDecompose: %v", err)
	}
	// 纯线性输入不应产生显著季节分量；边界滑动平均的
	// 非对称泄漏只产生小幅值季节（远小于趋势跨度）。
	if s := maxAbsDiff(r.Seasonal, make([]float64, n)); s > 1.0 {
		t.Fatalf("seasonal not near zero: max=%v", s)
	}
	if d := maxAbsDiff(r.Trend, y); d > 1.0 {
		t.Fatalf("trend deviates: max diff=%v", d)
	}
	if d := maxAbsDiff(r.Remainder, make([]float64, n)); d > 1.0 {
		t.Fatalf("remainder not near zero: max=%v", d)
	}
}

func TestSTLDecomposePeriodic(t *testing.T) {
	// 周期模式（seasonalWindow=0）：季节分量应捕捉完整正弦。
	n := 24
	period := 4
	y := make([]float64, n)
	wantSeasonal := make([]float64, n)
	for i := range y {
		wantSeasonal[i] = 4.0 * math.Sin(2*math.Pi*float64(i)/float64(period))
		y[i] = 10.0 + wantSeasonal[i]
	}
	r, err := STLDecompose(y, period, 0, 7, false)
	if err != nil {
		t.Fatalf("STLDecompose: %v", err)
	}
	// 趋势应贴近常数 10，季节分量应贴近正弦。
	for i := range y {
		if math.Abs(r.Trend[i]-10.0) > 0.5 {
			t.Fatalf("trend not flat at %d: got %v", i, r.Trend[i])
		}
		if math.Abs(r.Seasonal[i]-wantSeasonal[i]) > 1.0 {
			t.Fatalf("seasonal mismatch at %d: got %v want %v", i, r.Seasonal[i], wantSeasonal[i])
		}
	}
}

func TestSTLDecomposeRobustOutlier(t *testing.T) {
	// 鲁棒模式应抑制单个离群点对趋势的污染。
	n := 40
	period := 5
	base := make([]float64, n)
	for i := range base {
		base[i] = 3.0 + 0.2*float64(i) + math.Sin(2*math.Pi*float64(i)/float64(period))
	}
	withOutlier := append([]float64(nil), base...)
	withOutlier[20] += 500.0

	plain, err := STLDecompose(append([]float64(nil), base...), period, 5, 9, false)
	if err != nil {
		t.Fatalf("plain: %v", err)
	}
	robust, err := STLDecompose(withOutlier, period, 5, 9, true)
	if err != nil {
		t.Fatalf("robust: %v", err)
	}
	// 离群点附近鲁棒趋势不应被抬升超过无离群趋势。
	for _, i := range []int{18, 19, 20, 21, 22} {
		if robust.Trend[i] > plain.Trend[i]+5.0 {
			t.Fatalf("robust trend contaminated at %d: robust=%v plain=%v", i, robust.Trend[i], plain.Trend[i])
		}
	}
}

func TestSTLDecomposeValidation(t *testing.T) {
	cases := []struct {
		name string
		y    []float64
		per  int
		sw   int
		tw   int
		want error
	}{
		{"empty", nil, 4, 5, 7, ErrSTLNoSamples},
		{"period1", []float64{1, 2, 3, 4}, 1, 5, 7, ErrSTLInvalidPeriod},
		{"tooShort", []float64{1, 2, 3, 4}, 3, 5, 7, ErrSTLTooShort},
		{"seasonalEven", []float64{1, 2, 3, 4, 5, 6}, 3, 4, 7, ErrSTLInvalidWindow},
		{"seasonalTooSmall", []float64{1, 2, 3, 4, 5, 6}, 3, 2, 7, ErrSTLInvalidWindow},
		{"trendEven", []float64{1, 2, 3, 4, 5, 6}, 3, 5, 8, ErrSTLInvalidWindow},
		{"trendTooSmall", []float64{1, 2, 3, 4, 5, 6}, 3, 5, 2, ErrSTLInvalidWindow},
	}
	for _, c := range cases {
		if _, err := STLDecompose(c.y, c.per, c.sw, c.tw, false); err != c.want {
			t.Errorf("%s: got %v want %v", c.name, err, c.want)
		}
	}
}
