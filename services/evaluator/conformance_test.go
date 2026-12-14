package evaluator

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/tollgate/tollgate/services/compiler"
)

type flagVectors struct {
	Bundle compiler.Bundle `json:"bundle"`
	Cases  []struct {
		Name         string            `json:"name"`
		Flag         string            `json:"flag"`
		TargetingKey string            `json:"targetingKey"`
		Attributes   map[string]string `json:"attributes"`
		Expected     struct {
			Value     any    `json:"value"`
			Variant   string `json:"variant"`
			Reason    string `json:"reason"`
			ErrorCode string `json:"errorCode"`
			Version   int    `json:"version"`
		} `json:"expected"`
	} `json:"cases"`
}

// The same file is read by the C# SDK tests. Both must give these answers.
func TestFlagConformanceVectors(t *testing.T) {
	raw, err := os.ReadFile("../../conformance/flags.json")
	if err != nil {
		t.Fatal(err)
	}
	var v flagVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) < 15 {
		t.Fatalf("expected the full vector set, got %d cases", len(v.Cases))
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got := EvaluateFlag(&v.Bundle, c.Flag, c.TargetingKey, c.Attributes)
			if got.Reason != c.Expected.Reason || got.ErrorCode != c.Expected.ErrorCode || got.Variant != c.Expected.Variant || got.Version != c.Expected.Version {
				t.Fatalf("got %s, want %+v", got, c.Expected)
			}
			// Compare values through JSON, so 5 and 5.0 are the same number.
			gb, _ := json.Marshal(got.Value)
			wb, _ := json.Marshal(c.Expected.Value)
			var g, w any
			_ = json.Unmarshal(gb, &g)
			_ = json.Unmarshal(wb, &w)
			if !reflect.DeepEqual(g, w) {
				t.Fatalf("value: got %s, want %s", gb, wb)
			}
		})
	}
}
