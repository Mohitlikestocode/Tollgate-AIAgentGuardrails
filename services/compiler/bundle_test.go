package compiler

import (
	"bytes"
	"fmt"
	"testing"
)

func ref(v int) *VersionRef {
	return &VersionRef{Version: v, Spec: Spec{Type: TypeFlag, FailureMode: FailOpen}}
}

func sampleBundle() Bundle {
	return Bundle{
		Tenant:      "t1",
		Environment: "prod",
		KeyID:       "k1",
		Version:     7,
		Items: []Item{
			{Key: "zeta", Baseline: ref(2), Mode: ModeEnforce},
			{Key: "alpha", Baseline: ref(4), Candidate: ref(5), Mode: ModeEnforce, Percent: 5},
		},
	}
}

func opts() VerifyOpts { return VerifyOpts{Tenant: "t1", Environment: "prod"} }

func TestSignAndVerify(t *testing.T) {
	k, _ := GenerateKey()
	s, err := Build(sampleBundle(), k)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Verify(s, &k.PublicKey, opts())
	if err != nil {
		t.Fatal(err)
	}
	if b.Version != 7 || b.Items[0].Key != "alpha" {
		t.Fatalf("unexpected bundle %+v", b)
	}
}

func TestSameInputSameBytes(t *testing.T) {
	k, _ := GenerateKey()
	a, _ := Build(sampleBundle(), k)
	rev := sampleBundle()
	rev.Items[0], rev.Items[1] = rev.Items[1], rev.Items[0]
	b, _ := Build(rev, k)
	if !bytes.Equal(a.Bundle, b.Bundle) || a.Hash != b.Hash {
		t.Fatal("input order must not change the bundle bytes")
	}
}

func TestTamperedBundleIsRejected(t *testing.T) {
	k, _ := GenerateKey()
	s, _ := Build(sampleBundle(), k)
	s.Bundle = bytes.Replace(s.Bundle, []byte(`"percent":5`), []byte(`"percent":6`), 1)
	if _, err := Verify(s, &k.PublicKey, opts()); err == nil {
		t.Fatal("a changed bundle must fail")
	}
}

func TestWrongKeyIsRejected(t *testing.T) {
	k1, _ := GenerateKey()
	k2, _ := GenerateKey()
	s, _ := Build(sampleBundle(), k1)
	if _, err := Verify(s, &k2.PublicKey, opts()); err == nil {
		t.Fatal("a bundle signed by another key must fail")
	}
}

func TestSwappedSignatureIsRejected(t *testing.T) {
	k, _ := GenerateKey()
	a, _ := Build(sampleBundle(), k)
	other := sampleBundle()
	other.Version = 8
	b, _ := Build(other, k)
	a.Signature = b.Signature
	if _, err := Verify(a, &k.PublicKey, opts()); err == nil {
		t.Fatal("a signature from a different bundle must fail")
	}
}

func TestScopeIsChecked(t *testing.T) {
	k, _ := GenerateKey()
	s, _ := Build(sampleBundle(), k)
	cases := map[string]VerifyOpts{
		"other tenant":      {Tenant: "t2", Environment: "prod"},
		"other environment": {Tenant: "t1", Environment: "dev"},
		"same version":      {Tenant: "t1", Environment: "prod", NewerThan: 7},
		"newer version":     {Tenant: "t1", Environment: "prod", NewerThan: 9},
		"no scope given":    {},
	}
	for name, o := range cases {
		if _, err := Verify(s, &k.PublicKey, o); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := Verify(s, &k.PublicKey, VerifyOpts{Tenant: "t1", Environment: "prod", NewerThan: 6}); err != nil {
		t.Errorf("a newer bundle must pass: %v", err)
	}
}

func TestSignatureIsDomainSeparated(t *testing.T) {
	// A signature over the plain hash of the bytes must not verify as a bundle signature.
	k, _ := GenerateKey()
	s, _ := Build(sampleBundle(), k)
	if _, err := Verify(&Signed{Bundle: s.Bundle, Hash: s.Hash, Signature: signPlain(t, k, s.Bundle)}, &k.PublicKey, opts()); err == nil {
		t.Fatal("a signature without the domain prefix must fail")
	}
}

func TestBuildRefusesBadInput(t *testing.T) {
	k, _ := GenerateKey()
	good := sampleBundle()
	with := func(it Item) Bundle { b := good; b.Items = []Item{it}; return b }
	bad := map[string]Bundle{
		"no tenant":            {Environment: "prod", Version: 1},
		"no env":               {Tenant: "t", Version: 1},
		"version zero":         {Tenant: "t", Environment: "prod"},
		"version too big":      {Tenant: "t", Environment: "prod", Version: MaxVersion + 1},
		"duplicate key":        {Tenant: "t", Environment: "prod", Version: 1, Items: []Item{{Key: "a", Baseline: ref(1), Mode: ModeEnforce}, {Key: "a", Baseline: ref(1), Mode: ModeEnforce}}},
		"no versions":          with(Item{Key: "a", Mode: ModeEnforce}),
		"percent over 100":     with(Item{Key: "a", Baseline: ref(1), Candidate: ref(2), Mode: ModeEnforce, Percent: 101}),
		"shadow with percent":  with(Item{Key: "a", Baseline: ref(1), Candidate: ref(2), Mode: ModeShadow, Percent: 5}),
		"shadow no candidate":  with(Item{Key: "a", Baseline: ref(1), Mode: ModeShadow}),
		"candidate at 0":       with(Item{Key: "a", Baseline: ref(1), Candidate: ref(2), Mode: ModeEnforce}),
		"percent no candidate": with(Item{Key: "a", Baseline: ref(1), Mode: ModeEnforce, Percent: 5}),
		"unknown mode":         with(Item{Key: "a", Baseline: ref(1), Mode: "maybe"}),
	}
	for name, b := range bad {
		if _, err := Build(b, k); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
}

func TestResolve(t *testing.T) {
	canary := Item{Key: "rule", Baseline: ref(1), Candidate: ref(2), Mode: ModeEnforce, Percent: 25}
	in, out := 0, 0
	for i := 0; i < 20000; i++ {
		agent := fmt.Sprintf("agent-%d", i)
		enforce, shadow := canary.Resolve(agent)
		if shadow != nil {
			t.Fatal("enforce mode must not shadow anything")
		}
		switch enforce.Version {
		case 2:
			in++
			if !InCohort("rule", agent, 25) {
				t.Fatal("agent got the candidate outside the cohort")
			}
		case 1:
			out++
		default:
			t.Fatalf("unexpected version %d", enforce.Version)
		}
	}
	if in == 0 || out == 0 {
		t.Fatalf("a 25%% canary must split the fleet, got %d in and %d out", in, out)
	}

	shadow := Item{Key: "rule", Baseline: ref(1), Candidate: ref(2), Mode: ModeShadow}
	enforce, sh := shadow.Resolve("agent-1")
	if enforce.Version != 1 || sh.Version != 2 {
		t.Fatal("shadow mode: enforce the baseline, test the candidate")
	}

	first := Item{Key: "rule", Candidate: ref(1), Mode: ModeEnforce, Percent: 100}
	if e, _ := first.Resolve("anyone"); e.Version != 1 {
		t.Fatal("a first version at 100 percent applies to everyone")
	}
	firstCanary := Item{Key: "rule", Candidate: ref(1), Mode: ModeEnforce, Percent: 1}
	outside := 0
	for i := 0; i < 2000; i++ {
		if e, _ := firstCanary.Resolve(fmt.Sprintf("a-%d", i)); e == nil {
			outside++
		}
	}
	if outside == 0 {
		t.Fatal("outside the cohort a first version has nothing to run")
	}
}

func TestKeyPEMRoundTrip(t *testing.T) {
	k, _ := GenerateKey()
	priv, _ := EncodePrivateKey(k)
	pub, _ := EncodePublicKey(&k.PublicKey)
	k2, err := ParsePrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := ParsePublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := Build(sampleBundle(), k2)
	if _, err := Verify(s, p2, opts()); err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePrivateKey([]byte("nope")); err == nil {
		t.Fatal("garbage must not parse")
	}
}
