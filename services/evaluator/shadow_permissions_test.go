package evaluator

import (
	"testing"

	"github.com/tollgate/tollgate/services/compiler"
)

func permitFor(group string) compiler.Spec {
	return perm(`permit (principal in Tollgate::AgentGroup::"`+group+`", action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"db.query");`, "db.query", "closed")
}

// change is a rule that enforces old and watches next.
func change(key string, old, next compiler.Spec) compiler.Item {
	return compiler.Item{Key: key, Mode: compiler.ModeShadow, Baseline: &compiler.VersionRef{Version: 1, Spec: old}, Candidate: &compiler.VersionRef{Version: 2, Spec: next}}
}

func decisionsBy(r Result, mode string) map[string]Decision {
	m := map[string]Decision{}
	for _, d := range r.Decisions {
		if d.Mode == mode {
			m[d.Rule] = d
		}
	}
	return m
}

// Another rule already permits the call, so a harmless edit of this one must not look as if it would block it.
func TestAWatchedPermissionRuleIsJudgedWithTheOtherRulesOfTheTool(t *testing.T) {
	bun := bundle(enforce("a-ops", permitFor("ops")), change("b-support", permitFor("support-agents"), permitFor("billing")))
	support := New(nil).Evaluate(bun, call("db.query", nil)) // the caller is in support-agents
	if got := decisionsBy(support, "shadow")["b-support"]; got.Outcome != Deny || got.Version != 2 {
		t.Fatalf("this edit does take access away from support: %+v", support.Decisions)
	}

	c := call("db.query", nil)
	c.Groups = []string{"ops"}
	ops := New(nil).Evaluate(bun, c)
	if got := decisionsBy(ops, "shadow")["b-support"]; got.Outcome != Allow {
		t.Fatalf("the other rule permits ops, so the new version changes nothing for them: %+v", ops.Decisions)
	}
}

// Each rule gets its own row under its own name and version, so two versions of one rule can be compared.
func TestEveryPermissionRuleIsLoggedUnderItsOwnName(t *testing.T) {
	bun := bundle(enforce("a-ops", permitFor("ops")), change("b-support", permitFor("support-agents"), permitFor("support-agents")))
	r := New(nil).Evaluate(bun, call("db.query", nil))
	got := decisionsBy(r, "enforce")
	if len(got) != 2 || got["a-ops"].Outcome != Allow || got["b-support"].Outcome != Allow || got["b-support"].Version != 1 {
		t.Fatalf("%+v", r.Decisions)
	}
	c := call("db.query", nil)
	c.Groups = []string{"nobody"}
	r = New(nil).Evaluate(bun, c)
	got = decisionsBy(r, "enforce")
	if r.Outcome != Deny || got["a-ops"].Outcome != Deny || got["b-support"].Outcome != Deny {
		t.Fatalf("a denial is recorded for every rule that took part: %+v", r)
	}
}
