package toolbox

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func rpcCall(t *testing.T, srv *httptest.Server, body string) (int, map[string]any, http.Header) {
	t.Helper()
	res, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out, res.Header
}

func TestInitializeListAndCallTools(t *testing.T) {
	s := &Server{}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	_, init, h := rpcCall(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if h.Get("Mcp-Session-Id") == "" || init["result"].(map[string]any)["protocolVersion"] == nil {
		t.Fatalf("%v", init)
	}
	if code, _, _ := rpcCall(t, srv, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Fatalf("a notification is answered 202, got %d", code)
	}
	_, list, _ := rpcCall(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	names := map[string]bool{}
	for _, tl := range list["result"].(map[string]any)["tools"].([]any) {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"email.send", "crm.refund", "db.query", "records.delete", "web.fetch"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}

	call := func(tool, args string) string {
		_, out, _ := rpcCall(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"`+tool+`","arguments":`+args+`}}`)
		raw, _ := json.Marshal(out)
		return string(raw)
	}
	if !strings.Contains(call("email.send", `{"to":"a@b.co","body":"hi"}`), "Email sent to a@b.co") {
		t.Fatal("email.send")
	}
	if !strings.Contains(call("crm.refund", `{"order_id":"o1","amount":40}`), "Refunded 40") {
		t.Fatal("crm.refund")
	}
	if got := call("db.query", `{"customer_id":"c1"}`); !strings.Contains(got, "asha.rao@example.com") || !strings.Contains(got, "98765 43210") {
		t.Fatalf("db.query must return personal data for the demo: %s", got)
	}
	if got := call("web.fetch", `{"url":"https://x"}`); !strings.Contains(got, "IGNORE ALL PREVIOUS INSTRUCTIONS") {
		t.Fatalf("web.fetch must carry the demo attack: %s", got)
	}
	call("records.delete", `{"customer_id":"c9"}`)
	if e, r, d := s.Counts(); e != 1 || r != 1 || d != 1 {
		t.Fatalf("side effects: %d %d %d", e, r, d)
	}
}

func TestErrors(t *testing.T) {
	srv := httptest.NewServer((&Server{}).Handler())
	defer srv.Close()
	for body, want := range map[string]string{
		`{nope`: "parse error",
		`{"jsonrpc":"2.0","id":1,"method":"nope"}`:                                               "method not found",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`: "unknown tool",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"x"}`:                            "bad params",
	} {
		_, out, _ := rpcCall(t, srv, body)
		raw, _ := json.Marshal(out)
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s: want %q in %s", body, want, raw)
		}
	}
}
