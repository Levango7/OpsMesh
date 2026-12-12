package alertengine

import (
	"errors"
	"math"
	"testing"
)

// TestDetectIsolationForestUniform 守护：所有样本取值相同时，
// 每棵树都无法划分（立即成叶），路径长度恒等于 c(n)，
// 分数恒为 0.5，不判异常。
func TestDetectIsolationForestUniform(t *testing.T) {
	samples := make([][]float64, 10)
	for i := range samples {
		samples[i] = []float64{1.0}
	}
	results, err := DetectIsolationForest(samples, 10, 0, 0.6)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	if len(results) != len(samples) {
		t.Fatalf("results=%d, want %d", len(results), len(samples))
	}
	for i, r := range results {
		if math.Abs(r.Score-0.5) > 1e-9 {
			t.Fatalf("uniform sample %d score=%.6f, want 0.5", i, r.Score)
		}
		if r.IsAnomaly {
			t.Fatalf("uniform sample %d flagged anomaly", i)
		}
	}
}

// TestDetectIsolationForestIsolatedOutlier 守护：远离簇的离群点
// 分数严格最高且被判异常。
func TestDetectIsolationForestIsolatedOutlier(t *testing.T) {
	samples := [][]float64{
		{1.0}, {1.1}, {0.9}, {1.2}, {0.8}, {1.05}, {0.95}, {1.15}, {100.0},
	}
	results, err := DetectIsolationForest(samples, 50, 8, 0.6)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	last := results[len(results)-1]
	if !last.IsAnomaly {
		t.Fatalf("isolated outlier 100 not flagged (score %.3f)", last.Score)
	}
	maxNormal := 0.0
	for i, r := range results {
		if i == len(results)-1 {
			continue
		}
		if r.Score > maxNormal {
			maxNormal = r.Score
		}
	}
	if last.Score <= maxNormal {
		t.Fatalf("outlier score %.3f not strictly above max normal %.3f", last.Score, maxNormal)
	}
}

// TestDetectIsolationForestDeterministic 守护：相同输入恒定得到
// 相同输出（确定性种子 PRNG）。
func TestDetectIsolationForestDeterministic(t *testing.T) {
	samples := [][]float64{
		{1.0, 2.0}, {1.1, 2.1}, {0.9, 1.9}, {1.2, 2.2}, {0.8, 1.8},
		{10.0, 20.0}, {10.5, 20.5}, {9.5, 19.5}, {11.0, 21.0}, {12.0, 22.0},
	}
	first, err := DetectIsolationForest(samples, 20, 8, 0.6)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 10; i++ {
		second, err := DetectIsolationForest(samples, 20, 8, 0.6)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		for j := range first {
			if first[j].Score != second[j].Score || first[j].IsAnomaly != second[j].IsAnomaly {
				t.Fatalf("run%v sample %d non-deterministic", i, j)
			}
		}
	}
}

// TestDetectIsolationForestMultiDim 守护：多维样本可正常检测，
// 离群维度上的点仍被判异常。
func TestDetectIsolationForestMultiDim(t *testing.T) {
	samples := [][]float64{
		{1.0, 1.0}, {1.1, 1.0}, {1.0, 1.1}, {0.9, 1.0}, {1.0, 0.9},
		{1.05, 1.05}, {1.15, 1.1}, {0.95, 0.95}, {50.0, 1.0},
	}
	results, err := DetectIsolationForest(samples, 50, 8, 0.6)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	if !results[len(results)-1].IsAnomaly {
		t.Fatalf("multi-dim outlier not flagged (score %.3f)", results[len(results)-1].Score)
	}
}

// TestDetectIsolationForestEdgeCases 守护：边界输入按约定返回错误。
func TestDetectIsolationForestEdgeCases(t *testing.T) {
	if _, err := DetectIsolationForest(nil, 10, 0, 0.6); !errors.Is(err, ErrIFNoSamples) {
		t.Fatalf("empty err = %v, want ErrIFNoSamples", err)
	}
	if _, err := DetectIsolationForest([][]float64{{1}}, 0, 0, 0.6); !errors.Is(err, ErrIFInvalidTrees) {
		t.Fatalf("nTrees err = %v, want ErrIFInvalidTrees", err)
	}
	if _, err := DetectIsolationForest([][]float64{{1}}, 10, 0, 0.6); !errors.Is(err, ErrIFTooFewSamples) {
		t.Fatalf("tooFew err = %v, want ErrIFTooFewSamples", err)
	}
	if _, err := DetectIsolationForest([][]float64{{1, 2}, {3, 4}, {5}}, 10, 0, 0.6); !errors.Is(err, ErrIFInconsistentDim) {
		t.Fatalf("dim err = %v, want ErrIFInconsistentDim", err)
	}
	if _, err := DetectIsolationForest([][]float64{{}, {}, {}}, 10, 0, 0.6); !errors.Is(err, ErrIFEmptySample) {
		t.Fatalf("emptyVec err = %v, want ErrIFEmptySample", err)
	}
}

// TestDetectIsolationForestScoreRange 守护：分数落在 (0,1) 区间。
func TestDetectIsolationForestScoreRange(t *testing.T) {
	samples := [][]float64{
		{1.0}, {1.2}, {0.8}, {1.1}, {0.9}, {1.05}, {0.95}, {1.15},
	}
	results, err := DetectIsolationForest(samples, 30, 8, 0.6)
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	for i, r := range results {
		if r.Score <= 0 || r.Score >= 1 {
			t.Fatalf("sample %d score %.6f out of (0,1)", i, r.Score)
		}
	}
}
