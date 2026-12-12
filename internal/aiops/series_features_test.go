package aiops

import (
	"errors"
	"math"
	"testing"
)

const eps = 1e-9

func approx(a, b float64) bool {
	return math.Abs(a-b) <= eps
}

func approxSlice(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !approx(a[i], b[i]) {
			return false
		}
	}
	return true
}

func TestRollingStats(t *testing.T) {
	got, err := RollingStats([]float64{1, 2, 3, 4, 5}, 3)
	if err != nil {
		t.Fatalf("RollingStats: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("windows = %d, want 3", len(got))
	}
	want := []RollingWindow{
		{Start: 0, End: 2, Mean: 2, Std: math.Sqrt(2.0 / 3.0), Min: 1, Max: 3},
		{Start: 1, End: 3, Mean: 3, Std: math.Sqrt(2.0 / 3.0), Min: 2, Max: 4},
		{Start: 2, End: 4, Mean: 4, Std: math.Sqrt(2.0 / 3.0), Min: 3, Max: 5},
	}
	for i := range want {
		if got[i].Start != want[i].Start || got[i].End != want[i].End {
			t.Fatalf("window %d range = [%d,%d], want [%d,%d]", i, got[i].Start, got[i].End, want[i].Start, want[i].End)
		}
		if !approx(got[i].Mean, want[i].Mean) || !approx(got[i].Std, want[i].Std) {
			t.Fatalf("window %d mean/std = %v/%v, want %v/%v", i, got[i].Mean, got[i].Std, want[i].Mean, want[i].Std)
		}
		if got[i].Min != want[i].Min || got[i].Max != want[i].Max {
			t.Fatalf("window %d min/max = %v/%v, want %v/%v", i, got[i].Min, got[i].Max, want[i].Min, want[i].Max)
		}
	}
}

func TestRollingStatsFullWindow(t *testing.T) {
	got, err := RollingStats([]float64{2, 4, 6}, 3)
	if err != nil {
		t.Fatalf("RollingStats: %v", err)
	}
	if len(got) != 1 || got[0].Mean != 4 || got[0].Min != 2 || got[0].Max != 6 {
		t.Fatalf("full window = %+v, want single window mean=4 min=2 max=6", got)
	}
}

func TestRollingStatsErrors(t *testing.T) {
	if _, err := RollingStats(nil, 3); !errors.Is(err, ErrSeriesEmpty) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := RollingStats([]float64{1, 2}, 0); !errors.Is(err, ErrSeriesWindowInvalid) {
		t.Fatalf("window=0 err = %v", err)
	}
	if _, err := RollingStats([]float64{1, 2}, 3); !errors.Is(err, ErrSeriesWindowInvalid) {
		t.Fatalf("window>len err = %v", err)
	}
}

func TestTrendSlope(t *testing.T) {
	cases := []struct {
		name string
		in   []float64
		want float64
	}{
		{"unit", []float64{1, 2, 3, 4, 5}, 1},
		{"double", []float64{2, 4, 6, 8}, 2},
		{"down", []float64{5, 4, 3, 2, 1}, -1},
		{"constant", []float64{7, 7, 7, 7}, 0},
	}
	for _, c := range cases {
		got, err := TrendSlope(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !approx(got, c.want) {
			t.Fatalf("%s: slope = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTrendSlopeErrors(t *testing.T) {
	if _, err := TrendSlope(nil); !errors.Is(err, ErrSeriesEmpty) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := TrendSlope([]float64{1}); !errors.Is(err, ErrSeriesTooShort) {
		t.Fatalf("single err = %v", err)
	}
}

func TestZScoreNormalize(t *testing.T) {
	got, err := ZScoreNormalize([]float64{1, 2, 3})
	if err != nil {
		t.Fatalf("ZScoreNormalize: %v", err)
	}
	want := []float64{-math.Sqrt(1.5), 0, math.Sqrt(1.5)}
	if !approxSlice(got, want) {
		t.Fatalf("z = %v, want %v", got, want)
	}
}

func TestZScoreNormalizeZeroVariance(t *testing.T) {
	if _, err := ZScoreNormalize([]float64{5, 5, 5}); !errors.Is(err, ErrSeriesZeroVariance) {
		t.Fatalf("err = %v, want ErrSeriesZeroVariance", err)
	}
}

func TestMinMaxNormalize(t *testing.T) {
	got, err := MinMaxNormalize([]float64{1, 2, 3})
	if err != nil {
		t.Fatalf("MinMaxNormalize: %v", err)
	}
	if !approxSlice(got, []float64{0, 0.5, 1}) {
		t.Fatalf("minmax = %v, want [0 0.5 1]", got)
	}
}

func TestMinMaxNormalizeZeroRange(t *testing.T) {
	if _, err := MinMaxNormalize([]float64{4, 4, 4}); !errors.Is(err, ErrSeriesZeroRange) {
		t.Fatalf("err = %v, want ErrSeriesZeroRange", err)
	}
}

func TestCleanIQR(t *testing.T) {
	got, err := CleanIQR([]float64{1, 2, 3, 4, 5, 100}, 1.5)
	if err != nil {
		t.Fatalf("CleanIQR: %v", err)
	}
	if !approxSlice(got, []float64{1, 2, 3, 4, 5}) {
		t.Fatalf("cleaned = %v, want [1 2 3 4 5]", got)
	}
}

func TestCleanIQRErrors(t *testing.T) {
	if _, err := CleanIQR(nil, 1.5); !errors.Is(err, ErrSeriesEmpty) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := CleanIQR([]float64{1, 2}, 0); !errors.Is(err, ErrSeriesWindowInvalid) {
		t.Fatalf("k=0 err = %v", err)
	}
}

func TestCleanSigma(t *testing.T) {
	// [1,2,3,4,5,100] with k=2: mean≈19.17, std≈36.19,
	// μ±2σ ≈ [-53.2, 91.6] → 100 removed.
	got, err := CleanSigma([]float64{1, 2, 3, 4, 5, 100}, 2)
	if err != nil {
		t.Fatalf("CleanSigma: %v", err)
	}
	if !approxSlice(got, []float64{1, 2, 3, 4, 5}) {
		t.Fatalf("cleaned = %v, want [1 2 3 4 5]", got)
	}
}

func TestSeasonalityPeriod(t *testing.T) {
	// Period-4 pattern repeated.
	got, err := SeasonalityPeriod([]float64{1, 2, 3, 4, 1, 2, 3, 4, 1, 2, 3, 4})
	if err != nil {
		t.Fatalf("SeasonalityPeriod: %v", err)
	}
	if got != 4 {
		t.Fatalf("period = %d, want 4", got)
	}
}

func TestSeasonalityPeriodErrors(t *testing.T) {
	if _, err := SeasonalityPeriod([]float64{1, 2, 3}); !errors.Is(err, ErrSeriesNoPeriod) {
		t.Fatalf("short err = %v", err)
	}
	if _, err := SeasonalityPeriod([]float64{5, 5, 5, 5}); !errors.Is(err, ErrSeriesNoPeriod) {
		t.Fatalf("constant err = %v", err)
	}
}

func TestExtractSeriesFeatures(t *testing.T) {
	f, err := ExtractSeriesFeatures([]float64{1, 2, 3, 4, 5, 6}, 3)
	if err != nil {
		t.Fatalf("ExtractSeriesFeatures: %v", err)
	}
	if f.Count != 6 {
		t.Fatalf("count = %d, want 6", f.Count)
	}
	if !approx(f.Mean, 3.5) || !approx(f.Min, 1) || !approx(f.Max, 6) {
		t.Fatalf("mean/min/max = %v/%v/%v, want 3.5/1/6", f.Mean, f.Min, f.Max)
	}
	if !approx(f.TrendSlope, 1) {
		t.Fatalf("trend = %v, want 1", f.TrendSlope)
	}
	if len(f.Rolling) != 4 {
		t.Fatalf("rolling windows = %d, want 4", len(f.Rolling))
	}
	if !approxSlice(f.CleanedIQR, []float64{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("cleaned = %v, want full series", f.CleanedIQR)
	}
}

func TestExtractSeriesFeaturesErrors(t *testing.T) {
	if _, err := ExtractSeriesFeatures(nil, 3); !errors.Is(err, ErrSeriesEmpty) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := ExtractSeriesFeatures([]float64{1, 2}, 0); !errors.Is(err, ErrSeriesWindowInvalid) {
		t.Fatalf("window=0 err = %v", err)
	}
}

func TestExtractSeriesFeaturesDeterministic(t *testing.T) {
	in := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	a, err := ExtractSeriesFeatures(in, 4)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 20; i++ {
		b, err := ExtractSeriesFeatures(in, 4)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		if a.Mean != b.Mean || a.Std != b.Std || a.TrendSlope != b.TrendSlope ||
			len(a.Rolling) != len(b.Rolling) {
			t.Fatalf("run%v non-deterministic", i)
		}
	}
}
