package evaluator

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEveryNumberIsADecimalSoRulesCompareOneWay(t *testing.T) {
	e := New(nil)
	b := bundle(enforce("refunds", perm(refundCedar, "crm.refund", "closed")))
	for _, amount := range []any{float64(49), json.Number("49"), json.Number("49.99"), 49.99, json.Number("5000"), json.Number("5000.00"), 12} {
		if r := e.Evaluate(b, call("crm.refund", map[string]any{"amount": amount})); r.Outcome != Allow {
			t.Errorf("%v (%T) is within the limit and must be allowed: %+v", amount, amount, r)
		}
	}
	for _, amount := range []any{json.Number("5000.01"), 5000.01, json.Number("1e4"), float64(9000)} {
		if r := e.Evaluate(b, call("crm.refund", map[string]any{"amount": amount})); r.Outcome != Deny || r.Reason != ReasonPermissionDenied {
			t.Errorf("%v (%T) is over the limit and must be denied: %+v", amount, amount, r)
		}
	}
	// Five decimal places have no Cedar form: the check cannot run, and failureMode decides.
	if r := e.Evaluate(b, call("crm.refund", map[string]any{"amount": json.Number("1.00001")})); r.Reason != ReasonFailClosed {
		t.Errorf("too many decimal places must fail closed: %+v", r)
	}
}

func TestAForbidThatCannotBeEvaluatedIsNotSkipped(t *testing.T) {
	e := New(nil)
	text := `
permit (principal, action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"crm.refund");
forbid (principal, action == Tollgate::Action::"call_tool", resource == Tollgate::Tool::"crm.refund")
  when { context.args.amount.greaterThan(decimal("5000.00")) };`
	b := bundle(enforce("refunds", perm(text, "crm.refund", "closed")))
	// Cedar skips a rule that errors. Without the fix each of these would have been allowed by the permit.
	for name, args := range map[string]map[string]any{
		"amount as a string": {"amount": "9000"},
		"amount missing":     {},
		"amount null":        {"amount": nil},
		"amount a list":      {"amount": []any{json.Number("9000")}},
	} {
		if r := e.Evaluate(b, call("crm.refund", args)); r.Outcome != Deny || r.Reason != ReasonFailClosed {
			t.Errorf("%s: must fail closed, got %+v", name, r)
		}
	}
	if r := e.Evaluate(b, call("crm.refund", map[string]any{"amount": json.Number("100")})); r.Outcome != Allow {
		t.Errorf("a normal refund must still pass: %+v", r)
	}
	open := bundle(enforce("refunds", perm(text, "crm.refund", "open")))
	if r := e.Evaluate(open, call("crm.refund", map[string]any{"amount": "9000"})); r.Outcome != Allow || r.Decisions[0].Reason != ReasonFailOpen {
		t.Errorf("failureMode open allows with a warning: %+v", r)
	}
}

func TestToolPatternsUseStarAsAnyCharacters(t *testing.T) {
	for _, c := range []struct {
		pat, tool string
		want      bool
	}{
		{"*", "fs/delete", true}, {"*", "email.send", true}, {"email.*", "email.send", true}, {"email.*", "emails.send", false},
		{"fs/*", "fs/a/b", true}, {"crm.refund", "crm.refund", true}, {"crm.refund", "crm.refunds", false}, {"*.send", "email.send", true},
		{"a*c*e", "abcde", true}, {"a*c*e", "abde", false}, {"", "", true}, {"x*", "", false},
	} {
		if got := matchTool(c.pat, c.tool); got != c.want {
			t.Errorf("matchTool(%q, %q) = %v, want %v", c.pat, c.tool, got, c.want)
		}
	}
}

func redactionOf(t *testing.T, det, input string) string {
	t.Helper()
	e := New(nil)
	r := e.Evaluate(bundle(enforce("p", content("redact", "t", "request", det))), call("t", map[string]any{"x": input}))
	return r.Args["x"].(string)
}

func TestDetectorsCannotBeFooledByLookAlikeCharacters(t *testing.T) {
	good := validAadhaar()
	toBlock := func(s string, base rune) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r - '0' + base
			}
			return r
		}, s)
	}
	cases := []struct{ name, det, in, want string }{
		{"full-width card digits", "card_number", "card " + toBlock("4111111111111111", 0xFF10) + " ok", "card [REDACTED:card_number] ok"},
		{"card with dots", "card_number", "4111.1111.1111.1111", "[REDACTED:card_number]"},
		{"zero-width space inside a card", "card_number", "4111​1111 1111​1111", "[REDACTED:card_number]"},
		{"digits stuck in front of a card", "card_number", "ref 123456 4111 1111 1111 1111", "ref 123456 [REDACTED:card_number]"},
		{"digits stuck behind a card", "card_number", "4111 1111 1111 1111 998877", "[REDACTED:card_number] 998877"},
		{"Arabic-Indic aadhaar", "aadhaar", "id " + toBlock(good, 0x660), "id [REDACTED:aadhaar]"},
		{"zero-width in an address", "email_address", "bob​@exa​mple.com", "[REDACTED:email_address]"},
		{"address with a non-ASCII name", "email_address", "write to josé.müller@example.de now", "write to [REDACTED:email_address] now"},
		{"combining mark in an address", "email_address", "bób@example.com", "[REDACTED:email_address]"},
		{"two cards", "card_number", "4111111111111111 and 5500005555555559", "[REDACTED:card_number] and [REDACTED:card_number]"},
		{"a number that is not a card", "card_number", "order 1234567890123 total", "order 1234567890123 total"},
	}
	for _, c := range cases {
		if got := redactionOf(t, c.det, c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRedactionReachesMapKeysAndNumbers(t *testing.T) {
	e := New(nil)
	b := bundle(enforce("p", content("redact", "t", "request", "email_address", "card_number")))
	r := e.Evaluate(b, call("t", map[string]any{
		"bob@example.com": "x",
		"card":            json.Number("4111111111111111"),
		"float":           4111111111111111.0,
		"harmless":        json.Number("42"),
		"list":            []any{json.Number("5500005555555559")},
	}))
	if _, leaked := r.Args["bob@example.com"]; leaked {
		t.Fatalf("a map key must be redacted too: %+v", r.Args)
	}
	if r.Args["[REDACTED:email_address]"] != "x" {
		t.Fatalf("the value under a redacted key is kept: %+v", r.Args)
	}
	for _, k := range []string{"card", "float"} {
		if r.Args[k] != "[REDACTED:card_number]" {
			t.Errorf("%s: a card number sent as a JSON number must be redacted, got %#v", k, r.Args[k])
		}
	}
	if r.Args["harmless"] != json.Number("42") {
		t.Errorf("a number that is not sensitive stays a number: %#v", r.Args["harmless"])
	}
	if r.Args["list"].([]any)[0] != "[REDACTED:card_number]" {
		t.Errorf("a card number in a list: %#v", r.Args["list"])
	}
}

func TestNormaliseMapsMatchesBackToTheOriginal(t *testing.T) {
	orig := "a​١٢b"
	n := normalise(orig)
	if n.text != "a12b" {
		t.Fatalf("got %q", n.text)
	}
	sp := n.original(span{1, 3}) // the two digits
	if orig[sp.from:sp.to] != "١٢" {
		t.Fatalf("the digits must map back to their original bytes, got %q", orig[sp.from:sp.to])
	}
}

func TestCustomPatternsAreCompiledOnce(t *testing.T) {
	a, _ := compilePattern(`ORD-\d{8}`)
	b, _ := compilePattern(`ORD-\d{8}`)
	if a != b {
		t.Fatal("the same pattern must be compiled once")
	}
	if _, err := compilePattern(`(`); err == nil {
		t.Fatal("a bad pattern is an error")
	}
}
