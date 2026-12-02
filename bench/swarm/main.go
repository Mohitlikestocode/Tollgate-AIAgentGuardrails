// Command swarm opens many streaming connections to a relay, publishes changes, and measures how long every
// connection takes to see each new bundle.
//
//	go run ./bench/swarm -relay http://127.0.0.1:8082 -key tg_live_... -api http://127.0.0.1:8080 -token ADMIN \
//	    -project support -env prod -rule pii-outbound-email -n 25000 -rounds 3 -out bench/results/NAME.json
//
// Each connection is a plain HTTP stream that reads the relay's server sent events. It is lighter than the real SDK,
// so it can hold more connections on one machine, and it measures the relay and the publish path, not the SDK.
// The result file says what machine ran the load generator and which parts shared it. Read it before quoting a number.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type conn struct {
	mu        sync.Mutex
	connectAt time.Duration
	// seen[v] is when this connection first held bundle version v (since the swarm started).
	versions map[uint64]time.Time
	latest   atomic.Uint64
	failed   atomic.Bool
}

func (c *conn) saw(v uint64, at time.Time) {
	c.mu.Lock()
	if _, ok := c.versions[v]; !ok {
		c.versions[v] = at
	}
	c.mu.Unlock()
	for {
		old := c.latest.Load()
		if v <= old || c.latest.CompareAndSwap(old, v) {
			return
		}
	}
}

func (c *conn) at(v uint64) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.versions[v]
	return t, ok
}

func stream(ctx context.Context, client *http.Client, relay, key string, c *conn, connected chan<- struct{}) {
	start := time.Now()
	req, _ := http.NewRequestWithContext(ctx, "GET", relay+"/v1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "text/event-stream")
	res, err := client.Do(req)
	if err != nil || res.StatusCode != 200 {
		c.failed.Store(true)
		connected <- struct{}{}
		if res != nil {
			res.Body.Close()
		}
		return
	}
	defer res.Body.Close()
	r := bufio.NewReaderSize(res.Body, 4096)
	first := true
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if first {
				c.failed.Store(true)
				connected <- struct{}{}
			}
			return
		}
		if strings.HasPrefix(line, "id: ") {
			if v, err := strconv.ParseUint(strings.TrimSpace(line[4:]), 10, 64); err == nil {
				c.saw(v, time.Now())
				if first {
					c.connectAt = time.Since(start)
					first = false
					connected <- struct{}{}
				}
			}
		}
	}
}

type api struct {
	base, token, project, env, rule string
}

func (a api) flip(enforce bool) (uint64, error) {
	field := "enforce"
	if !enforce {
		field = "unenforce"
	}
	body := fmt.Sprintf(`{"%s":["%s"]}`, field, a.rule)
	req, _ := http.NewRequest("POST", a.base+"/v1/projects/"+a.project+"/environments/"+a.env+"/publish", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode >= 300 {
		return 0, fmt.Errorf("publish answered %d: %s", res.StatusCode, b)
	}
	var out struct{ Version uint64 }
	if err := json.Unmarshal(b, &out); err != nil {
		return 0, err
	}
	return out.Version, nil
}

type pct struct{ P50, P95, P99, Max float64 }

func percentiles(ms []float64) pct {
	if len(ms) == 0 {
		return pct{}
	}
	sort.Float64s(ms)
	at := func(q float64) float64 { return ms[int(float64(len(ms)-1)*q)] }
	return pct{P50: at(0.5), P95: at(0.95), P99: at(0.99), Max: ms[len(ms)-1]}
}

func main() {
	relay := flag.String("relay", "http://127.0.0.1:8082", "relay address")
	key := flag.String("key", "", "SDK key (or TG_SDK_KEY)")
	apiURL := flag.String("api", "http://127.0.0.1:8080", "policy-api address")
	token := flag.String("token", "", "admin token (or TG_TOKEN)")
	project := flag.String("project", "support", "project")
	env := flag.String("env", "prod", "environment")
	rule := flag.String("rule", "", "a rule key to flip between enforced and watched on each publish")
	n := flag.Int("n", 1000, "connections")
	rate := flag.Int("ramp", 2000, "new connections per second")
	rounds := flag.Int("rounds", 3, "publishes to measure")
	wait := flag.Duration("wait", 60*time.Second, "how long to wait for every connection to see a publish")
	out := flag.String("out", "", "write the result JSON here")
	note := flag.String("note", "", "free text for the result file: what ran where")
	flag.Parse()
	if *key == "" {
		*key = os.Getenv("TG_SDK_KEY")
	}
	if *token == "" {
		*token = os.Getenv("TG_TOKEN")
	}
	if *key == "" || *token == "" || *rule == "" {
		fmt.Fprintln(os.Stderr, "need -key, -token and -rule")
		os.Exit(2)
	}
	a := api{*apiURL, *token, *project, *env, *rule}

	tr := &http.Transport{
		MaxIdleConns: 0, MaxConnsPerHost: 0, DisableCompression: true, ForceAttemptHTTP2: false,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
	}
	client := &http.Client{Transport: tr}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	conns := make([]*conn, *n)
	connected := make(chan struct{}, *n)
	rampStart := time.Now()
	batch := max(1, *rate/10) // pace the ramp in steps of 100 ms
	for i := 0; i < *n; i++ {
		conns[i] = &conn{versions: map[uint64]time.Time{}}
		go stream(ctx, client, *relay, *key, conns[i], connected)
		if (i+1)%batch == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	for i := 0; i < *n; i++ {
		<-connected
	}
	rampTime := time.Since(rampStart)
	ok := 0
	var connectMs []float64
	var baseVersion uint64
	for _, c := range conns {
		if !c.failed.Load() {
			ok++
			connectMs = append(connectMs, float64(c.connectAt.Milliseconds()))
			baseVersion = max(baseVersion, c.latest.Load())
		}
	}
	fmt.Printf("connected %d of %d in %v (bundle version %d)\n", ok, *n, rampTime.Round(time.Millisecond), baseVersion)

	type round struct {
		Version   uint64  `json:"version"`
		Converged int     `json:"converged"`
		Of        int     `json:"of"`
		PublishMs float64 `json:"publishCallMs"`
		Latency   pct     `json:"latencyMs"`
	}
	var results []round
	enforce := true
	for r := 0; r < *rounds; r++ {
		time.Sleep(2 * time.Second)
		t0 := time.Now()
		v, err := a.flip(enforce)
		if err == nil && v <= baseVersion {
			// Nothing changed (the rule was already in that state), so no new bundle was made. Flip the other way.
			enforce = !enforce
			v, err = a.flip(enforce)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "publish failed:", err)
			os.Exit(1)
		}
		if v <= baseVersion {
			fmt.Fprintln(os.Stderr, "publish made no new bundle, so there is nothing to measure")
			os.Exit(1)
		}
		baseVersion = v
		enforce = !enforce
		pub := time.Since(t0)
		deadline := time.Now().Add(*wait)
		for time.Now().Before(deadline) {
			done := 0
			for _, c := range conns {
				if !c.failed.Load() && c.latest.Load() >= v {
					done++
				}
			}
			if done >= ok {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		var lat []float64
		for _, c := range conns {
			if c.failed.Load() {
				continue
			}
			if at, seen := c.at(v); seen {
				lat = append(lat, float64(at.Sub(t0).Microseconds())/1000)
			}
		}
		res := round{Version: v, Converged: len(lat), Of: ok, PublishMs: float64(pub.Microseconds()) / 1000, Latency: percentiles(lat)}
		results = append(results, res)
		fmt.Printf("round %d: bundle %d reached %d of %d connections. publish call %.0f ms. from publish start: p50 %.0f ms, p99 %.0f ms, max %.0f ms\n",
			r+1, v, res.Converged, res.Of, res.PublishMs, res.Latency.P50, res.Latency.P99, res.Latency.Max)
	}
	cancel()

	if *out != "" {
		doc := map[string]any{
			"tool": "bench/swarm", "date": time.Now().UTC().Format(time.RFC3339), "connectionsRequested": *n, "connectionsOpened": ok,
			"rampSeconds": rampTime.Seconds(), "connectLatencyMs": percentiles(connectMs), "rounds": results,
			"loadGenerator": map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "cpus": runtime.NumCPU(), "go": runtime.Version()},
			"note":          *note,
			"limits": []string{
				"The load generator, the relay, policy-api, Postgres and the other services ran on one machine, so they competed for the same CPU and network.",
				"Each connection is a plain HTTP event stream, not the full SDK.",
				"Latency is measured from the moment the publish request was sent to the moment each connection read the new bundle's id line.",
				"This is a measurement of this run only. It is not a capacity figure and not a guarantee.",
			},
		}
		b, _ := json.MarshalIndent(doc, "", "  ")
		if err := os.WriteFile(*out, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("wrote", *out)
	}
}
