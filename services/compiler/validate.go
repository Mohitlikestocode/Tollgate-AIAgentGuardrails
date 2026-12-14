package compiler

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Severity of a validation issue.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Issue is one problem found in a policy. Line is 1-based, or 0 when unknown.
// The shape matches POST /v1/policies/{key}:validate (SPEC Part E).
type Issue struct {
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

var (
	keyPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	stepPattern = regexp.MustCompile(`^[1-9][0-9]{0,2}$`)

	knownDetectors = map[string]bool{
		"email_address": true, "phone_in": true, "aadhaar": true,
		"card_number": true, "ssn": true, "api_key": true, "ip_address": true,
	}
	knownGateMetrics = map[string]bool{
		"block_rate_delta": true, "p99_latency_ms_delta": true, "task_success_delta": true,
	}
)

const maxRegexLen = 1000

// Parse reads one policy document. It returns the policy and the YAML tree
// so that Validate can point at line numbers.
//
// It refuses documents over MaxDocBytes, YAML aliases (they can be used to build huge
// documents from a few bytes), and fields it does not know, so a typo such as
// "failuremode" is an error and not a silent default.
func Parse(doc []byte) (*Guardrail, *yaml.Node, error) {
	if len(doc) > MaxDocBytes {
		return nil, nil, fmt.Errorf("the policy is larger than %d KB", MaxDocBytes/1024)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, nil, fmt.Errorf("the policy is not valid YAML: %w", err)
	}
	if hasAlias(&root) {
		return nil, &root, errors.New("YAML anchors and aliases (& and *) are not allowed in a policy")
	}
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	dec.KnownFields(true)
	var g Guardrail
	if err := dec.Decode(&g); err != nil {
		return nil, &root, fmt.Errorf("the policy has the wrong shape: %w", err)
	}
	return &g, &root, nil
}

// MaxDocBytes is the largest policy document the compiler accepts.
const MaxDocBytes = 64 * 1024

func hasAlias(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return true
	}
	for _, c := range n.Content {
		if hasAlias(c) {
			return true
		}
	}
	return false
}

// ValidateDoc parses and validates in one step. A parse failure becomes one error issue.
func ValidateDoc(doc []byte) (*Guardrail, []Issue) {
	g, root, err := Parse(doc)
	if err != nil {
		return nil, []Issue{{Line: 0, Severity: SeverityError, Message: err.Error()}}
	}
	return g, Validate(g, root)
}

// HasErrors reports whether any issue is an error.
func HasErrors(issues []Issue) bool {
	for _, i := range issues {
		if i.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Validate checks a policy. root may be nil, then lines are 0.
func Validate(g *Guardrail, root *yaml.Node) []Issue {
	v := &validator{root: root}

	if g.APIVersion != APIVersion {
		v.errf([]string{"apiVersion"}, "apiVersion must be %q", APIVersion)
	}
	if g.Kind != "Guardrail" {
		v.errf([]string{"kind"}, "kind must be \"Guardrail\"")
	}
	if !keyPattern.MatchString(g.Metadata.Key) {
		v.errf([]string{"metadata", "key"}, "key must be 2 to 63 characters: lowercase letters, digits and dashes, starting with a letter or digit")
	}
	if g.Metadata.Project == "" {
		v.errf([]string{"metadata", "project"}, "project is required")
	}

	s := g.Spec
	switch s.Type {
	case TypeToolPermission, TypeContentRule, TypeClassifierRule, TypeBudget, TypeFlag:
	default:
		v.errf([]string{"spec", "type"}, "type must be one of tool_permission, content_rule, classifier_rule, budget, flag")
	}
	if s.FailureMode != FailClosed && s.FailureMode != FailOpen {
		v.errf([]string{"spec", "failureMode"}, "failureMode must be \"closed\" or \"open\". Choose it on purpose, there is no default")
	}
	if s.Type != TypeFlag {
		if len(s.AppliesTo.Tools) == 0 {
			v.errf([]string{"spec", "appliesTo", "tools"}, "appliesTo.tools needs at least one tool name")
		}
		for _, t := range s.AppliesTo.Tools {
			if t == "" || len(t) > 200 || strings.ContainsFunc(t, unicode.IsControl) {
				v.errf([]string{"spec", "appliesTo", "tools"}, "a tool name or pattern must be 1 to 200 printable characters. * matches any run of characters")
			}
		}
		// A tool permission is checked on the way in, so its phase may be left out.
		phaseOptional := s.Type == TypeToolPermission && s.AppliesTo.Phase == ""
		if !phaseOptional && s.AppliesTo.Phase != "request" && s.AppliesTo.Phase != "response" {
			v.errf([]string{"spec", "appliesTo", "phase"}, "phase must be \"request\" or \"response\"")
		}
	}

	switch s.Type {
	case TypeToolPermission:
		v.cedarRule(s)
	case TypeContentRule:
		v.contentRule(s)
	case TypeClassifierRule:
		if s.Model == "" {
			v.errf([]string{"spec", "model"}, "model is required for a classifier rule")
		}
		if !finite(s.Threshold) || s.Threshold <= 0 || s.Threshold > 1 {
			v.errf([]string{"spec", "threshold"}, "threshold must be a number above 0 and at most 1")
		}
	case TypeFlag:
		for _, p := range flagProblems(s.Flag) {
			v.errf([]string{"spec", "flag"}, "%s", p)
		}
	case TypeBudget:
		if s.Budget == nil || !finite(s.Budget.MaxSpendPerDay) || s.Budget.MaxSpendPerDay < 0 ||
			(s.Budget.MaxCallsPerMinute <= 0 && s.Budget.MaxSpendPerDay <= 0) {
			v.errf([]string{"spec", "budget"}, "a budget needs maxCallsPerMinute or maxSpendPerDay above 0")
		}
	}

	v.rollout(s.Rollout)
	return v.issues
}

type validator struct {
	root   *yaml.Node
	issues []Issue
}

func (v *validator) errf(path []string, format string, args ...any) {
	v.issues = append(v.issues, Issue{Line: findLine(v.root, path), Severity: SeverityError, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) warnf(path []string, format string, args ...any) {
	v.issues = append(v.issues, Issue{Line: findLine(v.root, path), Severity: SeverityWarning, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) contentRule(s Spec) {
	if len(s.Detectors) == 0 && len(s.Patterns) == 0 {
		v.errf([]string{"spec", "detectors"}, "a content rule needs detectors or patterns")
	}
	for _, d := range s.Detectors {
		if !knownDetectors[d] {
			v.errf([]string{"spec", "detectors"}, "unknown detector %q", d)
		}
	}
	for _, p := range s.Patterns {
		if err := CheckRegex(p.Regex); err != nil {
			v.errf([]string{"spec", "patterns"}, "pattern %q: %v", p.Name, err)
		}
	}
	switch s.Action {
	case "redact", "deny", "escalate":
	default:
		v.errf([]string{"spec", "action"}, "action must be \"redact\", \"deny\" or \"escalate\"")
	}
}

func (v *validator) cedarRule(s Spec) {
	if s.Cedar == "" {
		v.errf([]string{"spec", "cedar"}, "a tool permission needs Cedar text in spec.cedar")
		return
	}
	if err := CheckCedar(s.Cedar); err != nil {
		v.errf([]string{"spec", "cedar"}, "%v", err)
	}
}

func (v *validator) rollout(r Rollout) {
	if len(r.Steps) == 0 {
		v.errf([]string{"spec", "rollout", "steps"}, "rollout.steps is required. Use [shadow, 1, 5, 25, 100] if unsure")
		return
	}
	prev := 0
	for i, st := range r.Steps {
		if st == "shadow" {
			if i != 0 {
				v.errf([]string{"spec", "rollout", "steps"}, "shadow can only be the first step")
			}
			continue
		}
		if !stepPattern.MatchString(st) {
			v.errf([]string{"spec", "rollout", "steps"}, "step %q must be shadow or a whole percent from 1 to 100", st)
			continue
		}
		n, _ := strconv.Atoi(st)
		if n > 100 {
			v.errf([]string{"spec", "rollout", "steps"}, "step %q must be shadow or a whole percent from 1 to 100", st)
			continue
		}
		if n <= prev {
			v.errf([]string{"spec", "rollout", "steps"}, "steps must grow: %d comes after %d", n, prev)
		}
		prev = n
	}
	if prev != 100 {
		v.errf([]string{"spec", "rollout", "steps"}, "the last step must be 100")
	}
	if r.MinSamplesPerStep <= 0 {
		v.errf([]string{"spec", "rollout", "minSamplesPerStep"}, "minSamplesPerStep must be above 0, or a gate could pass on no data")
	}
	if r.MinDurationPerStep != "" {
		if d, err := time.ParseDuration(r.MinDurationPerStep); err != nil || d < 0 {
			v.errf([]string{"spec", "rollout", "minDurationPerStep"}, "minDurationPerStep must look like 30m or 2h")
		}
	}
	if len(r.Gates) == 0 {
		v.warnf([]string{"spec", "rollout", "gates"}, "no gates: nothing will stop a bad change from reaching every agent")
	}
	for _, g := range r.Gates {
		if !knownGateMetrics[g.Metric] {
			v.errf([]string{"spec", "rollout", "gates"}, "unknown gate metric %q", g.Metric)
		}
		if (g.Max == nil) == (g.Min == nil) {
			v.errf([]string{"spec", "rollout", "gates"}, "gate %q needs exactly one of max or min", g.Metric)
		}
		for _, lim := range []*float64{g.Max, g.Min} {
			if lim != nil && !finite(*lim) {
				v.errf([]string{"spec", "rollout", "gates"}, "gate %q limit must be a real number", g.Metric)
			}
		}
	}
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// notPortable lists RE2 features that Go accepts but .NET's non-backtracking engine does not
// treat the same way. Every SDK must agree, so we only allow the common subset.
var notPortable = []string{`(?P<`, `(?<`, `(?'`, `\Q`, `\E`, `\p`, `\P`, `\C`, `(?U`, `\Z`}

// CheckRegex accepts only portable RE2 syntax with a sane length. Go's regexp package is RE2,
// so a pattern that compiles here cannot be slowed down by crafted input.
func CheckRegex(expr string) error {
	if expr == "" {
		return fmt.Errorf("the regex is empty")
	}
	if len(expr) > maxRegexLen {
		return fmt.Errorf("the regex is longer than %d characters", maxRegexLen)
	}
	for _, f := range notPortable {
		if strings.Contains(expr, f) {
			return fmt.Errorf("%q is not allowed: it behaves differently across our SDKs. Use plain groups and character classes", f)
		}
	}
	if _, err := regexp.Compile(expr); err != nil {
		return fmt.Errorf("not valid RE2 syntax: %v", err)
	}
	return nil
}

// findLine returns the line of the value at path, or of the nearest parent that exists.
func findLine(root *yaml.Node, path []string) int {
	if root == nil {
		return 0
	}
	n := root
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	line := n.Line
	for _, key := range path {
		if n.Kind != yaml.MappingNode {
			break
		}
		found := false
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				line = n.Content[i].Line
				n = n.Content[i+1]
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return line
}
