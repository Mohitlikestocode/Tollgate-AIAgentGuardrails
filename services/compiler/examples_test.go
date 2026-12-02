package compiler

import (
	"os"
	"path/filepath"
	"testing"
)

// The example policies are what the quickstart tells people to apply. They must always be valid.
func TestEveryExamplePolicyIsValid(t *testing.T) {
	files, err := filepath.Glob("../../examples/policies/*.yaml")
	if err != nil || len(files) < 4 {
		t.Fatalf("expected the example policies, found %d (%v)", len(files), err)
	}
	keys := map[string]string{}
	for _, f := range files {
		doc, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		c := Check(doc)
		if !c.Valid {
			t.Errorf("%s: %+v", f, c.Issues)
			continue
		}
		for _, i := range c.Issues {
			t.Errorf("%s: examples should have no warnings either: %+v", f, i)
		}
		if prev, dup := keys[c.Key]; dup {
			t.Errorf("%s and %s share the key %s", f, prev, c.Key)
		}
		keys[c.Key] = f
	}
}
