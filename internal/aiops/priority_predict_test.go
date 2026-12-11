package aiops

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

// priorityBase 是测试告警记录的公共起点。
var priorityBase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// priorityRecord 构造距 priorityBase 第 day 天的一条历史告警记录。
func priorityRecord(day int, severity string, count int, zscore float64, concurrent int, changes int) AlertHistoryRecord {
	return AlertHistoryRecord{
		Timestamp:        priorityBase.Add(time.Duration(day) * 24 * time.Hour),
		Severity:         severity,
		AlertCount:       count,
		ZScore:           zscore,
		ConcurrentAlerts: concurrent,
		RecentChanges:    changes,
	}
}

// priorityEscalating 构造严重度与量级持续升级的历史序列。
func priorityEscalating() []AlertHistoryRecord {
	return []AlertHistoryRecord{
		priorityRecord(0, "critical", 2, 1.0, 2, 0),
		priorityRecord(1, "critical", 4, 2.0, 3, 0),
		priorityRecord(2, "critical", 6, 3.0, 5, 1),
		priorityRecord(3, "critical", 8, 4.0, 8, 2),
	}
}

// priorityDeescalating 构造与升级序列对称的降级序列。
func priorityDeescalating() []AlertHistoryRecord {
	return []AlertHistoryRecord{
		priorityRecord(0, "critical", 8, 4.0, 8, 2),
		priorityRecord(1, "critical", 6, 3.0, 5, 1),
		priorityRecord(2, "critical", 4, 2.0, 3, 0),
		priorityRecord(3, "critical", 2, 1.0, 2, 0),
	}
}

func TestPredictPriority(t *testing.T) {
	cases := []struct {
		name    string
		records []AlertHistoryRecord
		wantErr error
		checkFn func(t *testing.T, got *PriorityPrediction)
	}{
		{
			name:    "空序列",
			records: nil,
			wantErr: ErrPriorityNoAlerts,
		},
		{
			name: "单条记录",
			records: []AlertHistoryRecord{
				priorityRecord(0, "warning", 1, 0.5, 1, 0),
			},
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				if got.Priority != PriorityLow {
					t.Fatalf("priority=%v, want low", got.Priority)
				}
				if got.SampleCount != 1 {
					t.Fatalf("sampleCount=%d, want 1", got.SampleCount)
				}
				if got.TrendSlopePerDay != 0 {
					t.Fatalf("slope=%v, want 0", got.TrendSlopePerDay)
				}
				if got.Confidence != (0.35+0.45*clamp(math.Abs(got.Score-priorityBandLow)/priorityMarginFull, 0, 1))*(0.5+0.5*clamp(1.0/priorityConfidenceSamples, 0, 1)) {
					t.Fatalf("confidence=%v does not match single-record formula", got.Confidence)
				}
				if !strings.Contains(got.Basis, "仅 1 条记录") {
					t.Fatalf("basis=%q, want single-record explanation", got.Basis)
				}
			},
		},
		{
			name:    "升级趋势",
			records: priorityEscalating(),
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				if got.Priority != PriorityHigh {
					t.Fatalf("priority=%v, want high", got.Priority)
				}
				if got.TrendSlopePerDay <= 0 {
					t.Fatalf("slope=%v, want positive", got.TrendSlopePerDay)
				}
			},
		},
		{
			name:    "降级趋势",
			records: priorityDeescalating(),
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				if got.Priority != PriorityMedium {
					t.Fatalf("priority=%v, want medium", got.Priority)
				}
				if got.TrendSlopePerDay >= 0 {
					t.Fatalf("slope=%v, want negative", got.TrendSlopePerDay)
				}
			},
		},
		{
			name:    "升级序列预测分高于降级序列",
			records: priorityEscalating(),
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				de, err := PredictPriority(priorityDeescalating())
				if err != nil {
					t.Fatal(err)
				}
				if got.Score <= de.Score {
					t.Fatalf("escalating score=%v, de-escalating score=%v, want escalating higher", got.Score, de.Score)
				}
			},
		},
		{
			name: "相同时间戳无趋势",
			records: []AlertHistoryRecord{
				priorityRecord(0, "warning", 10, 2.0, 4, 0),
				priorityRecord(0, "warning", 10, 2.0, 4, 0),
			},
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				if got.TrendSlopePerDay != 0 {
					t.Fatalf("slope=%v, want 0", got.TrendSlopePerDay)
				}
				if !strings.Contains(got.Basis, "时间戳相同") {
					t.Fatalf("basis=%q, want same-timestamp explanation", got.Basis)
				}
			},
		},
		{
			name: "乱序输入与有序输入结果一致",
			records: []AlertHistoryRecord{
				priorityRecord(3, "critical", 8, 4.0, 8, 2),
				priorityRecord(0, "critical", 2, 1.0, 2, 0),
				priorityRecord(2, "critical", 6, 3.0, 5, 1),
				priorityRecord(1, "critical", 4, 2.0, 3, 0),
			},
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				sorted, err := PredictPriority(priorityEscalating())
				if err != nil {
					t.Fatal(err)
				}
				if got.Score != sorted.Score || got.TrendSlopePerDay != sorted.TrendSlopePerDay {
					t.Fatalf("unsorted input differs: got (%v,%v), sorted (%v,%v)",
						got.Score, got.TrendSlopePerDay, sorted.Score, sorted.TrendSlopePerDay)
				}
			},
		},
		{
			name: "严重度大小写不敏感",
			records: []AlertHistoryRecord{
				priorityRecord(0, "CRITICAL", 2, 1.0, 2, 0),
			},
			checkFn: func(t *testing.T, got *PriorityPrediction) {
				lower, err := PredictPriority([]AlertHistoryRecord{
					priorityRecord(0, "critical", 2, 1.0, 2, 0),
				})
				if err != nil {
					t.Fatal(err)
				}
				if got.Score != lower.Score || got.Priority != lower.Priority {
					t.Fatalf("case differs: got (%v,%v), lower (%v,%v)",
						got.Score, got.Priority, lower.Score, lower.Priority)
				}
			},
		},
		{
			name: "未知严重度",
			records: []AlertHistoryRecord{
				priorityRecord(0, "fatal", 1, 1.0, 1, 0),
			},
			wantErr: ErrPriorityInvalidSeverity,
		},
		{
			name: "负数告警数",
			records: []AlertHistoryRecord{
				priorityRecord(0, "warning", -1, 1.0, 1, 0),
			},
			wantErr: ErrPriorityInvalidRecord,
		},
		{
			name: "z 分数含 NaN",
			records: []AlertHistoryRecord{
				priorityRecord(0, "warning", 1, math.NaN(), 1, 0),
			},
			wantErr: ErrPriorityInvalidRecord,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PredictPriority(tc.records)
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
			if got.SampleCount != len(tc.records) {
				t.Fatalf("sampleCount=%d, want %d", got.SampleCount, len(tc.records))
			}
			if got.Score < 0 || got.Score > 1 {
				t.Fatalf("score=%v, want within [0,1]", got.Score)
			}
			if got.Basis == "" {
				t.Fatal("basis is empty")
			}
			if tc.checkFn != nil {
				tc.checkFn(t, got)
			}
		})
	}
}

func TestPredictPriorityConfidenceRange(t *testing.T) {
	sequences := [][]AlertHistoryRecord{
		{priorityRecord(0, "info", 1, 0.1, 0, 0)},
		{priorityRecord(0, "warning", 1, 0.5, 1, 0)},
		{priorityRecord(0, "critical", 50, 5.0, 20, 10)},
		priorityEscalating(),
		priorityDeescalating(),
		{
			priorityRecord(0, "info", 1, 0.1, 0, 0),
			priorityRecord(1, "warning", 2, 1.0, 3, 0),
			priorityRecord(2, "critical", 5, 2.5, 6, 1),
		},
		{
			priorityRecord(0, "warning", 30, 3.0, 15, 5),
			priorityRecord(1, "warning", 30, 3.0, 15, 5),
			priorityRecord(2, "warning", 30, 3.0, 15, 5),
			priorityRecord(3, "warning", 30, 3.0, 15, 5),
			priorityRecord(4, "warning", 30, 3.0, 15, 5),
			priorityRecord(5, "warning", 30, 3.0, 15, 5),
			priorityRecord(6, "warning", 30, 3.0, 15, 5),
			priorityRecord(7, "warning", 30, 3.0, 15, 5),
			priorityRecord(8, "warning", 30, 3.0, 15, 5),
		},
	}

	for i, seq := range sequences {
		got, err := PredictPriority(seq)
		if err != nil {
			t.Fatalf("sequence %d: %v", i, err)
		}
		if got.Confidence < priorityConfidenceFloor || got.Confidence > priorityConfidenceCeil {
			t.Fatalf("sequence %d: confidence=%v, want within [%v,%v]",
				i, got.Confidence, priorityConfidenceFloor, priorityConfidenceCeil)
		}
	}
}

func TestPredictPriorityDeterministic(t *testing.T) {
	inputs := [][]AlertHistoryRecord{
		{priorityRecord(0, "warning", 1, 0.5, 1, 0)},
		priorityEscalating(),
		priorityDeescalating(),
		{
			priorityRecord(2, "critical", 5, 2.5, 6, 1),
			priorityRecord(0, "info", 1, 0.1, 0, 0),
			priorityRecord(1, "warning", 2, 1.0, 3, 0),
		},
	}
	for i, seq := range inputs {
		first, err := PredictPriority(seq)
		if err != nil {
			t.Fatalf("sequence %d: %v", i, err)
		}
		second, err := PredictPriority(seq)
		if err != nil {
			t.Fatalf("sequence %d (repeat): %v", i, err)
		}
		if *first != *second {
			t.Fatalf("sequence %d: results differ across calls: %+v vs %+v", i, first, second)
		}
	}
}
