//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tg "github.com/tollgate/tollgate/cli"
	tollgate "github.com/tollgate/tollgate/sdks/go"
)

// TestPropagationToManyClients connects many real SDK clients to a real relay, publishes a change through
// policy-api and the compiler, and measures how long every client takes to hold the new bundle.
//
// TG_SWARM sets the number of clients (default 500, a smoke test). TG_SWARM_RESULTS=1 writes the numbers to
// bench/results/. The load generator, the relay, policy-api and Postgres all share one machine, so these
// numbers say little about a real deployment. They are measurements, and the results file says exactly what was measured.
func TestPropagationToManyClients(t *testing.T) {
	n := 500
	if v := os.Getenv("TG_SWARM"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 {
			t.Fatalf("TG_SWARM must be a number, got %q", v)
		}
	}
	s := startPropagationStack(t, n)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })

	var onV1, onV2, failedToStart atomic.Int64
	appliedAt := make([]atomic.Int64, n) // unix nanos at which client i first held version 2
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))

	connectStart := time.Now()
	sem := make(chan struct{}, 250) // open connections in waves, like a fleet starting up
	for i := 0; i < n; i++ {
		i := i
		c, err := tollgate.New(tollgate.Options{
			RelayURL: "http://" + s.relayAddr, SDKKey: s.sdkKey, PublicKeyPEM: []byte(s.publicKeyPEM),
			TenantID: s.tenantID, EnvironmentID: s.envID, Logger: quiet,
			BackoffBase: 200 * time.Millisecond, BackoffMax: 3 * time.Second, IdleTimeout: 2 * time.Minute,
			OnUpdate: func(v uint64) {
				switch v {
				case 1:
					onV1.Add(1)
				case 2:
					appliedAt[i].Store(time.Now().UnixNano())
					onV2.Add(1)
				}
			},
		})
		if err != nil {
			failedToStart.Add(1)
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			go func() { time.Sleep(50 * time.Millisecond); <-sem }()
			c.Start(ctx)
		}()
	}
	if failedToStart.Load() > 0 {
		t.Fatalf("%d clients could not be created", failedToStart.Load())
	}
	waitFor(t, strconv.Itoa(n)+" clients to hold bundle 1", 5*time.Minute, func() bool { return onV1.Load() == int64(n) })
	connected := time.Since(connectStart)
	t.Logf("%d clients connected and verified bundle 1 in %v", n, connected.Round(time.Millisecond))

	// The change: promote the rule so bundle 2 differs from bundle 1.
	t0 := time.Now()
	s.tgRun("publish", "-project", s.project, "-env", "prod", "-enforce", s.keys[0])
	published := time.Since(t0)
	waitFor(t, strconv.Itoa(n)+" clients to hold bundle 2 (lost updates must be zero)", 2*time.Minute, func() bool { return onV2.Load() == int64(n) })

	var ms []float64
	for i := range appliedAt {
		ns := appliedAt[i].Load()
		if ns == 0 {
			t.Fatalf("client %d never applied bundle 2", i)
		}
		ms = append(ms, float64(ns-t0.UnixNano())/1e6)
	}
	sort.Float64s(ms)
	pick := func(p float64) float64 { return ms[min(len(ms)-1, int(p*float64(len(ms))))] }
	t.Logf("publish call returned after %v. From the start of the publish call to bundle 2 applied in every client: p50 %.0f ms, p99 %.0f ms, max %.0f ms (n=%d)",
		published.Round(time.Millisecond), pick(0.50), pick(0.99), ms[len(ms)-1], n)

	if os.Getenv("TG_SWARM_RESULTS") == "1" {
		res := map[string]any{
			"what":                      "publish through policy-api and the compiler, then relay push to N real SDK clients, each verifying the signature",
			"clients":                   n,
			"connectAllMs":              connected.Milliseconds(),
			"publishCallMs":             published.Milliseconds(),
			"fromPublishStartToApplied": map[string]float64{"p50Ms": pick(0.50), "p99Ms": pick(0.99), "maxMs": ms[len(ms)-1]},
			"lostUpdates":               0,
			"machine":                   map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "cpus": runtime.NumCPU(), "go": runtime.Version()},
			"limits": []string{
				"load generator, relay, policy-api, compiler and Postgres share one machine",
				"one relay, no TLS, localhost network",
				"clients start in waves of 250",
				"a single run, not repeated",
			},
			"measuredAtUtc": time.Now().UTC().Format(time.RFC3339),
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		out := filepath.Join(s.root, "bench", "results", "propagation-lite-"+strconv.Itoa(n)+"-"+time.Now().UTC().Format("20060102T150405Z")+".json")
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", out)
	}
}

type propStack struct {
	root, project, sdkKey, tenantID, envID, publicKeyPEM, relayAddr string
	keys                                                            []string
	tgRun                                                           func(args ...string) string
}

// startPropagationStack starts the compiler, policy-api and relay and prepares one environment with one rule and one key.
func startPropagationStack(t *testing.T, clients int) *propStack {
	cs := os.Getenv("TG_TEST_DATABASE")
	if cs == "" {
		t.Skip("set TG_TEST_DATABASE (make e2e-lite does)")
	}
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(thisFile))
	dir := t.TempDir()
	exe := func(n string) string {
		if runtime.GOOS == "windows" {
			return filepath.Join(dir, n+".exe")
		}
		return filepath.Join(dir, n)
	}
	goBuild(t, root, exe("compiler"), "./services/compiler/cmd/compiler")
	goBuild(t, root, exe("relay"), "./services/relay/cmd/relay")
	apiDll := filepath.Join(root, "services", "policy-api", "src", "bin", "Debug", "net10.0", "Tollgate.PolicyApi.dll")
	if _, err := os.Stat(apiDll); err != nil {
		t.Fatalf("build policy-api first: dotnet build services/policy-api/src (%v)", err)
	}
	compilerAddr, apiAddr, relayAddr := freeAddr(t), freeAddr(t), freeAddr(t)

	start(t, dir, "compiler", []string{"TG_COMPILER_ADDR=" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken, "TG_SIGNING_KEY_FILE=" + filepath.Join(dir, "signing.pem")}, exe("compiler"))
	waitFor(t, "the compiler", 20*time.Second, func() bool { return healthy("http://" + compilerAddr + "/healthz") })
	start(t, dir, "policy-api", []string{
		"ASPNETCORE_URLS=http://" + apiAddr, "TG_DATABASE_URL=" + cs, "TG_ADMIN_TOKEN=" + adminToken,
		"TG_COMPILER_URL=http://" + compilerAddr, "TG_COMPILER_TOKEN=" + compilerToken, "Logging__LogLevel__Default=Warning",
	}, "dotnet", apiDll)
	waitFor(t, "policy-api", 60*time.Second, func() bool { return healthy("http://" + apiAddr + "/healthz") })

	var out, errb bytes.Buffer
	env := tg.DefaultEnv()
	env.Stdout, env.Stderr = &out, &errb
	env.Getenv = func(k string) string {
		return map[string]string{"TG_URL": "http://" + apiAddr, "TG_TOKEN": adminToken}[k]
	}
	tgRun := func(args ...string) string {
		t.Helper()
		out.Reset()
		errb.Reset()
		if code := tg.Run(args, env); code != 0 {
			t.Fatalf("tg %v exited %d: %s %s", args, code, out.String(), errb.String())
		}
		return out.String()
	}

	project := "swarm" + strconv.FormatInt(time.Now().UnixNano()%1_000_000_000, 10)
	b, _ := os.ReadFile(filepath.Join(root, "examples", "policies", "refund-limit.yaml"))
	key := "refund-" + project
	spec := strings.Replace(strings.Replace(string(b), "project: support", "project: "+project, 1), "key: refund-limit", "key: "+key, 1)
	f := filepath.Join(dir, "rule.yaml")
	_ = os.WriteFile(f, []byte(spec), 0o600)
	tgRun("policy", "apply", f)
	tgRun("publish", "-project", project, "-env", "prod")
	keyOut := tgRun("keys", "create", "-project", project, "-env", "prod", "-name", "swarm")
	grab := func(re string) string { return regexp.MustCompile(re).FindStringSubmatch(keyOut)[1] }

	start(t, dir, "relay", []string{
		"TG_RELAY_DATABASE_URL=" + pgURL(t, cs, "tg_relay_test", "tg_relay_test_pw"), "TG_RELAY_ADDR=" + relayAddr,
		"TG_RELAY_MAX_CONNS=" + strconv.Itoa(clients+100),
	}, exe("relay"))
	waitFor(t, "the relay", 20*time.Second, func() bool { return healthy("http://" + relayAddr + "/healthz") })

	pk, err := httpGetJSON("http://" + compilerAddr + "/v1/public-key")
	if err != nil {
		t.Fatal(err)
	}
	return &propStack{
		root: root, project: project, keys: []string{key}, sdkKey: grab(`TG_SDK_KEY=(\S+)`), tenantID: grab(`tenant id:\s+(\S+)`),
		envID: grab(`environment id:\s+(\S+)`), publicKeyPEM: pk["publicKeyPem"], relayAddr: relayAddr, tgRun: tgRun,
	}
}
