package aiops

import (
	"errors"
	"math"
	"testing"
)

func TestDefaultSourceWeightsSumToOne(t *testing.T) {
	w := DefaultSourceWeights()
	if len(w) != 4 {
		t.Fatalf("weights = %d sources, want 4", len(w))
	}
	var sum float64
	for _, v := range w {
		sum += v
	}
	if math.Abs(sum-1.0) > 1e-9 {
		t.Fatalf("weight sum = %v, want 1.0", sum)
	}
	if math.Abs(w[SourceTopology]-0.30) > 1e-9 ||
		math.Abs(w[SourceLog]-0.25) > 1e-9 ||
		math.Abs(w[SourceMetric]-0.25) > 1e-9 ||
		math.Abs(w[SourceChange]-0.20) > 1e-9 {
		t.Fatalf("weights = %v, want topology=0.30 log=0.25 metric=0.25 change=0.20", w)
	}
}

func TestFuseEvidenceWeightedAverage(t *testing.T) {
	ev := []Evidence{
		{Node: "db", Source: SourceTopology, Score: 0.9},
		{Node: "db", Source: SourceLog, Score: 0.8},
		{Node: "db", Source: SourceMetric, Score: 0.7},
		{Node: "db", Source: SourceChange, Score: 0.6},
	}
	got, err := FuseEvidence(ev, nil, 5)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if len(got) != 1 || got[0].Node != "db" {
		t.Fatalf("got %+v, want single db candidate", got)
	}
	// score = (0.30*0.9 + 0.25*0.8 + 0.25*0.7 + 0.20*0.6) / 1.0
	wantScore := 0.30*0.9 + 0.25*0.8 + 0.25*0.7 + 0.20*0.6
	if !approx(got[0].Score, wantScore) {
		t.Fatalf("score = %v, want %v", got[0].Score, wantScore)
	}
	if got[0].SourceCount != 4 {
		t.Fatalf("source count = %d, want 4", got[0].SourceCount)
	}
	// confidence = 0.6*score + 0.4*1.0
	wantConf := 0.6*wantScore + 0.4
	if !approx(got[0].Confidence, wantConf) {
		t.Fatalf("confidence = %v, want %v", got[0].Confidence, wantConf)
	}
}

func TestFuseEvidenceRankingByScore(t *testing.T) {
	// A: single high topology score; B: four moderate sources.
	ev := []Evidence{
		{Node: "A", Source: SourceTopology, Score: 0.9},
		{Node: "B", Source: SourceTopology, Score: 0.5},
		{Node: "B", Source: SourceLog, Score: 0.5},
		{Node: "B", Source: SourceMetric, Score: 0.5},
		{Node: "B", Source: SourceChange, Score: 0.5},
	}
	got, err := FuseEvidence(ev, nil, 5)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d candidates, want 2", len(got))
	}
	if got[0].Node != "A" || got[1].Node != "B" {
		t.Fatalf("order = %v, %v, want A then B", got[0].Node, got[1].Node)
	}
}

func TestFuseEvidenceDedupSources(t *testing.T) {
	// Duplicate evidence from the same source collapses to one source.
	ev := []Evidence{
		{Node: "db", Source: SourceTopology, Score: 0.8},
		{Node: "db", Source: SourceTopology, Score: 0.9},
	}
	got, err := FuseEvidence(ev, nil, 5)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d, want 1", len(got))
	}
	if got[0].SourceCount != 1 || len(got[0].Sources) != 1 {
		t.Fatalf("sources = %d/%v, want 1 distinct", got[0].SourceCount, got[0].Sources)
	}
	// weighted average of the two duplicate scores
	wantScore := (0.30*0.8 + 0.30*0.9) / 0.60
	if !approx(got[0].Score, wantScore) {
		t.Fatalf("score = %v, want %v", got[0].Score, wantScore)
	}
}

func TestFuseEvidenceTopKTruncates(t *testing.T) {
	ev := []Evidence{
		{Node: "n1", Source: SourceTopology, Score: 0.9},
		{Node: "n2", Source: SourceTopology, Score: 0.8},
		{Node: "n3", Source: SourceTopology, Score: 0.7},
	}
	got, err := FuseEvidence(ev, nil, 2)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d, want 2", len(got))
	}
	if got[0].Node != "n1" || got[1].Node != "n2" {
		t.Fatalf("order = %v, %v, want n1 n2", got[0].Node, got[1].Node)
	}
}

func TestFuseEvidenceTieBreakByNode(t *testing.T) {
	ev := []Evidence{
		{Node: "zeta", Source: SourceTopology, Score: 0.5},
		{Node: "alpha", Source: SourceTopology, Score: 0.5},
	}
	got, err := FuseEvidence(ev, nil, 5)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if got[0].Node != "alpha" || got[1].Node != "zeta" {
		t.Fatalf("tie order = %v, %v, want alpha zeta", got[0].Node, got[1].Node)
	}
}

func TestFuseEvidenceErrors(t *testing.T) {
	if _, err := FuseEvidence(nil, nil, 3); !errors.Is(err, ErrRCAEmptyEvidence) {
		t.Fatalf("empty err = %v", err)
	}
	ev := []Evidence{{Node: "n", Source: SourceTopology, Score: 0.5}}
	if _, err := FuseEvidence(ev, nil, 0); !errors.Is(err, ErrRCAInvalidTopK) {
		t.Fatalf("topK=0 err = %v", err)
	}
	if _, err := FuseEvidence([]Evidence{{Node: "n", Source: SourceTopology, Score: 1.5}}, nil, 3); !errors.Is(err, ErrRCAInvalidScore) {
		t.Fatalf("score>1 err = %v", err)
	}
	if _, err := FuseEvidence([]Evidence{{Node: "n", Source: EvidenceSource("bogus"), Score: 0.5}}, nil, 3); !errors.Is(err, ErrRCAUnknownSource) {
		t.Fatalf("unknown source err = %v", err)
	}
	if _, err := FuseEvidence(ev, map[EvidenceSource]float64{SourceTopology: -0.1}, 3); !errors.Is(err, ErrRCAInvalidWeight) {
		t.Fatalf("negative weight err = %v", err)
	}
}

func TestFuseEvidenceCustomWeights(t *testing.T) {
	ev := []Evidence{{Node: "n", Source: SourceTopology, Score: 0.8}}
	w := map[EvidenceSource]float64{SourceTopology: 0.5, SourceLog: 0.5}
	got, err := FuseEvidence(ev, w, 3)
	if err != nil {
		t.Fatalf("FuseEvidence: %v", err)
	}
	if !approx(got[0].Score, 0.8) {
		t.Fatalf("score = %v, want 0.8", got[0].Score)
	}
	// corroboration = 1/2 sources
	wantConf := 0.6*0.8 + 0.4*0.5
	if !approx(got[0].Confidence, wantConf) {
		t.Fatalf("confidence = %v, want %v", got[0].Confidence, wantConf)
	}
}

func TestFuseEvidenceDeterministic(t *testing.T) {
	ev := []Evidence{
		{Node: "a", Source: SourceTopology, Score: 0.9},
		{Node: "b", Source: SourceLog, Score: 0.8},
		{Node: "a", Source: SourceMetric, Score: 0.7},
		{Node: "c", Source: SourceChange, Score: 0.6},
		{Node: "b", Source: SourceTopology, Score: 0.5},
	}
	first, err := FuseEvidence(ev, nil, 5)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 30; i++ {
		again, err := FuseEvidence(ev, nil, 5)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		if len(first) != len(again) {
			t.Fatalf("run%v length mismatch", i)
		}
		for j := range first {
			if first[j].Node != again[j].Node || first[j].Score != again[j].Score {
				t.Fatalf("run%v non-deterministic at %v", i, j)
			}
		}
	}
}
