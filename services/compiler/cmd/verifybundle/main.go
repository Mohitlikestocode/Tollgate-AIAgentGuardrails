// Command verifybundle checks a signed bundle the way an SDK or gateway does.
//
//	verifybundle -key compiler-public.pem -tenant <id> -env <id> [-newer-than 0] < bundle.json
//
// bundle.json is the answer of GET /v1/projects/{p}/environments/{e}/bundle:
// {"bundle": "<base64>", "hash": "...", "signature": "..."}.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/tollgate/tollgate/services/compiler"
)

func main() {
	keyFile := flag.String("key", "", "PEM file with the compiler's public key")
	tenant := flag.String("tenant", "", "expected tenant id")
	env := flag.String("env", "", "expected environment id")
	newer := flag.Uint64("newer-than", 0, "version already held")
	flag.Parse()

	pem, err := os.ReadFile(*keyFile)
	if err != nil {
		fail("reading the key: %v", err)
	}
	pub, err := compiler.ParsePublicKey(pem)
	if err != nil {
		fail("%v", err)
	}
	var s compiler.Signed
	if err := json.NewDecoder(os.Stdin).Decode(&s); err != nil {
		fail("reading the bundle: %v", err)
	}
	b, err := compiler.Verify(&s, pub, compiler.VerifyOpts{Tenant: *tenant, Environment: *env, NewerThan: *newer})
	if err != nil {
		fail("NOT VERIFIED: %v", err)
	}
	fmt.Printf("verified: version %d, key %s, %d rules\n", b.Version, b.KeyID, len(b.Items))
	for _, it := range b.Items {
		enforce, shadow := it.Resolve("example-agent")
		fmt.Printf("  %-24s mode=%-7s enforce=%s shadow=%s\n", it.Key, it.Mode, ver(enforce), ver(shadow))
	}
}

func ver(v *compiler.VersionRef) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("v%d", v.Version)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
