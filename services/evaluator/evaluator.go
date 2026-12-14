// Package evaluator decides what happens to one tool call, using a signed bundle held in memory.
// The gateway and the SDKs use this same code, so they give the same answer (SPEC section 8).
//
// Rules for combining results:
//   - Checks run cheapest first: Cedar permissions, budgets, content rules, then the classifier.
//   - The strongest enforced result wins: deny, then escalate, then redact, then allow.
//   - Every redaction from every content rule is applied.
//   - Shadow results are recorded and never change the outcome.
//   - A tool that no permission rule mentions is not blocked by permissions. A tool that a permission
//     rule does mention is denied unless some permit matches.
//   - A check that cannot run follows its rule's failureMode: closed denies, open allows with a warning.
package evaluator

import (
	"sort"
	"strings"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
)

// Outcomes, from weakest to strongest.
const (
	Allow    = "allow"
	Redact   = "redact"
	Escalate = "escalate"
	Deny     = "deny"
)

// Reason codes (SPEC section 5). The list is fixed.
const (
	ReasonPermissionDenied   = "PERMISSION_DENIED"
	ReasonBudgetExceeded     = "BUDGET_EXCEEDED"
	ReasonPIIRedacted        = "PII_REDACTED"
	ReasonPIIBlocked         = "PII_BLOCKED"
	ReasonInjectionSuspected = "INJECTION_SUSPECTED"
	ReasonFailClosed         = "CHECK_UNAVAILABLE_FAIL_CLOSED"
	ReasonFailOpen           = "CHECK_UNAVAILABLE_FAIL_OPEN"
	ReasonKillSwitch         = "KILL_SWITCH"
)

// Call is one tool call, or one tool result, to check.
type Call struct {
	AgentID    string
	Groups     []string // agent groups, from the agent's identity token
	Tool       string
	ToolGroups []string // groups the tool belongs to, such as "destructive"
	Phase      string   // "request" (arguments) or "response" (tool result)
	Args       map[string]any
	Result     string // the tool's answer, for the response phase
	Cost       float64
	Context    map[string]any // extra facts for Cedar, such as approved_by_human
}

// Decision is one check, kept as evidence whether or not it was enforced.
type Decision struct {
	Rule       string `json:"rule"`
	Version    int    `json:"version"`
	Mode       string `json:"mode"` // "enforce" or "shadow"
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	Redactions int    `json:"redactions,omitempty"`
	LatencyUS  int64  `json:"latencyUs"`
}

// Result is the final answer for a call.
type Result struct {
	Outcome   string
	Reason    string
	Args      map[string]any // arguments after redaction
	Result    string         // tool result after redaction
	Decisions []Decision
}

// Classifier scores text for prompt injection with the named model (the rule's spec.model, for example
// "tollgate-injection@v2"). Nil means no classifier is available, and the rule follows its failure mode.
type Classifier interface {
	Score(model, text string) (float64, error)
}

// Evaluator holds the state a check needs between calls: budgets and compiled Cedar rules.
type Evaluator struct {
	Budgets    *Budgets
	Classifier Classifier
	now        func() time.Time
	cedar      cedarCache
}

// New makes an evaluator. clock may be nil.
func New(clock func() time.Time) *Evaluator {
	if clock == nil {
		clock = time.Now
	}
	return &Evaluator{Budgets: NewBudgets(clock), now: clock}
}

var typeRank = map[string]int{
	compiler.TypeToolPermission: 0,
	compiler.TypeBudget:         1,
	compiler.TypeContentRule:    2,
	compiler.TypeClassifierRule: 3,
}

type job struct {
	rule string
	ref  *compiler.VersionRef
	mode string
}

func strength(o string) int {
	switch o {
	case Deny:
		return 3
	case Escalate:
		return 2
	case Redact:
		return 1
	}
	return 0
}

// applies says whether a rule looks at this call.
func applies(s compiler.Spec, c Call) bool {
	if s.Type == compiler.TypeFlag {
		return false
	}
	phase := s.AppliesTo.Phase
	if phase == "" {
		phase = "request"
	}
	if phase != c.Phase {
		return false
	}
	for _, pat := range s.AppliesTo.Tools {
		if matchTool(pat, c.Tool) {
			return true
		}
	}
	return false
}

// matchTool matches a tool name against a pattern in which * stands for any run of characters, including / and .
// (path.Match would not let * cross a /, so a rule for "*" would miss a tool called "fs/delete").
func matchTool(pattern, name string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == name
	}
	if !strings.HasPrefix(name, parts[0]) {
		return false
	}
	name = name[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(name, mid)
		if i < 0 {
			return false
		}
		name = name[i+len(mid):]
	}
	return strings.HasSuffix(name, last)
}

// Evaluate checks a call against a bundle. A nil bundle means nothing is enforced yet: the call is allowed.
func (e *Evaluator) Evaluate(b *compiler.Bundle, c Call) Result {
	res := Result{Outcome: Allow, Args: deepCopyMap(c.Args), Result: c.Result}
	if b == nil {
		return res
	}

	var enforced, shadowed, uncovered []job
	for _, it := range b.Items {
		enf, sh := it.Resolve(c.AgentID)
		if enf != nil && applies(enf.Spec, c) {
			enforced = append(enforced, job{it.Key, enf, "enforce"})
		}
		if sh != nil && applies(sh.Spec, c) {
			shadowed = append(shadowed, job{it.Key, sh, "shadow"})
		} else if sh != nil && enf != nil && applies(enf.Spec, c) {
			uncovered = append(uncovered, job{it.Key, sh, "shadow"}) // the watched version no longer covers this call
		}
	}
	rank := func(js []job) {
		sort.SliceStable(js, func(i, j int) bool { return typeRank[js[i].ref.Spec.Type] < typeRank[js[j].ref.Spec.Type] })
	}
	rank(enforced)
	rank(shadowed)

	// Permission rules that apply to this tool are judged together, so one rule's permit
	// is not undone by another rule that is silent about the agent.
	e.run(&res, enforced, c, true)
	// Shadow checks work on a copy, so they can never change the real outcome or arguments.
	shadowRes := Result{Outcome: Allow, Args: deepCopyMap(res.Args), Result: res.Result}
	var others []job
	for _, j := range shadowed {
		if j.ref.Spec.Type != compiler.TypeToolPermission {
			others = append(others, j)
			continue
		}
		shadowRes.Decisions = append(shadowRes.Decisions, e.watchPermission(j, enforced, c))
	}
	e.run(&shadowRes, others, c, false)
	for _, j := range uncovered {
		shadowRes.Decisions = append(shadowRes.Decisions, e.watchUncovered(j, enforced, c))
	}
	res.Decisions = append(res.Decisions, shadowRes.Decisions...)
	return res
}

// watchPermission answers what the watched version of one permission rule would change: it is judged together with the
// enforced permission rules of the other keys, as it would be once enforced. Judged alone, a call that another rule
// permits would look blocked.
func (e *Evaluator) watchPermission(watched job, enforced []job, c Call) Decision {
	set := []job{watched}
	for _, j := range enforced {
		if j.ref.Spec.Type == compiler.TypeToolPermission && j.rule != watched.rule {
			set = append(set, j)
		}
	}
	sort.SliceStable(set, func(i, k int) bool { return set[i].rule < set[k].rule })
	d := e.checkPermissions(set, c)
	d.Rule, d.Version, d.Mode = watched.rule, watched.ref.Version, watched.mode
	return d
}

// watchUncovered answers for a watched version that does not apply to a call the enforced version checks. That rule
// would no longer block it. For a permission rule, the other permission rules of the tool would then decide alone, and
// with none left the call is not checked for permission at all.
func (e *Evaluator) watchUncovered(watched job, enforced []job, c Call) Decision {
	d := Decision{Rule: watched.rule, Version: watched.ref.Version, Mode: watched.mode, Outcome: Allow}
	var rest []job
	wasPermission := false
	for _, j := range enforced {
		switch {
		case j.rule == watched.rule:
			wasPermission = j.ref.Spec.Type == compiler.TypeToolPermission
		case j.ref.Spec.Type == compiler.TypeToolPermission:
			rest = append(rest, j)
		}
	}
	if wasPermission && len(rest) > 0 {
		all := e.checkPermissions(rest, c)
		d.Outcome, d.Reason, d.LatencyUS = all.Outcome, all.Reason, all.LatencyUS
	}
	return d
}

// run executes jobs in order. When live is true the results shape the outcome.
func (e *Evaluator) run(res *Result, jobs []job, c Call, live bool) {
	i := 0
	for i < len(jobs) {
		j := jobs[i]
		var d []Decision
		var next int
		switch j.ref.Spec.Type {
		case compiler.TypeToolPermission:
			// Gather every consecutive permission job and judge them as one Cedar policy set.
			end := i
			for end < len(jobs) && jobs[end].ref.Spec.Type == compiler.TypeToolPermission {
				end++
			}
			// One answer for the set, recorded once for each rule in it, so each rule's versions can be compared.
			all := e.checkPermissions(jobs[i:end], c)
			for _, p := range jobs[i:end] {
				one := all
				one.Rule, one.Version = p.rule, p.ref.Version
				d = append(d, one)
			}
			next = end
		default:
			d = []Decision{e.checkOne(j, c, res)}
			next = i + 1
		}
		i = next
		denied := false
		for _, dec := range d {
			res.Decisions = append(res.Decisions, dec)
			if !live || dec.Mode != "enforce" {
				continue
			}
			if strength(dec.Outcome) > strength(res.Outcome) {
				res.Outcome, res.Reason = dec.Outcome, dec.Reason
			} else if dec.Outcome == Redact && res.Outcome == Redact && res.Reason == "" {
				res.Reason = dec.Reason
			}
			denied = denied || dec.Outcome == Deny
		}
		if denied {
			return // nothing after a denial can make it weaker
		}
	}
}

// checkOne runs a budget, content or classifier rule. It may rewrite res.Args or res.Result.
func (e *Evaluator) checkOne(j job, c Call, res *Result) Decision {
	start := time.Now()
	d := Decision{Rule: j.rule, Version: j.ref.Version, Mode: j.mode, Outcome: Allow}
	spec := j.ref.Spec
	failure := func(err error) {
		_ = err
		if spec.FailureMode == compiler.FailClosed {
			d.Outcome, d.Reason = Deny, ReasonFailClosed
		} else {
			d.Outcome, d.Reason = Allow, ReasonFailOpen
		}
	}

	switch spec.Type {
	case compiler.TypeBudget:
		if spec.Budget != nil && !e.Budgets.Allow(j.rule+"@"+j.mode, c.AgentID, *spec.Budget, c.Cost) {
			d.Outcome, d.Reason = Deny, ReasonBudgetExceeded
		}
	case compiler.TypeContentRule:
		out, err := e.contentRule(spec, res, j.mode == "enforce")
		if err != nil {
			failure(err)
			break
		}
		d.Outcome, d.Reason, d.Redactions = out.outcome, out.reason, out.redactions
	case compiler.TypeClassifierRule:
		out, err := e.classifierRule(spec, c, res)
		if err != nil {
			failure(err)
			break
		}
		d.Outcome, d.Reason = out.outcome, out.reason
	}
	d.LatencyUS = time.Since(start).Microseconds()
	return d
}
