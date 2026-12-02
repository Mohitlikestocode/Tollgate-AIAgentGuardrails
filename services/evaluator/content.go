package evaluator

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tollgate/tollgate/services/compiler"
)

type outcome struct {
	outcome    string
	reason     string
	redactions int
}

// detector finds sensitive text. valid, if set, rejects look-alikes such as a number that fails a checksum.
type detector struct {
	name  string
	re    *regexp.Regexp
	valid func(match string) bool
}

var detectors = map[string]detector{
	"email_address": {name: "email_address", re: regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`)},
	// Indian mobile numbers: optional +91 or 0, then ten digits starting 6 to 9.
	"phone_in": {name: "phone_in", re: regexp.MustCompile(`(?:\+91[\- ]?|\b0)?\b[6-9]\d{4}[\- ]?\d{5}\b`)},
	// Aadhaar: twelve digits, first digit 2 to 9, last digit is a Verhoeff check digit.
	"aadhaar": {name: "aadhaar", re: regexp.MustCompile(`\b[2-9]\d{3}[ \-]?\d{4}[ \-]?\d{4}\b`), valid: func(m string) bool { return verhoeff(digitsOf(m)) }},
	// Card numbers: 13 to 19 digits with optional spaces or dashes, passing the Luhn check.
	"card_number": {name: "card_number", re: regexp.MustCompile(`\b(?:\d[ \-]?){12,18}\d\b`), valid: func(m string) bool { return luhn(digitsOf(m)) }},
	"ssn":         {name: "ssn", re: regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)},
	"api_key":     {name: "api_key", re: regexp.MustCompile(`\b(?:tg_live_|sk-|AKIA)[A-Za-z0-9_\-]{16,}\b`)},
	"ip_address":  {name: "ip_address", re: regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`)},
}

func digitsOf(s string) []int {
	var d []int
	for _, r := range s {
		if r >= '0' && r <= '9' {
			d = append(d, int(r-'0'))
		}
	}
	return d
}

func luhn(d []int) bool {
	if len(d) < 13 || len(d) > 19 {
		return false
	}
	sum, alt := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := d[i]
		if alt {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

var (
	verhoeffD = [10][10]int{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, {1, 2, 3, 4, 0, 6, 7, 8, 9, 5}, {2, 3, 4, 0, 1, 7, 8, 9, 5, 6},
		{3, 4, 0, 1, 2, 8, 9, 5, 6, 7}, {4, 0, 1, 2, 3, 9, 5, 6, 7, 8}, {5, 9, 8, 7, 6, 0, 4, 3, 2, 1},
		{6, 5, 9, 8, 7, 1, 0, 4, 3, 2}, {7, 6, 5, 9, 8, 2, 1, 0, 4, 3}, {8, 7, 6, 5, 9, 3, 2, 1, 0, 4},
		{9, 8, 7, 6, 5, 4, 3, 2, 1, 0},
	}
	verhoeffP = [8][10]int{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}, {1, 5, 7, 6, 2, 8, 3, 0, 9, 4}, {5, 8, 0, 3, 7, 9, 6, 1, 4, 2},
		{8, 9, 1, 6, 0, 4, 3, 5, 2, 7}, {9, 4, 5, 3, 1, 2, 6, 8, 7, 0}, {4, 2, 8, 6, 5, 7, 3, 9, 0, 1},
		{2, 7, 9, 3, 8, 0, 6, 4, 1, 5}, {7, 0, 4, 6, 9, 1, 3, 2, 5, 8},
	}
)

func verhoeff(d []int) bool {
	if len(d) != 12 {
		return false
	}
	c := 0
	for i := 0; i < len(d); i++ {
		c = verhoeffD[c][verhoeffP[i%8][d[len(d)-1-i]]]
	}
	return c == 0
}

// scan returns the matches of one detector that pass its own validity check.
func (d detector) scan(text string) [][]int {
	var out [][]int
	for _, loc := range d.re.FindAllStringIndex(text, -1) {
		if d.valid == nil || d.valid(text[loc[0]:loc[1]]) {
			out = append(out, loc)
		}
	}
	return out
}

// contentRule looks for sensitive text in the arguments (request) or the result (response).
// With enforce false it only counts, and never rewrites anything.
func (e *Evaluator) contentRule(spec compiler.Spec, res *Result, enforce bool) (outcome, error) {
	var dets []detector
	for _, name := range spec.Detectors {
		d, ok := detectors[name]
		if !ok {
			return outcome{}, fmt.Errorf("unknown detector %q", name)
		}
		dets = append(dets, d)
	}
	for _, p := range spec.Patterns {
		re, err := regexp.Compile(p.Regex)
		if err != nil {
			return outcome{}, err
		}
		dets = append(dets, detector{name: p.Name, re: re})
	}

	found := 0
	redact := func(s string) string {
		for _, d := range dets {
			locs := d.scan(s)
			if len(locs) == 0 {
				continue
			}
			found += len(locs)
			if spec.Action != "redact" {
				continue
			}
			var b strings.Builder
			last := 0
			for _, loc := range locs {
				b.WriteString(s[last:loc[0]])
				b.WriteString("[REDACTED:" + d.name + "]")
				last = loc[1]
			}
			b.WriteString(s[last:])
			s = b.String()
		}
		return s
	}

	if res.Args != nil {
		res.Args = walkStrings(res.Args, redact).(map[string]any)
	}
	if res.Result != "" {
		res.Result = redact(res.Result)
	}
	if found == 0 {
		return outcome{outcome: Allow}, nil
	}
	switch spec.Action {
	case "redact":
		return outcome{outcome: Redact, reason: ReasonPIIRedacted, redactions: found}, nil
	case "escalate":
		return outcome{outcome: Escalate, reason: ReasonPIIBlocked}, nil
	default:
		return outcome{outcome: Deny, reason: ReasonPIIBlocked}, nil
	}
}

// walkStrings applies f to every string value, at any depth, and returns the rewritten copy.
func walkStrings(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, el := range x {
			out[k] = walkStrings(el, f)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = walkStrings(el, f)
		}
		return out
	}
	return v
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	return walkStrings(m, func(s string) string { return s }).(map[string]any)
}

// allStrings joins every string in a value, for rules that score the whole text.
func allStrings(v any) string {
	var parts []string
	walkStrings(v, func(s string) string { parts = append(parts, s); return s })
	return strings.Join(parts, "\n")
}

// classifierRule scores the text for prompt injection. With no classifier the check cannot run.
func (e *Evaluator) classifierRule(spec compiler.Spec, c Call, res *Result) (outcome, error) {
	if e.Classifier == nil {
		return outcome{}, fmt.Errorf("no classifier is available")
	}
	// Look at everything the call carries: arguments (or a structured tool result held in Args) and the result text.
	text := strings.TrimSpace(allStrings(res.Args) + "\n" + res.Result)
	score, err := e.Classifier.Score(text)
	if err != nil {
		return outcome{}, err
	}
	if score >= spec.Threshold {
		return outcome{outcome: Deny, reason: ReasonInjectionSuspected}, nil
	}
	return outcome{outcome: Allow}, nil
}
