// Package canaryjudge decides, from numbers alone, whether a new rule version is safe to move to the next rollout step.
//
// For each gate it answers one of three things:
//
//	fail     we are confident the gate is broken
//	pass     we are confident it is fine, and enough samples were seen
//	waiting  we cannot tell yet. This is a real answer and never counts as a pass.
//
// The judge never touches a database. The controller sends it counts and latencies. See ADR 0014.
package canaryjudge

import (
	"fmt"
	"math"
)

// Name is the component name, used by tests and version output.
const Name = "services/canary-judge"

// Results of one gate.
const (
	Pass    = "pass"
	Fail    = "fail"
	Waiting = "waiting"
)

// Metrics the judge can compute.
const (
	MetricBlockRateDelta  = "block_rate_delta"     // share of denied decisions, candidate minus baseline, as a fraction
	MetricP99LatencyDelta = "p99_latency_ms_delta" // 99th percentile latency, candidate minus baseline, in milliseconds
)

// Tuning that is a choice, not a measurement.
const (
	// TotalAlpha is the false alarm rate we allow over all the looks at one step.
	TotalAlpha = 0.05
	// MinSamplesToFail stops a gate from failing on a handful of calls, whatever the interval says.
	MinSamplesToFail = 20
	// MinLatencySamples is the fewest latencies per group before a 99th percentile means anything.
	MinLatencySamples = 100
	// BootstrapResamples is how many resamples estimate the interval of a latency difference.
	BootstrapResamples = 1000
	// MinAgentsToPass and MinAgentsToFail are the fewest different agents in each group before a block rate can pass or fail.
	// Calls from one agent are alike, so many calls from a few agents say little about the rule. They apply only when the
	// request lists the calls by agent.
	MinAgentsToPass = 5
	MinAgentsToFail = 3
)

// Gate is one check. Exactly one of Max and Min is set.
type Gate struct {
	Metric string   `json:"metric"`
	Max    *float64 `json:"max,omitempty"`
	Min    *float64 `json:"min,omitempty"`
}

// AgentCount is what one agent contributed to a group.
type AgentCount struct {
	Samples int `json:"samples"`
	Blocked int `json:"blocked"`
}

// Group is what was observed for one side of the comparison.
type Group struct {
	Samples    int       `json:"samples"`     // decisions seen
	Blocked    int       `json:"blocked"`     // how many of them were denied
	LatenciesU []float64 `json:"latenciesUs"` // a sample of decision latencies, in microseconds
	// Agents splits Samples and Blocked by agent. When it is given, the block rate interval allows for calls from one agent
	// being alike, and a rate needs enough different agents before it can pass or fail.
	Agents []AgentCount `json:"agents,omitempty"`
}

// Request is everything the judge needs.
type Request struct {
	Gates      []Gate `json:"gates"`
	MinSamples int    `json:"minSamples"`
	Canary     Group  `json:"canary"`
	Baseline   Group  `json:"baseline"`
	// Look is how many times this step has been judged, counting this one, starting at 1.
	// Each look is given a smaller share of the allowed error, so looking often cannot raise the false alarm rate.
	Look int `json:"look"`
}

// GateResult is the judge's answer for one gate.
type GateResult struct {
	Metric          string   `json:"metric"`
	Status          string   `json:"status"`
	Value           *float64 `json:"value"` // the estimated difference, or null with no data
	Limit           float64  `json:"limit"`
	Direction       string   `json:"direction"` // "max" or "min"
	CanarySamples   int      `json:"canarySamples"`
	BaselineSamples int      `json:"baselineSamples"`
	Low             *float64 `json:"low,omitempty"`  // lower end of the interval
	High            *float64 `json:"high,omitempty"` // upper end of the interval
	Note            string   `json:"note,omitempty"`
}

// Response holds one result per gate, in the order of the request, and the overall verdict.
type Response struct {
	Results []GateResult `json:"results"`
	// Verdict is fail if any gate failed, pass if every gate passed, otherwise waiting.
	Verdict string `json:"verdict"`
}

// alphaForLook splits TotalAlpha over an unlimited number of looks so the sum can never exceed it:
// look k gets TotalAlpha / (k * (k+1)), and those shares add up to exactly TotalAlpha.
func alphaForLook(k int) float64 {
	if k < 1 {
		k = 1
	}
	return TotalAlpha / (float64(k) * float64(k+1))
}

// Validate checks a request. A request that is wrong in shape is an error and never a pass.
func (r Request) Validate() error {
	if len(r.Gates) == 0 {
		return fmt.Errorf("a request needs at least one gate")
	}
	if r.MinSamples < 1 {
		return fmt.Errorf("minSamples must be at least 1")
	}
	for _, g := range r.Gates {
		if (g.Max == nil) == (g.Min == nil) {
			return fmt.Errorf("gate %q needs exactly one of max or min", g.Metric)
		}
		for _, v := range []*float64{g.Max, g.Min} {
			if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
				return fmt.Errorf("gate %q has a limit that is not a real number", g.Metric)
			}
		}
	}
	for name, g := range map[string]Group{"canary": r.Canary, "baseline": r.Baseline} {
		if g.Samples < 0 || g.Blocked < 0 || g.Blocked > g.Samples {
			return fmt.Errorf("%s counts do not add up", name)
		}
		if len(g.Agents) > 0 {
			var n, b int
			for _, a := range g.Agents {
				if a.Samples < 1 || a.Blocked < 0 || a.Blocked > a.Samples {
					return fmt.Errorf("%s has an agent whose counts do not add up", name)
				}
				n += a.Samples
				b += a.Blocked
			}
			if n != g.Samples || b != g.Blocked {
				return fmt.Errorf("%s agent counts do not add up to its totals", name)
			}
		}
		for _, l := range g.LatenciesU {
			if math.IsNaN(l) || math.IsInf(l, 0) || l < 0 {
				return fmt.Errorf("%s has a latency that is not a real, non-negative number", name)
			}
		}
	}
	return nil
}

// Judge runs every gate.
func Judge(r Request) (Response, error) {
	if err := r.Validate(); err != nil {
		return Response{}, err
	}
	alpha := alphaForLook(r.Look)
	resp := Response{Verdict: Pass}
	for _, g := range r.Gates {
		var res GateResult
		switch g.Metric {
		case MetricBlockRateDelta:
			res = judgeRate(g, r, alpha)
		case MetricP99LatencyDelta:
			res = judgeLatency(g, r, alpha)
		default:
			// A metric with no source of data can never pass: that is the rule, and it is the safe one.
			res = baseResult(g, r)
			res.Status = Waiting
			res.Note = "there is no data source for this metric yet, so it cannot pass"
		}
		resp.Results = append(resp.Results, res)
		switch {
		case res.Status == Fail:
			resp.Verdict = Fail
		case res.Status == Waiting && resp.Verdict != Fail:
			resp.Verdict = Waiting
		}
	}
	return resp, nil
}

func baseResult(g Gate, r Request) GateResult {
	res := GateResult{Metric: g.Metric, CanarySamples: r.Canary.Samples, BaselineSamples: r.Baseline.Samples, Direction: "max"}
	if g.Max != nil {
		res.Limit = *g.Max
	} else {
		res.Limit, res.Direction = *g.Min, "min"
	}
	return res
}

// verdict turns an interval for the difference into pass, fail or waiting for one gate.
func verdict(g Gate, d, lo, hi float64, enoughToPass, enoughToFail bool) string {
	if g.Max != nil {
		switch {
		case enoughToFail && lo > *g.Max:
			return Fail
		case enoughToPass && hi <= *g.Max:
			return Pass
		}
		return Waiting
	}
	switch {
	case enoughToFail && hi < *g.Min:
		return Fail
	case enoughToPass && lo >= *g.Min:
		return Pass
	}
	return Waiting
}

// judgeRate compares the share of denied decisions. If the baseline has no decisions at all (the rule was never enforced
// before), the baseline is "nothing was blocked", so the candidate's block rate is compared with zero.
func judgeRate(g Gate, r Request, alpha float64) GateResult {
	res := baseResult(g, r)
	n1, x1 := r.Canary.Samples, r.Canary.Blocked
	n0, x0 := r.Baseline.Samples, r.Baseline.Blocked
	if n0 == 0 {
		n0, x0 = n1, 0
		res.BaselineSamples = n0
		res.Note = "the rule was not enforced before, so the baseline is no blocking at all"
	}
	if n1 == 0 {
		res.Status = Waiting
		return res
	}
	z := zForTwoSided(alpha)
	d, lo, hi := diffInterval(x1, n1, x0, n0, z)
	passOK, failOK := n1 >= r.MinSamples && n0 >= r.MinSamples, n1 >= MinSamplesToFail && n0 >= MinSamplesToFail
	if len(r.Canary.Agents) > 0 {
		// Calls from one agent are alike, so the plain interval is too narrow. Widen it to the agent level, never narrower.
		se := clusterSE(r.Canary.Agents, r.Baseline.Agents, res.BaselineSamples != r.Baseline.Samples)
		lo, hi = math.Min(lo, d-z*se), math.Max(hi, d+z*se)
		baseAgents := len(r.Baseline.Agents)
		if res.BaselineSamples != r.Baseline.Samples {
			baseAgents = math.MaxInt // the baseline is "no blocking", so there are no baseline agents to count
		}
		passOK = passOK && len(r.Canary.Agents) >= MinAgentsToPass && baseAgents >= MinAgentsToPass
		failOK = failOK && len(r.Canary.Agents) >= MinAgentsToFail && baseAgents >= MinAgentsToFail
		if res.Note == "" && (!passOK || !failOK) && (len(r.Canary.Agents) < MinAgentsToPass || baseAgents < MinAgentsToPass) {
			res.Note = fmt.Sprintf("calls came from %d agents on the new version and %d on the old; at least %d of each are needed to pass", len(r.Canary.Agents), len(r.Baseline.Agents), MinAgentsToPass)
		}
	}
	res.Value, res.Low, res.High = &d, &lo, &hi
	res.Status = verdict(g, d, lo, hi, passOK, failOK)
	return res
}

// judgeLatency compares the 99th percentile latency in milliseconds. A failure also needs the Mann-Whitney test to find a
// real shift, so a few slow outliers alone cannot fail a rollout.
func judgeLatency(g Gate, r Request, alpha float64) GateResult {
	res := baseResult(g, r)
	toMs := func(us []float64) []float64 {
		out := make([]float64, len(us))
		for i, v := range us {
			out[i] = v / 1000
		}
		return out
	}
	cand, base := toMs(r.Canary.LatenciesU), toMs(r.Baseline.LatenciesU)
	res.CanarySamples, res.BaselineSamples = len(cand), len(base)
	if len(cand) == 0 {
		res.Status = Waiting
		return res
	}
	if len(base) == 0 {
		// Never enforced before: the baseline adds no time, so the candidate's own p99 is the delay it adds.
		base = make([]float64, len(cand))
		res.Note = "the rule was not enforced before, so the baseline adds no time"
	}
	seed := uint64(len(cand))*1_000_003 + uint64(len(base))
	est, lo, hi := bootstrapQuantileDiff(cand, base, 0.99, alpha, BootstrapResamples, seed)
	pValue, effect := mannWhitney(cand, base)
	res.Value, res.Low, res.High = &est, &lo, &hi

	enoughToPass := len(cand) >= max(r.MinSamples, MinLatencySamples) && len(base) >= MinLatencySamples
	// For a "max" gate a failure needs a real upward shift. For a "min" gate, a real downward one.
	shifted := pValue < alpha && ((g.Max != nil && effect > 0) || (g.Min != nil && effect < 0))
	enoughToFail := len(cand) >= MinLatencySamples && len(base) >= MinLatencySamples && shifted
	res.Status = verdict(g, est, lo, hi, enoughToPass, enoughToFail)
	if res.Note == "" && res.Status == Fail {
		res.Note = fmt.Sprintf("a Mann-Whitney test finds a real shift (p=%.2g)", pValue)
	}
	return res
}
