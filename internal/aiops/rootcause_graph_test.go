package aiops

import (
	"errors"
	"math"
	"testing"
)

func mustGraph(t *testing.T, edges [][3]float64, nodes ...string) *CausalGraph {
	t.Helper()
	g := NewCausalGraph()
	for _, n := range nodes {
		if err := g.AddNode(n); err != nil {
			t.Fatalf("AddNode(%q): %v", n, err)
		}
	}
	for _, e := range edges {
		from, to, w := int(e[0]), int(e[1]), e[2]
		if err := g.AddEdge(nodeName(from), nodeName(to), w); err != nil {
			t.Fatalf("AddEdge(%s->%s): %v", nodeName(from), nodeName(to), err)
		}
	}
	return g
}

func nodeName(i int) string {
	return string(rune('A' + i))
}

func TestShortestPathLinearChain(t *testing.T) {
	// A -> B -> C -> D, weight 1 each.
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 2, 1}, {2, 3, 1}})
	path, cost, err := g.ShortestPath("A", "D")
	if err != nil {
		t.Fatalf("ShortestPath: %v", err)
	}
	if cost != 3 {
		t.Fatalf("cost = %v, want 3", cost)
	}
	want := []string{"A", "B", "C", "D"}
	if !eqStr(path, want) {
		t.Fatalf("path = %v, want %v", path, want)
	}
}

func TestShortestPathDiamondPicksCheaper(t *testing.T) {
	// A -> B (1) -> D (1); A -> C (1) -> D (5). Cheaper A-B-D.
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 3, 1}, {0, 2, 1}, {2, 3, 5}})
	path, cost, err := g.ShortestPath("A", "D")
	if err != nil {
		t.Fatalf("ShortestPath: %v", err)
	}
	if cost != 2 {
		t.Fatalf("cost = %v, want 2", cost)
	}
	if !eqStr(path, []string{"A", "B", "D"}) {
		t.Fatalf("path = %v, want [A B D]", path)
	}
}

func TestShortestPathSameNode(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}}, "A", "B")
	path, cost, err := g.ShortestPath("A", "A")
	if err != nil {
		t.Fatalf("ShortestPath: %v", err)
	}
	if cost != 0 || len(path) != 1 || path[0] != "A" {
		t.Fatalf("self path = %v cost=%v, want [A] 0", path, cost)
	}
}

func TestShortestPathNoPath(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}}, "A", "B", "C")
	_, _, err := g.ShortestPath("C", "A")
	if !errors.Is(err, ErrRootCauseNoPath) {
		t.Fatalf("err = %v, want ErrRootCauseNoPath", err)
	}
}

func TestShortestPathUnknownNode(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}}, "A", "B")
	if _, _, err := g.ShortestPath("A", "Z"); !errors.Is(err, ErrRootCauseUnknownNode) {
		t.Fatalf("err = %v, want ErrRootCauseUnknownNode", err)
	}
	if _, _, err := g.ShortestPath("Z", "A"); !errors.Is(err, ErrRootCauseUnknownNode) {
		t.Fatalf("err = %v, want ErrRootCauseUnknownNode", err)
	}
}

func TestAddEdgeRejectsNonPositiveWeight(t *testing.T) {
	g := mustGraph(t, nil, "A", "B")
	for _, w := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if err := g.AddEdge("A", "B", w); !errors.Is(err, ErrRootCauseInvalidWeight) {
			t.Fatalf("weight %v: err = %v, want ErrRootCauseInvalidWeight", w, err)
		}
	}
}

func TestAddNodeRejectsEmpty(t *testing.T) {
	g := NewCausalGraph()
	if err := g.AddNode(""); !errors.Is(err, ErrRootCauseEmptyNode) {
		t.Fatalf("err = %v, want ErrRootCauseEmptyNode", err)
	}
}

func TestReachabilityDiamond(t *testing.T) {
	// A -> B, A -> C, B -> D, C -> D
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {0, 2, 1}, {1, 3, 1}, {2, 3, 1}})
	desc, err := g.DescendantsOf("A")
	if err != nil {
		t.Fatalf("DescendantsOf: %v", err)
	}
	if !eqStr(desc, []string{"B", "C", "D"}) {
		t.Fatalf("descendants of A = %v, want [B C D]", desc)
	}
	anc, err := g.AncestorsOf("D")
	if err != nil {
		t.Fatalf("AncestorsOf: %v", err)
	}
	if !eqStr(anc, []string{"A", "B", "C"}) {
		t.Fatalf("ancestors of D = %v, want [A B C]", anc)
	}
	if _, err := g.AncestorsOf("Z"); !errors.Is(err, ErrRootCauseUnknownNode) {
		t.Fatalf("err = %v, want ErrRootCauseUnknownNode", err)
	}
}

func TestRankRootCausesChainDirectUpstreamWins(t *testing.T) {
	// A -> B -> C -> D, symptom D, uniform priors.
	// Direct upstream C has the shortest causal chain to D.
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 2, 1}, {2, 3, 1}})
	cands, err := RankRootCauses(g, []string{"D"}, nil, 3)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if len(cands) != 3 {
		t.Fatalf("got %d candidates, want 3", len(cands))
	}
	if cands[0].Node != "C" {
		t.Fatalf("top candidate = %v, want C", cands[0].Node)
	}
	if cands[0].Score != 1 {
		t.Fatalf("top score = %v, want 1", cands[0].Score)
	}
	// C -> D path cost 1.
	if cands[0].PathCost != 1 || !eqStr(cands[0].Path, []string{"C", "D"}) {
		t.Fatalf("top path = %v cost=%v, want [C D] 1", cands[0].Path, cands[0].PathCost)
	}
}

func TestRankRootCausesPriorLiftsUpstreamOrigin(t *testing.T) {
	// Same chain; a high prior on A (e.g. recent change / earliest
	// fired) should make the upstream origin A the top candidate.
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 2, 1}, {2, 3, 1}})
	cands, err := RankRootCauses(g, []string{"D"}, map[string]float64{"A": 1.0}, 3)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if cands[0].Node != "A" {
		t.Fatalf("top candidate = %v, want A", cands[0].Node)
	}
}

func TestRankRootCausesCoverageDominates(t *testing.T) {
	// Root R fans out to two symptoms X and Y; a side node S only
	// reaches Y. R explains both, so R must outrank S regardless of
	// equal priors.
	//   R(A) -> X(B), R(A) -> Y(C), S(D) -> Y(C)
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {0, 2, 1}, {3, 2, 1}})
	cands, err := RankRootCauses(g, []string{"B", "C"}, nil, 2)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if cands[0].Node != "A" {
		t.Fatalf("top candidate = %v, want A (R)", cands[0].Node)
	}
	if cands[0].Explains != 2 {
		t.Fatalf("R explains = %d, want 2", cands[0].Explains)
	}
	if cands[0].Confidence > 1 || cands[0].Confidence < 0 {
		t.Fatalf("R confidence = %v, want [0,1]", cands[0].Confidence)
	}
	if cands[1].Node != "D" {
		t.Fatalf("second candidate = %v, want D (S)", cands[1].Node)
	}
}

func TestRankRootCausesTopKTruncates(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 2, 1}, {2, 3, 1}})
	cands, err := RankRootCauses(g, []string{"D"}, nil, 2)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if len(cands) != 2 {
		t.Fatalf("got %d, want 2", len(cands))
	}
}

func TestRankRootCausesExcludesSymptoms(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {1, 2, 1}})
	cands, err := RankRootCauses(g, []string{"A", "B", "C"}, nil, 5)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	for _, c := range cands {
		if c.Node == "A" || c.Node == "B" || c.Node == "C" {
			t.Fatalf("symptom %v must not be a candidate", c.Node)
		}
	}
}

func TestRankRootCausesErrors(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}}, "A", "B")
	if _, err := RankRootCauses(g, nil, nil, 3); !errors.Is(err, ErrRootCauseEmptySymptoms) {
		t.Fatalf("empty symptoms err = %v", err)
	}
	if _, err := RankRootCauses(g, []string{"Z"}, nil, 3); !errors.Is(err, ErrRootCauseUnknownNode) {
		t.Fatalf("unknown symptom err = %v", err)
	}
	if _, err := RankRootCauses(g, []string{"B"}, nil, 0); !errors.Is(err, ErrRootCauseInvalidTopK) {
		t.Fatalf("topK=0 err = %v", err)
	}
}

func TestRankRootCausesNoCandidate(t *testing.T) {
	// Symptoms only, no upstream candidates.
	g := mustGraph(t, [][3]float64{{0, 1, 1}}, "A", "B")
	cands, err := RankRootCauses(g, []string{"A", "B"}, nil, 3)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if len(cands) != 0 {
		t.Fatalf("got %d candidates, want 0", len(cands))
	}
}

func TestRankRootCausesDeterministic(t *testing.T) {
	g := mustGraph(t, [][3]float64{{0, 1, 1}, {0, 2, 1}, {1, 3, 1}, {2, 3, 1}})
	a, err := RankRootCauses(g, []string{"D"}, map[string]float64{"B": 0.7}, 3)
	if err != nil {
		t.Fatalf("run1: %v", err)
	}
	for i := 0; i < 50; i++ {
		b, err := RankRootCauses(g, []string{"D"}, map[string]float64{"B": 0.7}, 3)
		if err != nil {
			t.Fatalf("run%v: %v", i, err)
		}
		if len(a) != len(b) {
			t.Fatalf("run%v length mismatch", i)
		}
		for j := range a {
			if a[j].Node != b[j].Node || a[j].Score != b[j].Score {
				t.Fatalf("run%v non-deterministic at %v: %+v vs %+v", i, j, a[j], b[j])
			}
		}
	}
}

func TestRankRootCausesClampsPriors(t *testing.T) {
	// Prior out of [0,1] is clamped, not fatal.
	g := mustGraph(t, [][3]float64{{0, 1, 1}})
	cands, err := RankRootCauses(g, []string{"B"}, map[string]float64{"A": 5.0}, 1)
	if err != nil {
		t.Fatalf("RankRootCauses: %v", err)
	}
	if len(cands) != 1 || cands[0].Node != "A" {
		t.Fatalf("got %+v, want single candidate A", cands)
	}
}

func eqStr(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
