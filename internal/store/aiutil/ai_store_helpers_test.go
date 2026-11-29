package aiutil

import "testing"

func TestMatchFilterUsesJSONNumberEquality(t *testing.T) {
	metadata := map[string]interface{}{"rank": float64(1), "name": "one"}
	if !MatchFilter(metadata, map[string]interface{}{"rank": 1}) {
		t.Fatal("同一个 JSON number 不应因 int/float64 表示不同而失配")
	}
	if MatchFilter(metadata, map[string]interface{}{"rank": "1"}) {
		t.Fatal("JSON number 与 string 必须不同")
	}
}

func TestValidateDimension(t *testing.T) {
	if err := ValidateDimension(-1, []float64{1, 0}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDimension(2, []float64{1, 0}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDimension(2, nil); err != nil {
		t.Fatalf("空向量不参与维度约束: %v", err)
	}
	if err := ValidateDimension(2, []float64{1, 0, 0}); err == nil {
		t.Fatal("不同维度必须拒绝")
	}
}
