package compiler

import (
	"encoding/json"
	"strings"
)

// FlagSpec is the body of a guardrail of type "flag": a feature flag or a piece of config that agents read.
//
//	flag:
//	  variants: { on: true, off: false }
//	  defaultVariant: off
//	  targeting:
//	    - { variant: on, when: { team: support }, percent: 25 }
//
// Variants hold any JSON value. Rules are tried in order and the first match wins. A rule matches when every entry in
// "when" equals the same attribute of the context, and, if "percent" is set, the targeting key falls in the first
// percent of the 10,000 buckets (the same bucket function the rollouts use, with the flag key as the policy key).
type FlagSpec struct {
	Variants       map[string]any `yaml:"variants" json:"variants"`
	DefaultVariant string         `yaml:"defaultVariant" json:"defaultVariant"`
	Targeting      []FlagRule     `yaml:"targeting,omitempty" json:"targeting,omitempty"`
}

// FlagRule picks a variant for some contexts.
type FlagRule struct {
	Variant string            `yaml:"variant" json:"variant"`
	When    map[string]string `yaml:"when,omitempty" json:"when,omitempty"`
	Percent int               `yaml:"percent,omitempty" json:"percent,omitempty"` // 1 to 100, 0 means everyone who matches "when"
}

const (
	maxFlagVariants = 50
	maxFlagRules    = 50
	maxFlagWhen     = 10
)

// flagProblems lists what is wrong with a flag spec, in plain words. Empty means fine.
func flagProblems(f *FlagSpec) []string {
	if f == nil {
		return []string{"a flag needs a flag section with variants and defaultVariant"}
	}
	var out []string
	if len(f.Variants) == 0 || len(f.Variants) > maxFlagVariants {
		out = append(out, "flag.variants needs 1 to 50 entries")
	}
	for name, v := range f.Variants {
		if name == "" || len(name) > 100 {
			out = append(out, "a variant name must be 1 to 100 characters")
		}
		if b, err := json.Marshal(v); err != nil || len(b) > 4096 {
			out = append(out, "variant "+name+" must be JSON of at most 4096 bytes")
		}
	}
	if _, ok := f.Variants[f.DefaultVariant]; !ok {
		out = append(out, "flag.defaultVariant must name one of the variants")
	}
	if len(f.Targeting) > maxFlagRules {
		out = append(out, "flag.targeting can have at most 50 rules")
	}
	for i, r := range f.Targeting {
		if _, ok := f.Variants[r.Variant]; !ok {
			out = append(out, "a targeting rule names a variant that does not exist: "+r.Variant)
		}
		if r.Percent < 0 || r.Percent > 100 {
			out = append(out, "a targeting rule's percent must be from 1 to 100, or left out")
		}
		if len(r.When) > maxFlagWhen {
			out = append(out, "a targeting rule can test at most 10 attributes")
		}
		for k, v := range r.When {
			if k == "" || len(k) > 100 || len(v) > 200 || strings.ContainsAny(k, "\x00") {
				out = append(out, "a targeting rule's attribute name or value is too long or empty")
			}
		}
		_ = i
	}
	return out
}
