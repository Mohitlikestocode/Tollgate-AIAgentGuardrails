package evaluator

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/tollgate/tollgate/services/compiler"
)

type outcome struct {
	outcome    string
	reason     string
	redactions int
}

// span is a range of bytes in the original text.
type span struct{ from, to int }

// detector finds sensitive text in already normalised text and returns spans in that text.
type detector struct {
	name string
	find func(norm string) []span
}

func fromRegex(re *regexp.Regexp, valid func(match string) bool) func(string) []span {
	return func(text string) []span {
		var out []span
		for _, loc := range re.FindAllStringIndex(text, -1) {
			if valid == nil || valid(text[loc[0]:loc[1]]) {
				out = append(out, span{loc[0], loc[1]})
			}
		}
		return out
	}
}

var detectors = map[string]detector{
	// Letters and digits from any script are allowed in the local part, so a non-ASCII address is found whole.
	"email_address": {"email_address", fromRegex(regexp.MustCompile(`[\p{L}\p{N}._%+\-]+@[\p{L}\p{N}\-]+(?:\.[\p{L}\p{N}\-]+)*\.\p{L}{2,}`), nil)},
	// Indian mobile numbers: optional +91 or 0, then ten digits starting 6 to 9.
	"phone_in": {"phone_in", fromRegex(regexp.MustCompile(`(?:\+91[\- ]?|\b0)?\b[6-9]\d{4}[\- ]?\d{5}\b`), nil)},
	// Aadhaar: twelve digits, first digit 2 to 9, last digit is a Verhoeff check digit.
	"aadhaar":     {"aadhaar", fromRegex(regexp.MustCompile(`\b[2-9]\d{3}[ \-]?\d{4}[ \-]?\d{4}\b`), func(m string) bool { return verhoeff(digitsOf(m)) })},
	"ssn":         {"ssn", fromRegex(regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`), nil)},
	"api_key":     {"api_key", fromRegex(regexp.MustCompile(`\b(?:tg_live_|sk-|AKIA)[A-Za-z0-9_\-]{16,}\b`), nil)},
	"ip_address":  {"ip_address", fromRegex(regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`), nil)},
	"card_number": {"card_number", findCards},
}

var cardRun = regexp.MustCompile(`\d(?:[ \-.]?\d){12,}`)

// findCards looks at runs of digits with spaces, dashes or dots between them.
//
// A run written in groups ("4111 1111 1111 1111") is tested as whole groups: every stretch of groups that holds 13 to 19
// digits goes through the Luhn check, so a card with other digits written next to it is still found. Testing every
// possible window of digits instead would pass the Luhn check by chance far too often and flag harmless numbers.
// A long run with no separators at all (20 or more digits) is the one case where free windows are tried, because
// there is no other way to tell where a card might start.
func findCards(text string) []span {
	var found []span
	taken := func(s span) bool {
		for _, f := range found {
			if s.from < f.to && f.from < s.to {
				return true
			}
		}
		return false
	}
	for _, loc := range cardRun.FindAllStringIndex(text, -1) {
		run := text[loc[0]:loc[1]]
		// Split into groups of digits, remembering where each digit is.
		type group struct{ pos, digits []int }
		var groups []group
		inGroup := false
		for i, r := range run {
			if r >= '0' && r <= '9' {
				if !inGroup {
					groups = append(groups, group{})
					inGroup = true
				}
				g := &groups[len(groups)-1]
				g.pos = append(g.pos, loc[0]+i)
				g.digits = append(g.digits, int(r-'0'))
			} else {
				inGroup = false
			}
		}
		try := func(pos, digits []int) {
			for l := 19; l >= 13; l-- {
				for st := 0; st+l <= len(digits); st++ {
					sp := span{pos[st], pos[st+l-1] + 1}
					if !taken(sp) && luhn(digits[st:st+l]) {
						found = append(found, sp)
					}
				}
			}
		}
		if len(groups) == 1 {
			if len(groups[0].digits) <= 19 {
				if luhn(groups[0].digits) {
					found = append(found, span{groups[0].pos[0], groups[0].pos[len(groups[0].pos)-1] + 1})
				}
			} else {
				try(groups[0].pos, groups[0].digits)
			}
			continue
		}
		// Whole groups only. Longest stretches first, so a card is not split.
		type cand struct{ from, to, n int }
		var cands []cand
		for i := range groups {
			n := 0
			for j := i; j < len(groups); j++ {
				n += len(groups[j].digits)
				if n > 19 {
					break
				}
				if n >= 13 {
					cands = append(cands, cand{i, j, n})
				}
			}
		}
		sort.SliceStable(cands, func(x, y int) bool { return cands[x].n > cands[y].n })
		for _, c := range cands {
			var digits []int
			for k := c.from; k <= c.to; k++ {
				digits = append(digits, groups[k].digits...)
			}
			sp := span{groups[c.from].pos[0], groups[c.to].pos[len(groups[c.to].pos)-1] + 1}
			if !taken(sp) && luhn(digits) {
				found = append(found, sp)
			}
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].from < found[j].from })
	return found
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

// normalised is text prepared for scanning, with a way back to the original.
//
// Scanners are easily fooled by text that looks the same to a person: digits from other scripts, zero-width
// characters, accents glued on as separate marks. So before scanning, other-script digits become 0 to 9 and
// invisible or combining characters are dropped. A match found in the cleaned text is mapped back to the
// bytes of the original, so the right part is redacted.
type normalised struct {
	text       string
	from, to   []int // for each byte of text, the span of the original it came from
	origLength int
}

func normalise(s string) normalised {
	var b strings.Builder
	n := normalised{origLength: len(s)}
	for i, r := range s {
		size := utf8.RuneLen(r)
		if r == utf8.RuneError {
			size = 1
		}
		if unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me) {
			continue
		}
		out := r
		if unicode.Is(unicode.Nd, r) && !(r >= '0' && r <= '9') {
			out = '0' + rune(digitValue(r))
		}
		var buf [4]byte
		w := utf8.EncodeRune(buf[:], out)
		b.Write(buf[:w])
		for k := 0; k < w; k++ {
			n.from = append(n.from, i)
			n.to = append(n.to, i+size)
		}
	}
	n.text = b.String()
	return n
}

// digitValue is the value of a decimal digit from any script. Digits come in unbroken blocks of ten, so the
// value is the position inside the block.
func digitValue(r rune) int {
	start := r
	for unicode.Is(unicode.Nd, start-1) {
		start--
	}
	return int(r-start) % 10
}

// original maps a span of the normalised text back to the original.
func (n normalised) original(s span) span { return span{n.from[s.from], n.to[s.to-1]} }

var (
	patternCacheMu sync.Mutex
	patternCache   = map[string]*regexp.Regexp{}
)

// compilePattern compiles a custom pattern once. Compiling on every call would cost more than the check.
func compilePattern(expr string) (*regexp.Regexp, error) {
	patternCacheMu.Lock()
	defer patternCacheMu.Unlock()
	if re, ok := patternCache[expr]; ok {
		return re, nil
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	if len(patternCache) > 1000 {
		patternCache = map[string]*regexp.Regexp{}
	}
	patternCache[expr] = re
	return re, nil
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
		re, err := compilePattern(p.Regex)
		if err != nil {
			return outcome{}, err
		}
		dets = append(dets, detector{p.Name, fromRegex(re, nil)})
	}

	found := 0
	redact := func(s string) string {
		norm := normalise(s)
		type hit struct {
			sp   span
			name string
		}
		var hits []hit
		for _, d := range dets {
			for _, sp := range d.find(norm.text) {
				hits = append(hits, hit{norm.original(sp), d.name})
			}
		}
		if len(hits) == 0 {
			return s
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].sp.from < hits[j].sp.from })
		// Merge overlapping matches into one, named after the first.
		var merged []hit
		for _, h := range hits {
			if n := len(merged); n > 0 && h.sp.from < merged[n-1].sp.to {
				if h.sp.to > merged[n-1].sp.to {
					merged[n-1].sp.to = h.sp.to
				}
				continue
			}
			merged = append(merged, h)
		}
		found += len(merged)
		if spec.Action != "redact" {
			return s
		}
		var b strings.Builder
		last := 0
		for _, h := range merged {
			b.WriteString(s[last:h.sp.from])
			b.WriteString("[REDACTED:" + h.name + "]")
			last = h.sp.to
		}
		b.WriteString(s[last:])
		return b.String()
	}

	if res.Args != nil {
		res.Args = redactWalk(res.Args, redact).(map[string]any)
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

// redactWalk applies f to every string value and every map key, at any depth, and also to numbers (a card number
// can arrive as a JSON number). A number that gets redacted becomes a string.
func redactWalk(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			nk := f(k)
			for _, taken := out[nk]; taken; _, taken = out[nk] {
				nk += "_"
			}
			out[nk] = redactWalk(x[k], f)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, el := range x {
			out[i] = redactWalk(el, f)
		}
		return out
	case interface{ String() string }: // json.Number
		if s := x.String(); f(s) != s {
			return f(s)
		}
	case float64:
		if s := strconv.FormatFloat(x, 'f', -1, 64); f(s) != s {
			return f(s)
		}
	case int:
		if s := strconv.Itoa(x); f(s) != s {
			return f(s)
		}
	case int64:
		if s := strconv.FormatInt(x, 10); f(s) != s {
			return f(s)
		}
	}
	return v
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
	score, err := e.Classifier.Score(spec.Model, text)
	if err != nil {
		return outcome{}, err
	}
	if score >= spec.Threshold {
		return outcome{outcome: Deny, reason: ReasonInjectionSuspected}, nil
	}
	return outcome{outcome: Allow}, nil
}
