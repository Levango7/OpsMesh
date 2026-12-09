package alertengine

import (
	"errors"
	"math"
	"testing"
)

// TestDetectLOFUniform 守护：均匀序列内点 LOF 接近 1 且不判异常；
// 端点因单侧邻域密度偏低而分数偏高，但须有界。
func TestDetectLOFUniform(t *testing.T) {
	values := make([]float64, 20)
	for i := range values {
		values[i] = float64(i)
	}
	results, err := DetectLOF(values, 5, 1.5)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	if len(results) != len(values) {
		t.Fatalf("results=%d, want %d", len(results), len(values))
	}
	for i, r := range results {
		if r.Score > 3.0 {
			t.Fatalf("uniform score at %d = %.3f, want bounded", i, r.Score)
		}
		if i > 0 && i < len(results)-1 {
			// 内点：双侧邻域对称，应接近 1 且不判异常
			if r.IsAnomaly {
				t.Fatalf("uniform interior value %v flagged anomaly (score %.3f)", r.Value, r.Score)
			}
			if math.Abs(r.Score-1.0) > 0.5 {
				t.Fatalf("uniform interior score=%.3f, want near 1.0", r.Score)
			}
		}
	}
}

// TestDetectLOFIsolatedOutlier 守护：孤立离群点被判异常，且分数最高。
// 注：LOF 对小簇的边界点天然偏高（邻域密度不对称），故本测试
// 不断言"所有正常点都不异常"，而断言离群点分数严格最高且被标记。
func TestDetectLOFIsolatedOutlier(t *testing.T) {
	values := []float64{1, 1.2, 1.5, 1.8, 2, 2.2, 2.5, 2.8, 3, 3.2, 100}
	results, err := DetectLOF(values, 5, 1.5)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	last := results[len(results)-1]
	if !last.IsAnomaly {
		t.Fatalf("isolated outlier 100 not flagged (score %.3f)", last.Score)
	}
	maxScore := 0.0
	maxIdx := -1
	for i, r := range results {
		if r.Score > maxScore {
			maxScore = r.Score
			maxIdx = i
		}
	}
	if maxIdx != len(results)-1 {
		t.Fatalf("max score at index %d (value %v), want outlier at last index", maxIdx, values[maxIdx])
	}
}

// TestDetectLOFDenseClusterOutlier 守护：稠密簇中的离群点被判异常。
func TestDetectLOFDenseClusterOutlier(t *testing.T) {
	values := []float64{10, 10.1, 9.9, 10.2, 9.8, 10.05, 50}
	results, err := DetectLOF(values, 3, 1.5)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	last := results[len(results)-1]
	if !last.IsAnomaly {
		t.Fatalf("cluster outlier 50 not flagged (score %.3f)", last.Score)
	}
}

// TestDetectLOFEdgeCases 守护：边界输入按约定返回错误。
func TestDetectLOFEdgeCases(t *testing.T) {
	if _, err := DetectLOF(nil, 3, 1.5); !errors.Is(err, ErrLOFNoSamples) {
		t.Fatalf("empty=%v", err)
	}
	if _, err := DetectLOF([]float64{1, 2}, 0, 1.5); !errors.Is(err, ErrLOFInvalidK) {
		t.Fatalf("k=0=%v", err)
	}
	if _, err := DetectLOF([]float64{1, 2}, 3, 1.5); !errors.Is(err, ErrLOFTooFewSamples) {
		t.Fatalf("too few=%v", err)
	}
}

// TestDetectLOFDeterministic 守护：相同输入恒定相同输出（含乱序）。
func TestDetectLOFDeterministic(t *testing.T) {
	a := []float64{3, 1, 4, 1.5, 5, 9, 2.5, 6}
	b := []float64{3, 1, 4, 1.5, 5, 9, 2.5, 6}
	ra, err := DetectLOF(a, 3, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := DetectLOF(b, 3, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ra {
		if ra[i].Score != rb[i].Score || ra[i].IsAnomaly != rb[i].IsAnomaly {
			t.Fatalf("non-deterministic at %d: %+v vs %+v", i, ra[i], rb[i])
		}
	}
}

// TestDetectLOFThresholdSensitivity 守护：阈值越高，异常点越少。
func TestDetectLOFThresholdSensitivity(t *testing.T) {
	values := []float64{1, 2, 1.5, 2.5, 1.8, 2.2, 100, 101}
	lo, err := DetectLOF(values, 3, 1.2)
	if err != nil {
		t.Fatal(err)
	}
	hi, err := DetectLOF(values, 3, 5.0)
	if err != nil {
		t.Fatal(err)
	}
	count := func(rs []LOFResult) int {
		c := 0
		for _, r := range rs {
			if r.IsAnomaly {
				c++
			}
		}
		return c
	}
	if count(lo) < count(hi) {
		t.Fatalf("lo threshold anomalies=%d, hi=%d (lo should be >= hi)", count(lo), count(hi))
	}
}

// TestDetectLOFAllSame 守护：全同序列（密度无穷大兜底）不判异常、不 panic。
func TestDetectLOFAllSame(t *testing.T) {
	values := []float64{5, 5, 5, 5, 5, 5}
	results, err := DetectLOF(values, 3, 1.5)
	if err != nil {
		t.Fatalf("all-same failed: %v", err)
	}
	for _, r := range results {
		if r.IsAnomaly {
			t.Fatalf("all-same value flagged anomaly (score %.3f)", r.Score)
		}
	}
}
