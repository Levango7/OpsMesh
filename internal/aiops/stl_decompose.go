package aiops

// stl_decompose.go 实现 AI-01 季节性分解（STL，Phase 3 规划项）
// 的纯函数算法核。
//
// 背景：docs/ai-design.md §异常检测引擎将「区分季节性波动与
// 真实异常」列为 AI-01 检测目标（§检测异常模式），而 STL
// （Seasonal and Trend decomposition using Loess，Cleveland
// et al. 1990）正是把时序分解为趋势 + 季节 + 残差三分量的
// 标准方法——残差经异常检测后即可把季节波动与真实异常分开。
// series_features.go 已提供滑动统计/趋势斜率/周期估计，本文件
// 补足 STL 分解核。controlplane/store/时序库接线属于后续工作，
// 本文件不触碰。
//
// 算法（经典 STL，内循环 2 次 + 可选鲁棒外循环）：
//  1. 初始趋势 = 周期长度中心滑动平均；
//  2. 内循环：去趋势 → 周期子序列 LOESS 平滑 → 低通滤波
//     （两次周期滑动平均 + LOESS）→ 季节分量 = 子序列平滑 -
//     低通 → 去季节 → 趋势 = 去季节序列的 LOESS 平滑；
//  3. 鲁棒模式：由残差计算 bisquare 权重并重复内循环，抑制
//     离群点对趋势/季节估计的污染。
//
// 约束：纯 Go 标准库；无 I/O、无全局状态；相同输入恒定输出。

import (
	"errors"
	"math"
	"sort"
)

// STL 分解错误。
var (
	// ErrSTLNoSamples 序列为空。
	ErrSTLNoSamples = errors.New("aiops: stl requires at least one sample")
	// ErrSTLInvalidPeriod 周期长度非法（< 2）。
	ErrSTLInvalidPeriod = errors.New("aiops: stl period must be at least 2")
	// ErrSTLTooShort 序列点数不足两个完整周期。
	ErrSTLTooShort = errors.New("aiops: stl requires at least two full periods")
	// ErrSTLInvalidWindow 季节/趋势窗口非法。
	//
	// 季节窗口须为 0（周期模式）或奇数且 >= 3；趋势窗口须为
	// 奇数且 >= 3。
	ErrSTLInvalidWindow = errors.New("aiops: stl windows must be odd and >= 3 (seasonal 0 = periodic)")
)

// STLResult 是 STL 分解的三分量结果。
type STLResult struct {
	// Trend 趋势分量，与输入等长。
	Trend []float64
	// Seasonal 季节分量，与输入等长。
	Seasonal []float64
	// Remainder 残差分量，与输入等长。
	Remainder []float64
}

// STLDecompose 对时序 y 做 STL 分解。
//
//   - y：输入序列（长度 n）。
//   - period：季节周期长度（>= 2）。
//   - seasonalWindow：季节平滑窗口。0 表示周期模式（每相取
//     均值）；非 0 时须为奇数且 >= 3。
//   - trendWindow：趋势平滑窗口，须为奇数且 >= 3。
//   - robust：是否启用鲁棒外循环（bisquare 权重抑制离群点）。
//
// 返回 Trend/Seasonal/Remainder 三分量，均与 y 等长，且
// Trend[i]+Seasonal[i]+Remainder[i] == y[i]（浮点容差内）。
//
// 行为约定：
//   - 空序列 → ErrSTLNoSamples；
//   - period < 2 → ErrSTLInvalidPeriod；
//   - n < 2*period → ErrSTLTooShort；
//   - 季节窗口非 0 且非奇数或 < 3，或趋势窗口非奇数或 < 3 →
//     ErrSTLInvalidWindow。
func STLDecompose(y []float64, period, seasonalWindow, trendWindow int, robust bool) (*STLResult, error) {
	n := len(y)
	if n == 0 {
		return nil, ErrSTLNoSamples
	}
	if period < 2 {
		return nil, ErrSTLInvalidPeriod
	}
	if n < 2*period {
		return nil, ErrSTLTooShort
	}
	if seasonalWindow != 0 && (seasonalWindow < 3 || seasonalWindow%2 == 0) {
		return nil, ErrSTLInvalidWindow
	}
	if trendWindow < 3 || trendWindow%2 == 0 {
		return nil, ErrSTLInvalidWindow
	}

	// 初始趋势：周期长度中心滑动平均。
	trend := stlMovingAverage(y, period)
	seasonal := make([]float64, n)

	var weights []float64
	for outer := 0; ; outer++ {
		for inner := 0; inner < 2; inner++ {
			// 去趋势。
			detrended := make([]float64, n)
			for i := 0; i < n; i++ {
				detrended[i] = y[i] - trend[i]
			}
			// 周期子序列 LOESS 平滑。
			seasonal = stlCycleSubseriesSmooth(detrended, period, seasonalWindow, weights)
			// 低通滤波：两次周期滑动平均 + LOESS。
			lowPass := stlMovingAverage(seasonal, period)
			lowPass = stlMovingAverage(lowPass, period)
			if seasonalWindow != 0 {
				lowPass = stlLoess(lowPass, seasonalWindow, nil)
			}
			// 季节分量 = 子序列平滑 - 低通。
			for i := 0; i < n; i++ {
				seasonal[i] -= lowPass[i]
			}
			// 去季节。
			deseasoned := make([]float64, n)
			for i := 0; i < n; i++ {
				deseasoned[i] = y[i] - seasonal[i]
			}
			// 趋势 = 去季节序列的 LOESS 平滑。
			trend = stlLoess(deseasoned, trendWindow, weights)
		}

		if !robust || outer >= 2 {
			break
		}
		// 鲁棒外循环：由残差计算 bisquare 权重。
		residual := make([]float64, n)
		for i := 0; i < n; i++ {
			residual[i] = y[i] - trend[i] - seasonal[i]
		}
		med := stlMedianAbs(residual)
		if med == 0 {
			break
		}
		weights = make([]float64, n)
		for i := 0; i < n; i++ {
			r := math.Abs(residual[i]) / (6 * med)
			if r < 1 {
				w := 1 - r*r
				weights[i] = w * w
			}
		}
	}

	remainder := make([]float64, n)
	for i := 0; i < n; i++ {
		remainder[i] = y[i] - trend[i] - seasonal[i]
	}
	return &STLResult{Trend: trend, Seasonal: seasonal, Remainder: remainder}, nil
}

// stlMovingAverage 长度保持的中心滑动平均（窗口奇数）。
//
// 边界处窗口收缩为可用邻居（不补零），保持输出长度与输入一致。
func stlMovingAverage(v []float64, window int) []float64 {
	n := len(v)
	out := make([]float64, n)
	h := window / 2
	for i := 0; i < n; i++ {
		lo := i - h
		if lo < 0 {
			lo = 0
		}
		hi := i + h
		if hi > n-1 {
			hi = n - 1
		}
		var sum float64
		for j := lo; j <= hi; j++ {
			sum += v[j]
		}
		out[i] = sum / float64(hi-lo+1)
	}
	return out
}

// stlLoess 局部线性 LOESS 平滑（长度保持）。
//
// window 为奇数（半窗 h=window/2）。每个点取其左右 h 个邻居
// （边界收缩），以三立方权重（乘以可选鲁棒权重）做加权局部
// 线性回归，在目标点处取拟合值。
func stlLoess(v []float64, window int, weights []float64) []float64 {
	n := len(v)
	out := make([]float64, n)
	h := window / 2
	for i := 0; i < n; i++ {
		lo := i - h
		if lo < 0 {
			lo = 0
		}
		hi := i + h
		if hi > n-1 {
			hi = n - 1
		}
		var sw, swx, swy, swxx, swxy float64
		for j := lo; j <= hi; j++ {
			d := math.Abs(float64(j-i)) / float64(h)
			tw := 0.0
			if d < 1 {
				c := 1 - d*d*d
				tw = c * c * c
			}
			w := tw
			if weights != nil {
				w *= weights[j]
			}
			x := float64(j - i)
			sw += w
			swx += w * x
			swy += w * v[j]
			swxx += w * x * x
			swxy += w * x * v[j]
		}
		det := sw*swxx - swx*swx
		var a float64
		if det != 0 {
			a = (swy*swxx - swx*swxy) / det
		} else if sw > 0 {
			a = swy / sw
		}
		out[i] = a
	}
	return out
}

// stlCycleSubseriesSmooth 对去趋势序列做周期子序列平滑。
//
// 每个相位 p 收集下标 p, p+period, ... 的子序列；周期模式
// （seasonalWindow==0）取子序列均值，否则对子序列做 LOESS。
// 平滑值写回原下标位置。
func stlCycleSubseriesSmooth(detrended []float64, period, seasonalWindow int, weights []float64) []float64 {
	n := len(detrended)
	out := make([]float64, n)
	for p := 0; p < period; p++ {
		var idx []int
		for i := p; i < n; i += period {
			idx = append(idx, i)
		}
		m := len(idx)
		if m == 0 {
			continue
		}
		sv := make([]float64, m)
		for k, i := range idx {
			sv[k] = detrended[i]
		}
		var sm []float64
		if seasonalWindow == 0 {
			mean := 0.0
			for _, x := range sv {
				mean += x
			}
			mean /= float64(m)
			sm = make([]float64, m)
			for k := range sm {
				sm[k] = mean
			}
		} else {
			var w []float64
			if weights != nil {
				w = make([]float64, m)
				for k, i := range idx {
					w[k] = weights[i]
				}
			}
			sm = stlLoess(sv, seasonalWindow, w)
		}
		for k, i := range idx {
			out[i] = sm[k]
		}
	}
	return out
}

// stlMedianAbs 返回 |v| 的中位数。
func stlMedianAbs(v []float64) float64 {
	abs := make([]float64, len(v))
	for i, x := range v {
		abs[i] = math.Abs(x)
	}
	sort.Float64s(abs)
	m := len(abs)
	if m == 0 {
		return 0
	}
	if m%2 == 1 {
		return abs[m/2]
	}
	return (abs[m/2-1] + abs[m/2]) / 2
}
