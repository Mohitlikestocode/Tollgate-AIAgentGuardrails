package evaluator

import (
	"fmt"

	"github.com/tollgate/tollgate/services/compiler"
)

// Reasons and error codes follow OpenFeature (and so OFREP), so every client reports them the same way.
const (
	ReasonStatic         = "STATIC"          // no targeting rules, the default variant
	ReasonDefault        = "DEFAULT"         // rules exist, none matched
	ReasonTargetingMatch = "TARGETING_MATCH" // a rule with "when" matched
	ReasonSplit          = "SPLIT"           // a rule with "percent" matched
	ReasonError          = "ERROR"

	ErrFlagNotFound = "FLAG_NOT_FOUND"
	ErrParse        = "PARSE_ERROR"
)

// FlagResult is the answer for one flag. When ErrorCode is set, Value is nil and Reason is ERROR.
type FlagResult struct {
	Key       string
	Value     any
	Variant   string
	Reason    string
	ErrorCode string
	Version   int // the version of the flag that was used
}

// EvaluateFlag evaluates one flag from a bundle for a context. The targeting key is the agent or user the answer is for.
// It decides which version of the flag is seen (a flag can be rolled out like any rule) and feeds the percent rules.
// Attributes are compared as text. This function is the reference: the C# SDK and the relay must give the same answers,
// and conformance/flags.json checks that.
func EvaluateFlag(b *compiler.Bundle, key, targetingKey string, attrs map[string]string) FlagResult {
	var item *compiler.Item
	for i := range b.Items {
		if b.Items[i].Key == key {
			item = &b.Items[i]
			break
		}
	}
	notFound := FlagResult{Key: key, Reason: ReasonError, ErrorCode: ErrFlagNotFound}
	if item == nil {
		return notFound
	}
	enforce, _ := item.Resolve(targetingKey)
	if enforce == nil || enforce.Spec.Type != compiler.TypeFlag {
		return notFound
	}
	f := enforce.Spec.Flag
	if f == nil {
		return FlagResult{Key: key, Reason: ReasonError, ErrorCode: ErrParse}
	}
	pick := func(variant, reason string) FlagResult {
		v, ok := f.Variants[variant]
		if !ok {
			return FlagResult{Key: key, Reason: ReasonError, ErrorCode: ErrParse}
		}
		return FlagResult{Key: key, Value: v, Variant: variant, Reason: reason, Version: enforce.Version}
	}
	for _, r := range f.Targeting {
		if !ruleMatches(key, r, targetingKey, attrs) {
			continue
		}
		if r.Percent > 0 {
			return pick(r.Variant, ReasonSplit)
		}
		return pick(r.Variant, ReasonTargetingMatch)
	}
	if len(f.Targeting) == 0 {
		return pick(f.DefaultVariant, ReasonStatic)
	}
	return pick(f.DefaultVariant, ReasonDefault)
}

func ruleMatches(flagKey string, r compiler.FlagRule, targetingKey string, attrs map[string]string) bool {
	for k, want := range r.When {
		if got, ok := attrs[k]; !ok || got != want {
			return false
		}
	}
	if r.Percent > 0 {
		if targetingKey == "" {
			return false // a split needs someone to split
		}
		return compiler.InCohort(flagKey, targetingKey, r.Percent)
	}
	return true
}

// String is for logs and tests.
func (r FlagResult) String() string {
	return fmt.Sprintf("%s=%v variant=%q reason=%s err=%s", r.Key, r.Value, r.Variant, r.Reason, r.ErrorCode)
}
