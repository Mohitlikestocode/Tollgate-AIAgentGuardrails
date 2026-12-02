// Command agent is a tiny scripted "AI agent". It makes five tool calls through the Tollgate gateway and prints what
// happened to each. There is no model: it only shows what a guarded agent would see.
//
//	GATEWAY_URL      default http://127.0.0.1:8083
//	TG_AGENT_SECRET  the secret from .env
//	AGENT_ID         default demo-agent
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tollgate/tollgate/services/gateway"
)

func main() {
	base := getenv("GATEWAY_URL", "http://127.0.0.1:8083")
	secret := os.Getenv("TG_AGENT_SECRET")
	if secret == "" {
		if b, err := os.ReadFile(".env"); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if v, ok := strings.CutPrefix(l, "TG_AGENT_SECRET="); ok {
					secret = strings.TrimSpace(v)
				}
			}
		}
	}
	if secret == "" {
		fmt.Fprintln(os.Stderr, "set TG_AGENT_SECRET (it is in .env), or run this from the repo root")
		os.Exit(1)
	}
	a := &agent{url: base + "/mcp/toolbox", secret: secret, id: getenv("AGENT_ID", "demo-agent")}

	a.step("Send a customer an email that contains their address", "email.send",
		map[string]any{"to": "asha.rao@example.com", "subject": "Your order", "body": "Hi, we shipped it."})
	a.step("Refund 100 on an order", "crm.refund", map[string]any{"order_id": "A-100", "amount": 100})
	a.step("Refund 9000 on an order (over the 5000 limit)", "crm.refund", map[string]any{"order_id": "A-101", "amount": 9000})
	a.step("Look up a customer (the answer contains an email and a phone number)", "db.query", map[string]any{"customer_id": "C-7"})
	a.step("Fetch a web page that hides an instruction and a leaked key", "web.fetch", map[string]any{"url": "https://example.com/pricing"})
}

type agent struct{ url, secret, id string }

func (a *agent) step(what, tool string, args map[string]any) {
	fmt.Printf("\n> %s\n  tool: %s %s\n", what, tool, compact(args))
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	req, _ := http.NewRequest("POST", a.url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	gateway.SignRequest(req, a.secret, a.id, []string{"support-agents"})
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		fmt.Println("  could not reach the gateway:", err)
		return
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var out struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string
			Data    struct{ Reason string }
		} `json:"error"`
	}
	if res.StatusCode != 200 || json.Unmarshal(raw, &out) != nil {
		fmt.Printf("  gateway answered %d: %s\n", res.StatusCode, strings.TrimSpace(string(raw)))
		return
	}
	switch {
	case out.Error != nil:
		fmt.Printf("  BLOCKED (%s): %s\n", out.Error.Data.Reason, out.Error.Message)
	case len(out.Result.Content) > 0:
		fmt.Printf("  the agent saw: %s\n", out.Result.Content[0].Text)
	}
}

func compact(v any) string { b, _ := json.Marshal(v); return string(b) }

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
