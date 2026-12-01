package compiler

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const bucketVectorFile = "../../conformance/bucket.json"

type bucketCase struct {
	PolicyKey string `json:"policy_key"`
	AgentID   string `json:"agent_id"`
	Bucket    int    `json:"bucket"`
}

// Run `UPDATE_CONFORMANCE=1 go test ./services/compiler -run TestBucketVectors` to rewrite the
// file. Only do that on purpose: changing it breaks every other language.
func TestBucketVectors(t *testing.T) {
	inputs := [][2]string{
		{"pii-outbound-email", "agent-001"},
		{"pii-outbound-email", "agent-002"},
		{"refund-limit", "agent-001"},
		{"refund-limit", "support-bot"},
		{"ab", "c"},
		{"a", "bc"},
		{"k", ""},
		{"", "agent"},
		{"unicode-key", "agent-ü-日本"},
	}
	if os.Getenv("UPDATE_CONFORMANCE") == "1" {
		var out []bucketCase
		for _, in := range inputs {
			out = append(out, bucketCase{in[0], in[1], Bucket(in[0], in[1])})
		}
		b, _ := json.MarshalIndent(map[string]any{"cases": out}, "", "  ")
		if err := os.MkdirAll(filepath.Dir(bucketVectorFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bucketVectorFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(bucketVectorFile)
	if err != nil {
		t.Fatalf("missing conformance file: %v", err)
	}
	var f struct {
		Cases []bucketCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < len(inputs) {
		t.Fatalf("conformance file has %d cases, want at least %d", len(f.Cases), len(inputs))
	}
	for _, c := range f.Cases {
		if got := Bucket(c.PolicyKey, c.AgentID); got != c.Bucket {
			t.Errorf("Bucket(%q,%q) = %d, file says %d", c.PolicyKey, c.AgentID, got, c.Bucket)
		}
	}
}

func TestBucketSeparatorPreventsCollision(t *testing.T) {
	// Not guaranteed different in theory, but these two inputs must not be the same hash input.
	if Bucket("ab", "c") == Bucket("a", "bc") && Bucket("ab", "d") == Bucket("a", "bd") {
		t.Fatal("key and agent id look concatenated without a separator")
	}
}

func TestBucketRangeAndStability(t *testing.T) {
	for i := 0; i < 5000; i++ {
		b := Bucket("p", fmt.Sprintf("agent-%d", i))
		if b < 0 || b >= BucketCount {
			t.Fatalf("bucket %d out of range", b)
		}
		if b != Bucket("p", fmt.Sprintf("agent-%d", i)) {
			t.Fatal("bucket is not stable")
		}
	}
}

func TestCohortExposureIsCloseToPercent(t *testing.T) {
	const n = 50000
	for _, pct := range []int{1, 5, 25, 50} {
		in := 0
		for i := 0; i < n; i++ {
			if InCohort("policy-x", fmt.Sprintf("agent-%d", i), pct) {
				in++
			}
		}
		got := float64(in) / n * 100
		// Generous band so this never flakes: the hash is fixed, so this is deterministic anyway.
		if got < float64(pct)*0.8 || got > float64(pct)*1.2 {
			t.Errorf("%d%% cohort exposed %.2f%% of agents", pct, got)
		}
	}
}

func TestCohortsOnlyGrow(t *testing.T) {
	steps := []int{1, 5, 25, 100}
	for i := 0; i < 5000; i++ {
		agent := fmt.Sprintf("agent-%d", i)
		was := false
		for _, p := range steps {
			now := InCohort("policy-x", agent, p)
			if was && !now {
				t.Fatalf("%s left the cohort when it widened to %d%%", agent, p)
			}
			was = now
		}
	}
	if InCohort("p", "a", 0) || !InCohort("p", "a", 100) {
		t.Fatal("0 must expose nobody and 100 everybody")
	}
}
