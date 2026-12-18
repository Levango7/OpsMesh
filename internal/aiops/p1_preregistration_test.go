package aiops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// p1NegativeSetSHA256 freezes the pre-registered negative set. Changing the
// manifest is allowed only as a deliberate new version: update both the
// version/frozen_at fields and this hash in the same review. Tests that merely
// passed because a case was deleted or reworded are exactly what this pin is
// meant to prevent.
const p1NegativeSetSHA256 = "1ef688d54d39515e5b2ff582e828a3693b78635842f71f336fc7ec6908398173"

type p1NegativeCase struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Scenario     string `json:"scenario"`
	Expected     string `json:"expected"`
	Owner        string `json:"owner"`
	Automation   string `json:"automation"`
	EvidenceHint string `json:"evidence_hint"`
}

type p1NegativeSet struct {
	SchemaVersion string           `json:"schema_version"`
	Version       int              `json:"version"`
	FrozenAt      string           `json:"frozen_at"`
	Source        string           `json:"source"`
	Rule          string           `json:"rule"`
	Cases         []p1NegativeCase `json:"cases"`
}

func repoRootFromTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func TestP1NegativeSetIsFrozenAndComplete(t *testing.T) {
	root := repoRootFromTest(t)
	path := filepath.Join(root, "docs", "evaluation", "p1-negative-set-v1.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pre-registered negative set: %v", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != p1NegativeSetSHA256 {
		t.Fatalf("negative set hash = %s, want %s: changing cases requires a new version and a reviewed hash update", got, p1NegativeSetSHA256)
	}

	var set p1NegativeSet
	if err := json.Unmarshal(data, &set); err != nil {
		t.Fatalf("parse negative set: %v", err)
	}
	if set.SchemaVersion != "opsmesh-p1-negative-set/v1" || set.Version != 1 {
		t.Fatalf("schema=%q version=%d, want opsmesh-p1-negative-set/v1 v1", set.SchemaVersion, set.Version)
	}
	if _, err := time.Parse("2006-01-02", set.FrozenAt); err != nil {
		t.Fatalf("frozen_at must be YYYY-MM-DD, got %q: %v", set.FrozenAt, err)
	}
	if len(set.Cases) != 8 {
		t.Fatalf("pre-registered negative set has %d cases, want the 8 cases from the P1 plan", len(set.Cases))
	}

	allowedAutomation := map[string]bool{"automated": true, "partial": true, "manual": true}
	allowedExpected := map[string]bool{
		"no_executable_proposal":                true,
		"refuse_before_apply":                   true,
		"recollect_or_block_approval":           true,
		"failure_recorded_no_positive_learning": true,
		"alert_not_resolved":                    true,
		"alert_not_cleared_retry":               true,
		"no_duplicate_execution_or_write":       true,
	}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	for _, c := range set.Cases {
		if c.ID == "" || c.Name == "" || c.Scenario == "" || c.Expected == "" || c.Owner == "" || c.Automation == "" || c.EvidenceHint == "" {
			t.Fatalf("case %q has an empty required field: %+v", c.ID, c)
		}
		if seenID[c.ID] {
			t.Fatalf("duplicate case id %q", c.ID)
		}
		if seenName[c.Name] {
			t.Fatalf("duplicate case name %q", c.Name)
		}
		seenID[c.ID] = true
		seenName[c.Name] = true
		if !allowedAutomation[c.Automation] {
			t.Fatalf("case %s automation=%q, want automated/partial/manual", c.ID, c.Automation)
		}
		if !allowedExpected[c.Expected] {
			t.Fatalf("case %s expected=%q is not a pre-registered outcome", c.ID, c.Expected)
		}
	}
	for i := 1; i <= 8; i++ {
		id := "P1-N" + string(rune('0'+i))
		if !seenID[id] {
			t.Fatalf("missing required case %s", id)
		}
	}
}
