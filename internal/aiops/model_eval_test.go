package aiops

import (
	"errors"
	"math"
	"testing"
)

func TestMetricsFromConfusionMatrix(t *testing.T) {
	m := MetricsFromConfusionMatrix(ConfusionMatrix{TP: 50, TN: 30, FP: 10, FN: 10})
	if !approx(m.Accuracy, 0.8) {
		t.Fatalf("accuracy = %v, want 0.8", m.Accuracy)
	}
	if !approx(m.Precision, 50.0/60.0) {
		t.Fatalf("precision = %v, want %v", m.Precision, 50.0/60.0)
	}
	if !approx(m.Recall, 50.0/60.0) {
		t.Fatalf("recall = %v, want %v", m.Recall, 50.0/60.0)
	}
	if !approx(m.F1, 50.0/60.0) {
		t.Fatalf("f1 = %v, want %v", m.F1, 50.0/60.0)
	}
	if !approx(m.FPR, 0.25) {
		t.Fatalf("fpr = %v, want 0.25", m.FPR)
	}
	if !approx(m.FNR, 10.0/60.0) {
		t.Fatalf("fnr = %v, want %v", m.FNR, 10.0/60.0)
	}
}

func TestMetricsFromConfusionMatrixAllZero(t *testing.T) {
	m := MetricsFromConfusionMatrix(ConfusionMatrix{})
	if m.Accuracy != 0 || m.Precision != 0 || m.Recall != 0 || m.F1 != 0 || m.FPR != 0 || m.FNR != 0 {
		t.Fatalf("all-zero matrix should yield zero metrics, got %+v", m)
	}
}

func TestMAPE(t *testing.T) {
	got, err := MAPE([]float64{10, 20, 30}, []float64{11, 19, 33})
	if err != nil {
		t.Fatalf("MAPE: %v", err)
	}
	// (0.1 + 0.05 + 0.1) / 3
	if !approx(got, 0.25/3.0) {
		t.Fatalf("mape = %v, want %v", got, 0.25/3.0)
	}
}

func TestMAPEZeroActual(t *testing.T) {
	if _, err := MAPE([]float64{0, 10}, []float64{1, 10}); !errors.Is(err, ErrEvalZeroActual) {
		t.Fatalf("err = %v, want ErrEvalZeroActual", err)
	}
}

func TestMAPELengthMismatch(t *testing.T) {
	if _, err := MAPE([]float64{1, 2}, []float64{1}); !errors.Is(err, ErrEvalLengthMismatch) {
		t.Fatalf("err = %v, want ErrEvalLengthMismatch", err)
	}
}

func TestRMSE(t *testing.T) {
	got, err := RMSE([]float64{1, 2, 3}, []float64{1, 2, 5})
	if err != nil {
		t.Fatalf("RMSE: %v", err)
	}
	if !approx(got, math.Sqrt(4.0/3.0)) {
		t.Fatalf("rmse = %v, want %v", got, math.Sqrt(4.0/3.0))
	}
}

func TestPercentile(t *testing.T) {
	in := []float64{5, 1, 3, 2, 4}
	cases := []struct {
		p    float64
		want float64
	}{
		{0, 1},
		{50, 3},
		{95, 4.8},
		{100, 5},
	}
	for _, c := range cases {
		got, err := Percentile(in, c.p)
		if err != nil {
			t.Fatalf("Percentile(%v): %v", c.p, err)
		}
		if !approx(got, c.want) {
			t.Fatalf("Percentile(%v) = %v, want %v", c.p, got, c.want)
		}
	}
	// 原切片不被修改。
	if in[0] != 5 {
		t.Fatalf("input mutated: %v", in)
	}
}

func TestPercentileErrors(t *testing.T) {
	if _, err := Percentile(nil, 50); !errors.Is(err, ErrEvalEmptySamples) {
		t.Fatalf("empty err = %v", err)
	}
	if _, err := Percentile([]float64{1}, 150); !errors.Is(err, ErrEvalInvalidPercentile) {
		t.Fatalf("p>100 err = %v", err)
	}
}

func TestBucketByDeviceID(t *testing.T) {
	ids := []string{"dev-1", "dev-2", "dev-3", "dev-4", "dev-5"}
	buckets, err := BucketByDeviceID(ids, 4)
	if err != nil {
		t.Fatalf("BucketByDeviceID: %v", err)
	}
	if len(buckets) != len(ids) {
		t.Fatalf("got %d buckets, want %d", len(buckets), len(ids))
	}
	for _, b := range buckets {
		if b < 0 || b >= 4 {
			t.Fatalf("bucket %d out of [0,4)", b)
		}
	}
	// 相同 deviceID 恒定同桶。
	again, err := BucketByDeviceID(ids, 4)
	if err != nil {
		t.Fatalf("repeat: %v", err)
	}
	for i := range ids {
		if buckets[i] != again[i] {
			t.Fatalf("non-deterministic bucket for %v", ids[i])
		}
	}
}

func TestBucketByDeviceIDErrors(t *testing.T) {
	if _, err := BucketByDeviceID([]string{"d"}, 0); !errors.Is(err, ErrEvalInvalidBuckets) {
		t.Fatalf("err = %v, want ErrEvalInvalidBuckets", err)
	}
}

func TestWelchTTest(t *testing.T) {
	a := []float64{1, 2, 3, 4, 5}
	b := []float64{6, 7, 8, 9, 10}
	tStat, pValue, df, err := WelchTTest(a, b)
	if err != nil {
		t.Fatalf("WelchTTest: %v", err)
	}
	if !approx(tStat, -5) {
		t.Fatalf("t = %v, want -5", tStat)
	}
	if !approx(df, 8) {
		t.Fatalf("df = %v, want 8", df)
	}
	if pValue >= 0.05 {
		t.Fatalf("p = %v, want < 0.05", pValue)
	}
}

func TestWelchTTestErrors(t *testing.T) {
	if _, _, _, err := WelchTTest([]float64{1}, []float64{1, 2}); !errors.Is(err, ErrEvalInsufficientSamples) {
		t.Fatalf("short err = %v", err)
	}
	if _, _, _, err := WelchTTest([]float64{5, 5}, []float64{5, 5}); !errors.Is(err, ErrEvalZeroVariance) {
		t.Fatalf("zero-var err = %v", err)
	}
}

func TestMannWhitneyU(t *testing.T) {
	a := []float64{1, 2, 3, 4}
	b := []float64{5, 6, 7, 8}
	u, pValue, err := MannWhitneyU(a, b)
	if err != nil {
		t.Fatalf("MannWhitneyU: %v", err)
	}
	if !approx(u, 0) {
		t.Fatalf("u = %v, want 0", u)
	}
	if pValue >= 0.05 {
		t.Fatalf("p = %v, want < 0.05", pValue)
	}
}

func TestMannWhitneyUTies(t *testing.T) {
	// 含结：a=[1,1,2], b=[2,3,3]。平均秩处理。
	a := []float64{1, 1, 2}
	b := []float64{2, 3, 3}
	if _, _, err := MannWhitneyU(a, b); err != nil {
		t.Fatalf("MannWhitneyU ties: %v", err)
	}
}

func TestMannWhitneyUErrors(t *testing.T) {
	if _, _, err := MannWhitneyU([]float64{1}, []float64{1, 2}); !errors.Is(err, ErrEvalInsufficientSamples) {
		t.Fatalf("short err = %v", err)
	}
}

func TestSignificanceDeterministic(t *testing.T) {
	a := []float64{1.1, 2.2, 3.3, 4.4, 5.5}
	b := []float64{2.1, 3.2, 4.3, 5.4, 6.5}
	t1, p1, df1, err := WelchTTest(a, b)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 20; i++ {
		t2, p2, df2, err := WelchTTest(a, b)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		if t1 != t2 || p1 != p2 || df1 != df2 {
			t.Fatalf("run%v non-deterministic", i)
		}
	}
}
