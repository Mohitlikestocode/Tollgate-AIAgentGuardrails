package compiler

import (
	"encoding/json"
	"fmt"

	"github.com/cedar-policy/cedar-go"
)

// CheckCedar parses Cedar text and returns a plain error if it is not valid, or if a
// permit rule is so wide that it would allow everything. Tool permissions are default
// deny, so a permit with no limit on the action or the tool is a one-line allow-all.
// TODO(phase-2): check against a schema once the entity model is fixed.
func CheckCedar(text string) error {
	ps, err := cedar.NewPolicySetFromBytes("policy.cedar", []byte(text))
	if err != nil {
		return fmt.Errorf("the Cedar text does not parse: %v", err)
	}
	count := 0
	for id, p := range ps.All() {
		count++
		raw, err := p.MarshalJSON()
		if err != nil {
			return fmt.Errorf("could not read Cedar rule %s: %v", id, err)
		}
		var ast struct {
			Effect string `json:"effect"`
			Action struct {
				Op string `json:"op"`
			} `json:"action"`
			Resource struct {
				Op string `json:"op"`
			} `json:"resource"`
		}
		if err := json.Unmarshal(raw, &ast); err != nil {
			return fmt.Errorf("could not read Cedar rule %s: %v", id, err)
		}
		if ast.Effect == "permit" && ast.Action.Op == "All" && ast.Resource.Op == "All" {
			return fmt.Errorf("Cedar rule %s permits every action on every tool. Name an action or a tool", id)
		}
	}
	if count == 0 {
		return fmt.Errorf("the Cedar text has no permit or forbid rule")
	}
	return nil
}
