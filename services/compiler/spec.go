// Package compiler validates guardrail policies, builds one signed bundle per
// environment, and assigns agents to rollout cohorts. The gateway, the SDK and
// the control plane all rely on it, so everyone evaluates the same bytes.
package compiler

// Name is the component name, used by tests and version output.
const Name = "services/compiler"

// APIVersion is the only policy schema version accepted today.
const APIVersion = "tollgate/v1"

// Guardrail types (SPEC Part A section 3).
const (
	TypeToolPermission = "tool_permission"
	TypeContentRule    = "content_rule"
	TypeClassifierRule = "classifier_rule"
	TypeBudget         = "budget"
	TypeFlag           = "flag"
)

// Failure modes. Closed blocks when the check cannot run.
const (
	FailClosed = "closed"
	FailOpen   = "open"
)

// Guardrail is one policy document, as written in Git.
type Guardrail struct {
	APIVersion string   `yaml:"apiVersion" json:"apiVersion"`
	Kind       string   `yaml:"kind" json:"kind"`
	Metadata   Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec     `yaml:"spec" json:"spec"`
}

// Metadata names a guardrail.
type Metadata struct {
	Key     string `yaml:"key" json:"key"`
	Project string `yaml:"project" json:"project"`
}

// Spec is the behaviour of a guardrail. Fields that do not apply to a type stay empty.
type Spec struct {
	Type        string    `yaml:"type" json:"type"`
	AppliesTo   AppliesTo `yaml:"appliesTo" json:"appliesTo"`
	Detectors   []string  `yaml:"detectors,omitempty" json:"detectors,omitempty"`
	Patterns    []Pattern `yaml:"patterns,omitempty" json:"patterns,omitempty"`
	Action      string    `yaml:"action,omitempty" json:"action,omitempty"`
	Cedar       string    `yaml:"cedar,omitempty" json:"cedar,omitempty"`
	Model       string    `yaml:"model,omitempty" json:"model,omitempty"`
	Threshold   float64   `yaml:"threshold,omitempty" json:"threshold,omitempty"`
	Budget      *Budget   `yaml:"budget,omitempty" json:"budget,omitempty"`
	Flag        *FlagSpec `yaml:"flag,omitempty" json:"flag,omitempty"`
	FailureMode string    `yaml:"failureMode" json:"failureMode"`
	Rollout     Rollout   `yaml:"rollout" json:"rollout"`
}

// AppliesTo says which tool calls a guardrail looks at.
type AppliesTo struct {
	Tools []string `yaml:"tools" json:"tools"`
	Phase string   `yaml:"phase" json:"phase"` // request or response
}

// Pattern is a custom regex detector. RE2 syntax only.
type Pattern struct {
	Name  string `yaml:"name" json:"name"`
	Regex string `yaml:"regex" json:"regex"`
}

// Budget limits calls or spend per agent.
type Budget struct {
	MaxCallsPerMinute int     `yaml:"maxCallsPerMinute,omitempty" json:"maxCallsPerMinute,omitempty"`
	MaxSpendPerDay    float64 `yaml:"maxSpendPerDay,omitempty" json:"maxSpendPerDay,omitempty"`
}

// Rollout says how a new version reaches agents.
type Rollout struct {
	Steps              []string `yaml:"steps" json:"steps"` // "shadow", "1", "5", ...
	MinSamplesPerStep  int      `yaml:"minSamplesPerStep" json:"minSamplesPerStep"`
	MinDurationPerStep string   `yaml:"minDurationPerStep" json:"minDurationPerStep"`
	Gates              []Gate   `yaml:"gates" json:"gates"`
}

// Gate is one statistical check. Set Max for "must not exceed", Min for "must not fall below".
type Gate struct {
	Metric string   `yaml:"metric" json:"metric"`
	Max    *float64 `yaml:"max,omitempty" json:"max,omitempty"`
	Min    *float64 `yaml:"min,omitempty" json:"min,omitempty"`
}
