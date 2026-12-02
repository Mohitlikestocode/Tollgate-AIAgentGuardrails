package canaryjudge

import (
	"bytes"
	"encoding/json"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func f(v float64) *float64 { return &v }

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.6f, want %.6f (within %g)", name, got, want, tol)
	}
}

func TestNormalQuantileMatchesKnownValues(t *testing.T) {
	near(t, "z(0.975)", normalQuantile(0.975), 1.959964, 1e-5)
	near(t, "z(0.995)", normalQuantile(0.995), 2.575829, 1e-5)
	near(t, "z(0.5)", normalQuantile(0.5), 0, 1e-9)
	near(t, "z(0.999)", normalQuantile(0.999), 3.090232, 1e-5)
	near(t, "two sided alpha 0.05", zForTwoSided(0.05), 1.959964, 1e-5)
	near(t, "survival(1.96)", normalSurvival(1.96), 0.024998, 1e-5)
}

func TestWilsonMatchesKnownValues(t *testing.T) {
	p, lo, hi := wilson(5, 10, 1.959964)
	near(t, "p", p, 0.5, 1e-9)
	near(t, "low", lo, 0.2366, 1e-3)
	near(t, "high", hi, 0.7634, 1e-3)
	_, lo, hi = wilson(0, 20, 1.959964)
	if lo != 0 || hi < 0.1 || hi > 0.2 {
		t.Errorf("0 of 20 must still allow a real rate of about 16 percent, got %.3f..%.3f", lo, hi)
	}
	if _, lo, hi := wilson(0, 0, 2); lo != 0 || hi != 1 {
		t.Error("no data means anything is possible")
	}
}

func TestMannWhitneyKnownCases(t *testing.T) {
	p, effect := mannWhitney([]float64{1, 2, 3, 4, 5}, []float64{6, 7, 8, 9, 10})
	if p < 0.005 || p > 0.02 || effect >= 0 {
		t.Errorf("completely separated samples: p=%.4f effect=%.2f", p, effect)
	}
	p, effect = mannWhitney([]float64{6, 7, 8, 9, 10}, []float64{1, 2, 3, 4, 5})
	if p < 0.005 || p > 0.02 || effect <= 0 {
		t.Errorf("the other way round: p=%.4f effect=%.2f", p, effect)
	}
	same := make([]float64, 200)
	for i := range same {
		same[i] = float64(i % 17)
	}
	if p, _ := mannWhitney(same, same); p < 0.9 {
		t.Errorf("identical samples must look the same, p=%.3f", p)
	}
	// Ties everywhere must not divide by zero.
	if p, _ := mannWhitney([]float64{1, 1, 1}, []float64{1, 1, 1}); p != 1 {
		t.Errorf("all ties: p=%v", p)
	}
	if p, _ := mannWhitney(nil, []float64{1}); p != 1 {
		t.Error("no data means no evidence")
	}
}

func TestAlphaSharesNeverAddUpToMoreThanTheTotal(t *testing.T) {
	var sum float64
	for k := 1; k <= 100000; k++ {
		sum += alphaForLook(k)
	}
	if sum > TotalAlpha+1e-12 {
		t.Fatalf("the shares add up to %.10f, more than %v", sum, TotalAlpha)
	}
	if alphaForLook(1) <= alphaForLook(2) || alphaForLook(0) != alphaForLook(1) {
		t.Fatal("later looks get less, and look 0 counts as the first")
	}
}

func TestBootstrapIsDeterministicAndSensible(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	a := make([]float64, 300)
	b := make([]float64, 300)
	for i := range a {
		a[i] = 1 + rng.Float64()
		b[i] = 5 + rng.Float64()
	}
	e1, l1, h1 := bootstrapQuantileDiff(a, b, 0.99, 0.05, 500, 7)
	e2, l2, h2 := bootstrapQuantileDiff(a, b, 0.99, 0.05, 500, 7)
	if e1 != e2 || l1 != l2 || h1 != h2 {
		t.Fatal("the same input must give the same interval")
	}
	if e1 > -3.5 || e1 < -4.5 || l1 > e1+0.01 || h1 < e1-0.01 || l1 > h1 {
		t.Fatalf("est=%.3f interval %.3f..%.3f", e1, l1, h1)
	}
}

func TestNothingPassesWithoutData(t *testing.T) {
	resp, err := Judge(Request{Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(0.02)}, {Metric: MetricP99LatencyDelta, Max: f(2)}}, MinSamples: 100, Look: 1})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Verdict != Waiting {
		t.Fatalf("no data must be waiting, got %s", resp.Verdict)
	}
	for _, r := range resp.Results {
		if r.Status != Waiting || r.Value != nil {
			t.Errorf("%s: want waiting with no value, got %+v", r.Metric, r)
		}
	}
}

func rateReq(max float64, n1, x1, n0, x0, minSamples, look int) Request {
	return Request{Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(max)}}, MinSamples: minSamples, Look: look,
		Canary: Group{Samples: n1, Blocked: x1}, Baseline: Group{Samples: n0, Blocked: x0}}
}

func status(t *testing.T, r Request) string {
	t.Helper()
	resp, err := Judge(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Results[0].Status
}

func TestBlockRateGate(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		want string
	}{
		{"same rate, plenty of data, passes", rateReq(0.02, 2000, 20, 2000, 20, 500, 1), Pass},
		{"half the calls blocked, fails", rateReq(0.02, 200, 100, 2000, 20, 100, 1), Fail},
		{"a little worse but inside the limit, passes", rateReq(0.05, 3000, 60, 3000, 30, 500, 1), Pass},
		{"worse and clearly over the limit, fails", rateReq(0.02, 1000, 120, 1000, 10, 100, 1), Fail},
		{"too few samples to pass", rateReq(0.02, 50, 0, 2000, 0, 500, 1), Waiting},
		{"too few samples to fail, whatever the numbers", rateReq(0.02, 10, 10, 2000, 0, 5, 1), Waiting},
		{"borderline stays undecided", rateReq(0.02, 300, 12, 3000, 30, 100, 1), Waiting},
		{"never enforced before and no blocking, passes", rateReq(0.02, 400, 0, 0, 0, 200, 1), Pass},
		{"never enforced before and half blocked, fails", rateReq(0.02, 200, 100, 0, 0, 100, 1), Fail},
		{"no canary calls yet", rateReq(0.02, 0, 0, 1000, 5, 100, 1), Waiting},
	}
	for _, c := range cases {
		if got := status(t, c.req); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestMinGate(t *testing.T) {
	r := rateReq(0, 1000, 50, 1000, 10, 100, 1)
	r.Gates = []Gate{{Metric: MetricBlockRateDelta, Min: f(-0.01)}} // the block rate must not fall by more than 1 point
	if got := status(t, r); got != Pass {
		t.Errorf("a rate that went up is above the floor: %s", got)
	}
	r = rateReq(0, 2000, 0, 2000, 400, 100, 1)
	r.Gates = []Gate{{Metric: MetricBlockRateDelta, Min: f(-0.01)}}
	if got := status(t, r); got != Fail {
		t.Errorf("a rate that fell 20 points is below the floor: %s", got)
	}
}

func TestMoreLooksNeedStrongerEvidence(t *testing.T) {
	// The same data that fails the gate at the first look is not enough at the thousandth, because that look was given
	// a much smaller share of the allowed error.
	r := rateReq(0.02, 100, 12, 1000, 20, 50, 1)
	if got := status(t, r); got != Fail {
		t.Fatalf("at the first look this is a failure, got %s", got)
	}
	r.Look = 5000
	if got := status(t, r); got != Waiting {
		t.Fatalf("at look 5000 it must need more evidence, got %s", got)
	}
	// And plainly broken data still fails at any look.
	r = rateReq(0.02, 400, 200, 4000, 40, 100, 5000)
	if got := status(t, r); got != Fail {
		t.Fatalf("a large effect fails at any look, got %s", got)
	}
}

func TestLookingOftenDoesNotRaiseTheFalseAlarmRate(t *testing.T) {
	// Candidate and baseline are identical: both block 2 percent. The gate allows no extra blocking at all, so any
	// failure is a false alarm. Judge after every batch of calls, 60 times, in 400 independent runs.
	rng := rand.New(rand.NewPCG(42, 99))
	falseAlarms := 0
	for run := 0; run < 400; run++ {
		var n1, x1, n0, x0 int
		for look := 1; look <= 60; look++ {
			for i := 0; i < 25; i++ {
				n1++
				if rng.Float64() < 0.02 {
					x1++
				}
				n0++
				if rng.Float64() < 0.02 {
					x0++
				}
			}
			resp, _ := Judge(rateReq(0, n1, x1, n0, x0, 10_000_000, look))
			if resp.Results[0].Status == Fail {
				falseAlarms++
				break
			}
		}
	}
	// With a total allowance of 5 percent the expectation is at most 20 of 400. The method is conservative, so it is usually far fewer.
	if falseAlarms > 20 {
		t.Fatalf("%d false alarms in 400 runs is above the 5 percent allowance", falseAlarms)
	}
	t.Logf("false alarms: %d of 400 runs, 60 looks each", falseAlarms)
}

func TestAPassNeverHappensBelowTheMinimumSamples(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 8))
	for i := 0; i < 3000; i++ {
		n1, n0 := rng.IntN(300), rng.IntN(300)
		minS := 1 + rng.IntN(400)
		r := rateReq(rng.Float64()*0.2, n1, rng.IntN(n1+1), n0, rng.IntN(n0+1), minS, 1+rng.IntN(50))
		resp, err := Judge(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Results[0].Status == Pass && (n1 < minS || (n0 > 0 && n0 < minS)) {
			t.Fatalf("passed with %d canary and %d baseline samples when %d are required: %+v", n1, n0, minS, r)
		}
	}
}

func latencies(rng *rand.Rand, n int, base float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = base + rng.Float64()*base*0.2 // microseconds
	}
	return out
}

func TestLatencyGate(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	gate := []Gate{{Metric: MetricP99LatencyDelta, Max: f(2)}} // 2 ms
	run := func(canary, baseline []float64, minSamples int) string {
		resp, err := Judge(Request{Gates: gate, MinSamples: minSamples, Look: 1, Canary: Group{LatenciesU: canary}, Baseline: Group{LatenciesU: baseline}})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Results[0].Status
	}
	if got := run(latencies(rng, 400, 1000), latencies(rng, 400, 1000), 100); got != Pass {
		t.Errorf("the same latency passes: %s", got)
	}
	if got := run(latencies(rng, 400, 6000), latencies(rng, 400, 1000), 100); got != Fail {
		t.Errorf("5 ms slower fails a 2 ms limit: %s", got)
	}
	if got := run(latencies(rng, 400, 2000), latencies(rng, 400, 1000), 100); got != Pass {
		t.Errorf("1 ms slower is inside a 2 ms limit: %s", got)
	}
	if got := run(latencies(rng, 30, 1000), latencies(rng, 30, 1000), 10); got != Waiting {
		t.Errorf("30 samples cannot say anything about a 99th percentile: %s", got)
	}
	// One huge outlier is not a shift.
	c := latencies(rng, 500, 1000)
	c[3] = 90_000_000
	if got := run(c, latencies(rng, 500, 1000), 100); got == Fail {
		t.Errorf("a single outlier must not fail a rollout")
	}
	// Never enforced before: the baseline adds no time.
	if got := run(latencies(rng, 300, 1000), nil, 100); got != Pass {
		t.Errorf("a rule that adds about 1 ms against nothing passes a 2 ms limit: %s", got)
	}
	if got := run(latencies(rng, 300, 9000), nil, 100); got != Fail {
		t.Errorf("a rule that adds 9 ms against nothing fails: %s", got)
	}
}

func TestUnknownMetricsCanNeverPass(t *testing.T) {
	resp, err := Judge(Request{Gates: []Gate{{Metric: "task_success_delta", Min: f(-0.01)}, {Metric: MetricBlockRateDelta, Max: f(0.5)}}, MinSamples: 10, Look: 1,
		Canary: Group{Samples: 1000, Blocked: 1}, Baseline: Group{Samples: 1000, Blocked: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Results[0].Status != Waiting || resp.Results[1].Status != Pass || resp.Verdict != Waiting {
		t.Fatalf("a metric with no data stays waiting and holds the verdict back: %+v", resp)
	}
}

func TestVerdictPriority(t *testing.T) {
	resp, _ := Judge(Request{Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(0.02)}, {Metric: "other", Max: f(1)}}, MinSamples: 50, Look: 1,
		Canary: Group{Samples: 300, Blocked: 150}, Baseline: Group{Samples: 3000, Blocked: 30}})
	if resp.Verdict != Fail {
		t.Fatalf("a failure beats a waiting gate: %s", resp.Verdict)
	}
}

func TestBadRequestsAreRefused(t *testing.T) {
	bad := map[string]Request{
		"no gates":            {MinSamples: 1},
		"no minimum":          {Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(1)}}},
		"both limits":         {MinSamples: 1, Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(1), Min: f(0)}}},
		"neither limit":       {MinSamples: 1, Gates: []Gate{{Metric: MetricBlockRateDelta}}},
		"nan limit":           {MinSamples: 1, Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(math.NaN())}}},
		"blocked above total": {MinSamples: 1, Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(1)}}, Canary: Group{Samples: 5, Blocked: 6}},
		"negative samples":    {MinSamples: 1, Gates: []Gate{{Metric: MetricBlockRateDelta, Max: f(1)}}, Baseline: Group{Samples: -1}},
		"negative latency":    {MinSamples: 1, Gates: []Gate{{Metric: MetricP99LatencyDelta, Max: f(1)}}, Canary: Group{LatenciesU: []float64{-1}}},
		"nan latency":         {MinSamples: 1, Gates: []Gate{{Metric: MetricP99LatencyDelta, Max: f(1)}}, Canary: Group{LatenciesU: []float64{math.NaN()}}},
	}
	for name, r := range bad {
		if _, err := Judge(r); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

const testToken = "judge-test-token-judge-test-token-0123456789"

func post(h http.Handler, body any, token string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	if s, ok := body.(string); ok {
		b = []byte(s)
	}
	req := httptest.NewRequest("POST", "/v1/judge", bytes.NewReader(b))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestServer(t *testing.T) {
	h := Handler(testToken)
	good := rateReq(0.02, 2000, 20, 2000, 20, 500, 1)

	rec := post(h, good, testToken)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var resp Response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Verdict != Pass || resp.Results[0].Value == nil {
		t.Fatalf("%v %+v", err, resp)
	}

	for name, tok := range map[string]string{"none": "", "wrong": "nope", "short": "x"} {
		if rec := post(h, good, tok); rec.Code != 401 {
			t.Errorf("%s token: want 401, got %d", name, rec.Code)
		}
	}
	if rec := post(Handler(""), good, ""); rec.Code != 401 {
		t.Error("a service started with no token must refuse everything")
	}
	if rec := post(h, "{nope", testToken); rec.Code != 400 {
		t.Errorf("garbage must be 400, got %d", rec.Code)
	}
	if rec := post(h, `{"gates":[],"surprise":1}`, testToken); rec.Code != 400 {
		t.Errorf("unknown fields must be 400, got %d", rec.Code)
	}
	if rec := post(h, rateReq(0.02, 5, 6, 5, 0, 1, 1), testToken); rec.Code != 422 {
		t.Errorf("counts that do not add up must be 422, never a pass, got %d", rec.Code)
	}
	huge := `{"gates":[{"metric":"block_rate_delta","max":1}],"minSamples":1,"canary":{"latenciesUs":[` + strings.Repeat("1,", 6<<20) + `1]}}`
	if rec := post(h, huge, testToken); rec.Code != 413 {
		t.Errorf("a huge body must be 413, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Error("health is open")
	}
}

func agents(k, calls int, blockedByAgent ...int) []AgentCount {
	out := make([]AgentCount, k)
	for i := range out {
		out[i].Samples = calls
		if i < len(blockedByAgent) {
			out[i].Blocked = blockedByAgent[i]
		}
	}
	return out
}

func sum(a []AgentCount) (n, b int) {
	for _, x := range a {
		n += x.Samples
		b += x.Blocked
	}
	return
}

func withAgents(max float64, can, base []AgentCount, look int) Request {
	n1, x1 := sum(can)
	n0, x0 := sum(base)
	r := rateReq(max, n1, x1, n0, x0, 20, look)
	r.Canary.Agents, r.Baseline.Agents = can, base
	return r
}

func TestFewAgentsCannotPassOrFailARate(t *testing.T) {
	// 600 calls each but from only 3 agents: calls from one agent are alike, so this says little about the rule.
	if got := status(t, withAgents(0.05, agents(3, 200), agents(3, 200), 1)); got != Waiting {
		t.Fatalf("3 agents each must wait, got %s", got)
	}
	// Plenty of agents with no blocking passes.
	if got := status(t, withAgents(0.05, agents(8, 75), agents(8, 75), 1)); got != Pass {
		t.Fatalf("8 agents each with no blocking must pass, got %s", got)
	}
	// Blocking everything from 3 agents is enough agents to fail, and clearly over the limit.
	if got := status(t, withAgents(0.05, agents(3, 100, 100, 100, 100), agents(8, 40), 1)); got != Fail {
		t.Fatalf("a rule that blocks every call must fail, got %s", got)
	}
}

func TestOneAgentThatBlocksEverythingWidensTheInterval(t *testing.T) {
	can := agents(10, 100, 100) // one agent of ten is blocked every time: 10 percent overall
	base := agents(10, 100)
	plain := rateReq(0.2, 1000, 100, 1000, 0, 20, 1) // the same totals, treated as independent calls
	if got := status(t, plain); got != Pass {
		t.Fatalf("treated as independent calls this looks safe, got %s", got)
	}
	if got := status(t, withAgents(0.2, can, base, 1)); got != Waiting {
		t.Fatalf("grouped by agent the evidence is much weaker, so it must wait, got %s", got)
	}
}

func TestAgentCountsMustAddUp(t *testing.T) {
	r := withAgents(0.05, agents(6, 10), agents(6, 10), 1)
	r.Canary.Agents[0].Samples = 11
	if r.Validate() == nil {
		t.Fatal("agent counts that do not add up to the totals must be refused")
	}
	r = withAgents(0.05, agents(6, 10), agents(6, 10), 1)
	r.Canary.Agents[1].Blocked = 99
	if r.Validate() == nil {
		t.Fatal("an agent with more blocked than calls must be refused")
	}
}

func TestANeverEnforcedBaselineNeedsOnlyEnoughCanaryAgents(t *testing.T) {
	r := withAgents(0.05, agents(6, 20), nil, 1)
	r.Baseline = Group{}
	if got := status(t, r); got != Pass {
		t.Fatalf("got %s", got)
	}
}
