package compiler

import (
	"strings"
	"testing"
)

const goodContentRule = `apiVersion: tollgate/v1
kind: Guardrail
metadata:
  key: pii-outbound-email
  project: support
spec:
  type: content_rule
  appliesTo: { tools: ["email.send"], phase: request }
  detectors: [email_address, phone_in, aadhaar, card_number]
  action: redact
  failureMode: closed
  rollout:
    steps: [shadow, 1, 5, 25, 100]
    minSamplesPerStep: 2000
    minDurationPerStep: 30m
    gates:
      - { metric: block_rate_delta,     max: 0.02 }
      - { metric: p99_latency_ms_delta, max: 2 }
      - { metric: task_success_delta,   min: -0.01 }
`

func TestSpecExampleIsValid(t *testing.T) {
	g, issues := ValidateDoc([]byte(goodContentRule))
	if HasErrors(issues) {
		t.Fatalf("the example policy from the spec must be valid: %+v", issues)
	}
	if g.Metadata.Key != "pii-outbound-email" {
		t.Fatalf("unexpected key %q", g.Metadata.Key)
	}
}

func TestValidateCatchesProblems(t *testing.T) {
	cases := []struct {
		name    string
		replace [2]string
		want    string
	}{
		{"bad version", [2]string{"tollgate/v1", "tollgate/v9"}, "apiVersion"},
		{"bad key", [2]string{"pii-outbound-email", "Bad Key"}, "key must be"},
		{"no failure mode", [2]string{"  failureMode: closed\n", ""}, "failureMode"},
		{"unknown detector", [2]string{"aadhaar", "passport"}, "unknown detector"},
		{"bad action", [2]string{"action: redact", "action: shrug"}, "action must be"},
		{"old action name block", [2]string{"action: redact", "action: block"}, "action must be"},
		{"unknown field", [2]string{"failureMode: closed", "failuremode: closed"}, "wrong shape"},
		{"zero samples", [2]string{"minSamplesPerStep: 2000", "minSamplesPerStep: 0"}, "above 0"},
		{"plus sign step", [2]string{"[shadow, 1, 5, 25, 100]", "[shadow, +5, 100]"}, "must be shadow or a whole percent"},
		{"leading zero step", [2]string{"[shadow, 1, 5, 25, 100]", "[shadow, 05, 100]"}, "must be shadow or a whole percent"},
		{"nan gate", [2]string{"max: 0.02", "max: .nan"}, "real number"},
		{"inf gate", [2]string{"max: 2 }", "max: .inf }"}, "real number"},
		{"empty tool name", [2]string{`tools: ["email.send"]`, `tools: [""]`}, "tool name or pattern"},
		{"alias", [2]string{"detectors: [email_address, phone_in, aadhaar, card_number]", "detectors: &d [email_address]"}, "anchors and aliases"},
		{"steps not ending at 100", [2]string{"25, 100]", "25, 50]"}, "last step must be 100"},
		{"steps shrinking", [2]string{"[shadow, 1, 5, 25, 100]", "[shadow, 5, 1, 100]"}, "steps must grow"},
		{"bad duration", [2]string{"30m", "soon"}, "minDurationPerStep"},
		{"unknown gate", [2]string{"block_rate_delta", "vibes"}, "unknown gate metric"},
		{"gate with both limits", [2]string{"{ metric: block_rate_delta,     max: 0.02 }", "{ metric: block_rate_delta, max: 0.02, min: 0 }"}, "exactly one of max or min"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.Replace(goodContentRule, c.replace[0], c.replace[1], 1)
			if doc == goodContentRule {
				t.Fatal("test setup: replacement did not change the document")
			}
			_, issues := ValidateDoc([]byte(doc))
			for _, i := range issues {
				if i.Severity == SeverityError && strings.Contains(i.Message, c.want) {
					return
				}
			}
			t.Fatalf("want an error containing %q, got %+v", c.want, issues)
		})
	}
}

func TestIssuesPointAtLines(t *testing.T) {
	doc := strings.Replace(goodContentRule, "action: redact", "action: shrug", 1)
	_, issues := ValidateDoc([]byte(doc))
	for _, i := range issues {
		if strings.Contains(i.Message, "action must be") {
			if i.Line != 10 {
				t.Fatalf("want line 10 (the action line), got %d", i.Line)
			}
			return
		}
	}
	t.Fatal("expected an action error")
}

func TestNotYAMLIsOneIssue(t *testing.T) {
	_, issues := ValidateDoc([]byte("a: [unclosed"))
	if len(issues) != 1 || issues[0].Severity != SeverityError {
		t.Fatalf("want exactly one error, got %+v", issues)
	}
}

func TestOversizedDocumentIsRefused(t *testing.T) {
	doc := goodContentRule + "# " + strings.Repeat("x", MaxDocBytes) + "\n"
	_, issues := ValidateDoc([]byte(doc))
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "larger than") {
		t.Fatalf("want one size error, got %+v", issues)
	}
}

func TestRegexSafety(t *testing.T) {
	good := []string{`\b\d{4}\b`, `[a-z]+@[a-z]+\.com`, `(?i)secret[=:]\s*\w+`, `^\d{12}$`}
	for _, r := range good {
		if err := CheckRegex(r); err != nil {
			t.Errorf("%q should be accepted: %v", r, err)
		}
	}
	// Lookahead and backreferences are not RE2. Named groups, \Q..\E and \p{..} work in Go
	// but not the same way in .NET, so they are refused too.
	bad := []string{``, `(?=x)y`, `(a)\1`, `(?P<n>a)`, `(?<n>a)`, `\Qa.b\E`, `\p{L}+`, strings.Repeat("a", maxRegexLen+1)}
	for _, r := range bad {
		if err := CheckRegex(r); err == nil {
			t.Errorf("%q should be refused", r)
		}
	}
}

func TestCedar(t *testing.T) {
	ok := `permit (principal, action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"crm.refund") when { context.args.amount <= 5000 };`
	if err := CheckCedar(ok); err != nil {
		t.Fatalf("spec example should parse: %v", err)
	}
	for _, bad := range []string{`permit (`, ``, `// only a comment`} {
		if err := CheckCedar(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestCedarRefusesAllowAll(t *testing.T) {
	if err := CheckCedar(`permit (principal, action, resource);`); err == nil {
		t.Fatal("an unscoped permit must be refused")
	}
	if err := CheckCedar(`permit (principal, action, resource) when { context.ok };`); err == nil {
		t.Fatal("an unscoped permit with a condition is still too wide")
	}
	// Narrowing either the action or the tool is enough.
	for _, ok := range []string{
		`permit (principal, action == Tollgate::Action::"call_tool", resource);`,
		`permit (principal, action, resource == Tollgate::Tool::"crm.refund");`,
		`forbid (principal, action, resource);`,
	} {
		if err := CheckCedar(ok); err != nil {
			t.Errorf("%q should be accepted: %v", ok, err)
		}
	}
}

func TestToolPermissionPolicy(t *testing.T) {
	doc := `apiVersion: tollgate/v1
kind: Guardrail
metadata: { key: refund-limit, project: support }
spec:
  type: tool_permission
  appliesTo: { tools: ["crm.refund"], phase: request }
  cedar: |
    permit (principal, action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"crm.refund") when { context.args.amount <= 5000 };
  failureMode: closed
  rollout: { steps: ["1", "100"], minSamplesPerStep: 500, gates: [ { metric: block_rate_delta, max: 0.05 } ] }
`
	_, issues := ValidateDoc([]byte(doc))
	if HasErrors(issues) {
		t.Fatalf("unexpected errors: %+v", issues)
	}
}
