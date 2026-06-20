package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ires "github.com/zsiec/impair/result"
)

// tier1Transcript renders the Tier-1 results deterministically (no timestamp) for
// determinism + golden comparison.
func tier1Transcript(results []ires.Result) string {
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "%s/%s -> %s\n", r.Lib, r.Scenario, r.Verdict())
		mk := []string{"sent", "delivered", "injectedLoss", "fwdDropped", "recovered", "lost", "invariants"}
		for _, k := range mk {
			fmt.Fprintf(&b, "  %s=%d", k, int(r.Metrics[k]))
		}
		b.WriteString("\n")
		for _, c := range r.Checks {
			fmt.Fprintf(&b, "  [%s] %s\n", c.Name, c.Verdict)
		}
	}
	return b.String()
}

// TestTier1Deterministic: the Tier-1 run (IMPAIR seeded droplist -> ristgo flow
// core over a virtual clock) is byte-identical run to run — the bit-deterministic
// property that defines Tier-1.
func TestTier1Deterministic(t *testing.T) {
	if a, b := tier1Transcript(tier1Cells()), tier1Transcript(tier1Cells()); a != b {
		t.Fatalf("Tier-1 run is not deterministic:\n--- a ---\n%s\n--- b ---\n%s", a, b)
	}
}

// TestTier1Golden pins the Tier-1 verdicts + recovery accounting. A regression in
// the IMPAIR droplist or the ristgo flow core surfaces as a diff. Set
// UPDATE_GOLDEN=1 to regenerate after an intentional change.
func TestTier1Golden(t *testing.T) {
	got := tier1Transcript(tier1Cells())
	path := filepath.Join("testdata", "golden_tier1.txt")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("golden updated")
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run `UPDATE_GOLDEN=1 go test`): %v", err)
	}
	if got != string(want) {
		t.Fatalf("Tier-1 verdicts drifted from golden %s:\n--- got ---\n%s", path, got)
	}
}
