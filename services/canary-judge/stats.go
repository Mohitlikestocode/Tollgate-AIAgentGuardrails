package canaryjudge

import (
	"math"
	"math/rand/v2"
	"sort"
)

// zForTwoSided returns the z value that leaves alpha/2 in each tail of the normal distribution.
// It uses the inverse of the normal CDF (Acklam's rational approximation, accurate to about 1e-9),
// which is far more than a go/no-go decision needs.
func zForTwoSided(alpha float64) float64 {
	return normalQuantile(1 - alpha/2)
}

func normalQuantile(p float64) float64 {
	if p <= 0 {
		return math.Inf(-1)
	}
	if p >= 1 {
		return math.Inf(1)
	}
	a := [...]float64{-3.969683028665376e+01, 2.209460984245205e+02, -2.759285104469687e+02, 1.383577518672690e+02, -3.066479806614716e+01, 2.506628277459239e+00}
	b := [...]float64{-5.447609879822406e+01, 1.615858368580409e+02, -1.556989798598866e+02, 6.680131188771972e+01, -1.328068155288572e+01}
	c := [...]float64{-7.784894002430293e-03, -3.223964580411365e-01, -2.400758277161838e+00, -2.549732539343734e+00, 4.374664141464968e+00, 2.938163982698783e+00}
	d := [...]float64{7.784695709041462e-03, 3.224671290700398e-01, 2.445134137142996e+00, 3.754408661907416e+00}
	const low = 0.02425
	switch {
	case p < low:
		q := math.Sqrt(-2 * math.Log(p))
		return (((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	case p <= 1-low:
		q := p - 0.5
		r := q * q
		return (((((a[0]*r+a[1])*r+a[2])*r+a[3])*r+a[4])*r + a[5]) * q / (((((b[0]*r+b[1])*r+b[2])*r+b[3])*r+b[4])*r + 1)
	default:
		q := math.Sqrt(-2 * math.Log(1-p))
		return -(((((c[0]*q+c[1])*q+c[2])*q+c[3])*q+c[4])*q + c[5]) / ((((d[0]*q+d[1])*q+d[2])*q+d[3])*q + 1)
	}
}

// normalSurvival is P(Z > z) for a standard normal Z.
func normalSurvival(z float64) float64 { return 0.5 * math.Erfc(z/math.Sqrt2) }

// wilson is the Wilson score interval for a proportion x/n at the given z. It behaves well at small n and at 0 or 1,
// where the simple "plus or minus" interval does not.
func wilson(x, n int, z float64) (p, lo, hi float64) {
	if n == 0 {
		return 0, 0, 1
	}
	nf := float64(n)
	p = float64(x) / nf
	z2 := z * z
	denom := 1 + z2/nf
	centre := (p + z2/(2*nf)) / denom
	half := z * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf)) / denom
	return p, math.Max(0, centre-half), math.Min(1, centre+half)
}

// diffInterval is Newcombe's hybrid score interval for the difference p1 - p0 of two proportions. It is built from the
// two Wilson intervals, so it is honest at small counts and when a rate is 0.
func diffInterval(x1, n1, x0, n0 int, z float64) (d, lo, hi float64) {
	p1, l1, u1 := wilson(x1, n1, z)
	p0, l0, u0 := wilson(x0, n0, z)
	d = p1 - p0
	lo = d - math.Sqrt((p1-l1)*(p1-l1)+(u0-p0)*(u0-p0))
	hi = d + math.Sqrt((u1-p1)*(u1-p1)+(p0-l0)*(p0-l0))
	return d, lo, hi
}

// quantile returns the q-th quantile (0 to 1) by the nearest-rank method on sorted data.
// clusterSE is the standard error of the difference of two block rates when calls are grouped by agent. Each group's rate
// is total blocked over total calls, and its variance comes from how far each agent is from that rate (the usual ratio
// estimator). With no baseline agents the baseline counts as exact.
func clusterSE(canary, baseline []AgentCount, baselineIsAssumed bool) float64 {
	v := clusterVar(canary)
	if !baselineIsAssumed {
		v += clusterVar(baseline)
	}
	return math.Sqrt(v)
}

func clusterVar(agents []AgentCount) float64 {
	k := len(agents)
	if k < 2 {
		return 0
	}
	var n, x float64
	for _, a := range agents {
		n += float64(a.Samples)
		x += float64(a.Blocked)
	}
	p := x / n
	var ss float64
	for _, a := range agents {
		e := float64(a.Blocked) - p*float64(a.Samples)
		ss += e * e
	}
	return float64(k) / float64(k-1) * ss / (n * n)
}

func quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(q * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// mannWhitney returns the two-sided p-value of the Mann-Whitney U test that two samples come from the same
// distribution, using the normal approximation with a correction for ties. It also returns which sample tends to be larger:
// a positive effect means x tends to be larger than y.
func mannWhitney(x, y []float64) (p float64, effect float64) {
	n1, n2 := len(x), len(y)
	if n1 == 0 || n2 == 0 {
		return 1, 0
	}
	type obs struct {
		v     float64
		group int
	}
	all := make([]obs, 0, n1+n2)
	for _, v := range x {
		all = append(all, obs{v, 0})
	}
	for _, v := range y {
		all = append(all, obs{v, 1})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].v < all[j].v })

	var rankSumX, tieTerm float64
	for i := 0; i < len(all); {
		j := i
		for j < len(all) && all[j].v == all[i].v {
			j++
		}
		avg := float64(i+j+1) / 2 // average of ranks i+1 .. j
		t := float64(j - i)
		tieTerm += t*t*t - t
		for k := i; k < j; k++ {
			if all[k].group == 0 {
				rankSumX += avg
			}
		}
		i = j
	}
	f1, f2 := float64(n1), float64(n2)
	u := rankSumX - f1*(f1+1)/2
	mean := f1 * f2 / 2
	n := f1 + f2
	variance := f1 * f2 / 12 * ((n + 1) - tieTerm/(n*(n-1)))
	if variance <= 0 {
		return 1, 0
	}
	z := (u - mean) / math.Sqrt(variance)
	return math.Min(1, 2*normalSurvival(math.Abs(z))), (u - mean) / (f1 * f2) // effect in -0.5 .. 0.5
}

// bootstrapQuantileDiff estimates the difference q(x) - q(y) of a quantile between two samples, with a percentile
// bootstrap interval at the given alpha. The random generator is seeded, so the same input always gives the same answer.
// The interval cannot go outside the observed range of resamples. At very small alpha with 1000 resamples it is just that
// range, which is narrower than the stated confidence level. That is why a latency gate also needs Mann-Whitney to agree
// before it can fail, and why it needs at least 100 latencies in each group before it can pass.
func bootstrapQuantileDiff(x, y []float64, q, alpha float64, resamples int, seed uint64) (est, lo, hi float64) {
	sx := append([]float64(nil), x...)
	sy := append([]float64(nil), y...)
	sort.Float64s(sx)
	sort.Float64s(sy)
	est = quantile(sx, q) - quantile(sy, q)
	if len(x) == 0 || len(y) == 0 {
		return est, est, est
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	diffs := make([]float64, resamples)
	bx := make([]float64, len(x))
	by := make([]float64, len(y))
	for i := range diffs {
		for j := range bx {
			bx[j] = x[rng.IntN(len(x))]
		}
		for j := range by {
			by[j] = y[rng.IntN(len(y))]
		}
		sort.Float64s(bx)
		sort.Float64s(by)
		diffs[i] = quantile(bx, q) - quantile(by, q)
	}
	sort.Float64s(diffs)
	loIdx := int(math.Floor(alpha / 2 * float64(resamples)))
	hiIdx := int(math.Ceil((1-alpha/2)*float64(resamples))) - 1
	loIdx = max(0, min(loIdx, resamples-1))
	hiIdx = max(0, min(hiIdx, resamples-1))
	return est, diffs[loIdx], diffs[hiIdx]
}
