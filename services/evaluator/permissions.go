package evaluator

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cedar-policy/cedar-go"
	"github.com/cedar-policy/cedar-go/types"
)

type cedarCache struct{ m sync.Map } // merged rule text -> *cedar.PolicySet

func (cc *cedarCache) get(key, text string) (*cedar.PolicySet, error) {
	if v, ok := cc.m.Load(key); ok {
		return v.(*cedar.PolicySet), nil
	}
	ps, err := cedar.NewPolicySetFromBytes("rules.cedar", []byte(text))
	if err != nil {
		return nil, err
	}
	cc.m.Store(key, ps)
	return ps, nil
}

// checkPermissions judges all permission rules that apply to this tool as one Cedar policy set:
// the call is allowed if some permit matches and no forbid does (Cedar's default is deny).
func (e *Evaluator) checkPermissions(jobs []job, c Call) Decision {
	start := time.Now()
	d := Decision{Rule: joinKeys(jobs), Version: jobs[0].ref.Version, Mode: jobs[0].mode, Outcome: Allow}
	closed := false
	var texts, ids []string
	for _, j := range jobs {
		texts = append(texts, j.ref.Spec.Cedar)
		ids = append(ids, fmt.Sprintf("%s@%d", j.rule, j.ref.Version))
		if j.ref.Spec.FailureMode == "closed" {
			closed = true
		}
	}
	fail := func() Decision {
		if closed {
			d.Outcome, d.Reason = Deny, ReasonFailClosed
		} else {
			d.Outcome, d.Reason = Allow, ReasonFailOpen
		}
		d.LatencyUS = time.Since(start).Microseconds()
		return d
	}

	ps, err := e.cedar.get(strings.Join(ids, ","), strings.Join(texts, "\n"))
	if err != nil {
		return fail()
	}
	req, entities, err := cedarRequest(c)
	if err != nil {
		return fail()
	}
	decision, diag := ps.IsAuthorized(entities, req)
	if len(diag.Errors) > 0 && decision != cedar.Allow {
		// A rule that errors while evaluating is a check that could not run.
		return fail()
	}
	if decision != cedar.Allow {
		d.Outcome, d.Reason = Deny, ReasonPermissionDenied
	}
	d.LatencyUS = time.Since(start).Microseconds()
	return d
}

// cedarRequest builds the request and the entities for one call:
// principal Tollgate::Agent::"<id>", action Tollgate::Action::"call_tool", resource Tollgate::Tool::"<tool>".
func cedarRequest(c Call) (cedar.Request, cedar.EntityMap, error) {
	agent := cedar.NewEntityUID("Tollgate::Agent", cedar.String(c.AgentID))
	tool := cedar.NewEntityUID("Tollgate::Tool", cedar.String(c.Tool))

	var groups, toolGroups []cedar.EntityUID
	for _, g := range c.Groups {
		groups = append(groups, cedar.NewEntityUID("Tollgate::AgentGroup", cedar.String(g)))
	}
	for _, g := range c.ToolGroups {
		toolGroups = append(toolGroups, cedar.NewEntityUID("Tollgate::ToolGroup", cedar.String(g)))
	}
	entities := cedar.EntityMap{
		agent: cedar.Entity{UID: agent, Parents: cedar.NewEntityUIDSet(groups...), Attributes: cedar.NewRecord(nil)},
		tool:  cedar.Entity{UID: tool, Parents: cedar.NewEntityUIDSet(toolGroups...), Attributes: cedar.NewRecord(nil)},
	}

	args, err := toCedarMap(c.Args)
	if err != nil {
		return cedar.Request{}, nil, err
	}
	ctx := cedar.RecordMap{"args": cedar.NewRecord(args), "approved_by_human": cedar.Boolean(false)}
	extra, err := toCedarMap(c.Context)
	if err != nil {
		return cedar.Request{}, nil, err
	}
	for k, v := range extra {
		ctx[k] = v
	}
	return cedar.Request{
		Principal: agent,
		Action:    cedar.NewEntityUID("Tollgate::Action", "call_tool"),
		Resource:  tool,
		Context:   cedar.NewRecord(ctx),
	}, entities, nil
}

func toCedarMap(m map[string]any) (cedar.RecordMap, error) {
	out := cedar.RecordMap{}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, ok, err := toCedar(m[k])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		if ok {
			out[cedar.String(k)] = v
		}
	}
	return out, nil
}

// toCedar converts decoded JSON to a Cedar value. Whole numbers become Long, other numbers Decimal.
// JSON null has no Cedar form, so it is left out (ok is false).
func toCedar(v any) (types.Value, bool, error) {
	switch x := v.(type) {
	case nil:
		return nil, false, nil
	case string:
		return cedar.String(x), true, nil
	case bool:
		return cedar.Boolean(x), true, nil
	case int:
		return cedar.Long(x), true, nil
	case int64:
		return cedar.Long(x), true, nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return cedar.Long(i), true, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, false, err
		}
		return floatToCedar(f)
	case float64:
		return floatToCedar(x)
	case []any:
		var vals []cedar.Value
		for _, el := range x {
			cv, ok, err := toCedar(el)
			if err != nil {
				return nil, false, err
			}
			if ok {
				vals = append(vals, cv)
			}
		}
		return cedar.NewSet(vals...), true, nil
	case map[string]any:
		rm, err := toCedarMap(x)
		if err != nil {
			return nil, false, err
		}
		return cedar.NewRecord(rm), true, nil
	}
	return nil, false, fmt.Errorf("cannot use a %T in a permission check", v)
}

func floatToCedar(f float64) (types.Value, bool, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, false, fmt.Errorf("not a real number")
	}
	if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return cedar.Long(int64(f)), true, nil
	}
	d, err := cedar.NewDecimalFromFloat(f)
	if err != nil {
		return nil, false, err
	}
	return d, true, nil
}
