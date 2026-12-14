package canaryjudge

// A simulation of the block rate gate over one rollout step, judged again and again the way the controller does it.
// It answers two questions: how often is a change that is within its limit rolled back anyway, and how many calls does
// it take to catch one that is over. Run with TG_WRITE_BENCH=1 to write bench/results/judge-calibration.json.
//
// The traffic is made up: independent calls, or calls from 100 agents where the blocks come from only a few of them.
// It measures the statistics of the judge, not any real system.

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
)

const (
	simLimit   = 0.02 // the gate: at most 2 points more blocking
	simBase    = 0.02 // the old version's block rate
	simPerLook = 250  // new calls on each side between two looks
	simLooks   = 40
	simMin     = 500 // minSamples
	simAgents  = 100 // agents on each side
)

type simCase struct {
	// Added is how much more the new version really blocks, as a fraction.
	Added float64 `json:"addedBlockRate"`
	// Clustered: all blocks come from a tenth of the agents, instead of every call being alike.
	Clustered bool `json:"clusteredAgents"`
	// Method is "judge" (what Tollgate runs), "judge-ignoring-agents" or "naive" (a 95% interval at every look).
	Method string `json:"method"`
}

type simResult struct {
	simCase
	Trials     int     `json:"trials"`
	RolledBack float64 `json:"rolledBack"`
	Passed     float64 `json:"passed"`
	Undecided  float64 `json:"undecided"`
	// MedianCallsToRollBack is on the new version, over the trials that rolled back. 0 if none did.
	MedianCallsToRollBack int `json:"medianCallsToRollBack"`
}

// simSide draws one look's calls for one side and adds them to the per agent counts.
func simSide(r *rand.Rand, agents []AgentCount, rates []float64) {
	for range simPerLook {
		i := r.IntN(len(agents))
		agents[i].Samples++
		if r.Float64() < rates[i] {
			agents[i].Blocked++
		}
	}
}

func simRates(r *rand.Rand, rate float64, clustered bool) []float64 {
	rates := make([]float64, simAgents)
	for i := range rates {
		switch {
		case !clustered:
			rates[i] = rate
		case r.Float64() < 0.1: // which agents hit the rule is chance, separately on each side
			rates[i] = rate * 10
		}
	}
	return rates
}

func simGroup(agents []AgentCount, keep bool) Group {
	var g Group
	for _, a := range agents {
		if a.Samples == 0 {
			continue
		}
		g.Samples += a.Samples
		g.Blocked += a.Blocked
		if keep {
			g.Agents = append(g.Agents, a)
		}
	}
	return g
}

func simulate(t *testing.T, c simCase, trials int) simResult {
	t.Helper()
	limit := simLimit
	gates := []Gate{{Metric: MetricBlockRateDelta, Max: &limit}}
	res := simResult{simCase: c, Trials: trials}
	var calls []int
	var back, passed int
	for trial := range trials {
		r := rand.New(rand.NewPCG(uint64(trial)+1, 0x746f6c6c67617465))
		newRates, oldRates := simRates(r, simBase+c.Added, c.Clustered), simRates(r, simBase, c.Clustered)
		newA, oldA := make([]AgentCount, simAgents), make([]AgentCount, simAgents)
		for look := 1; look <= simLooks; look++ {
			simSide(r, newA, newRates)
			simSide(r, oldA, oldRates)
			req := Request{Gates: gates, MinSamples: simMin, Look: look,
				Canary: simGroup(newA, c.Method == "judge"), Baseline: simGroup(oldA, c.Method == "judge")}
			var status string
			if c.Method == "naive" {
				_, lo, hi := diffInterval(req.Canary.Blocked, req.Canary.Samples, req.Baseline.Blocked, req.Baseline.Samples, zForTwoSided(TotalAlpha))
				enough := req.Canary.Samples >= simMin
				status = verdict(gates[0], 0, lo, hi, enough, req.Canary.Samples >= MinSamplesToFail)
			} else {
				out, err := Judge(req)
				if err != nil {
					t.Fatal(err)
				}
				status = out.Verdict
			}
			if status == Fail {
				back++
				calls = append(calls, req.Canary.Samples)
			}
			if status == Pass {
				passed++
			}
			if status != Waiting {
				break
			}
		}
	}
	res.RolledBack = float64(back) / float64(trials)
	res.Passed = float64(passed) / float64(trials)
	res.Undecided = float64(trials-back-passed) / float64(trials)
	if len(calls) > 0 {
		slices.Sort(calls)
		res.MedianCallsToRollBack = calls[len(calls)/2]
	}
	return res
}

// A change that sits exactly on its limit is the hardest harmless case. The judge promises to roll such a change back
// no more than TotalAlpha of the time over all its looks.
func TestAChangeOnItsLimitIsRarelyRolledBack(t *testing.T) {
	got := simulate(t, simCase{Added: simLimit, Method: "judge"}, 300)
	if got.RolledBack > TotalAlpha {
		t.Fatalf("rolled back %.3f of the time, more than %.3f", got.RolledBack, TotalAlpha)
	}
}

func TestWriteCalibrationResults(t *testing.T) {
	if os.Getenv("TG_WRITE_BENCH") != "1" {
		t.Skip("set TG_WRITE_BENCH=1 to write bench/results/judge-calibration.json")
	}
	var results []simResult
	for _, clustered := range []bool{false, true} {
		for _, added := range []float64{0, simLimit, 0.05, 0.10} {
			methods := []string{"naive", "judge"}
			if clustered {
				methods = []string{"naive", "judge-ignoring-agents", "judge"}
			}
			for _, m := range methods {
				results = append(results, simulate(t, simCase{Added: added, Clustered: clustered, Method: m}, 2000))
			}
		}
	}
	raw, err := json.MarshalIndent(map[string]any{
		"what": "simulated block rate gate over one rollout step; made-up traffic, not a real system",
		"how":  "TG_WRITE_BENCH=1 go test ./services/canary-judge -run WriteCalibration",
		"setup": map[string]any{"gateMaxAddedBlockRate": simLimit, "oldBlockRate": simBase, "newCallsPerSidePerLook": simPerLook,
			"maxLooks": simLooks, "minSamples": simMin, "agentsPerSide": simAgents},
		"results": results,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("../../bench/results/judge-calibration.json", append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
