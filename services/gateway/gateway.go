// Package gateway is an MCP proxy. An agent points its MCP server URL at the gateway
// (https://gateway/mcp/<server-name>) and nothing else changes. The gateway checks every tools/call
// before it reaches the tool server, and scans every answer on the way back, because that is where
// indirect prompt injection hides.
//
// Only tools/call is changed. Everything else (initialize, tools/list, notifications) passes through.
// What the gateway checks is exactly what it sends on (see strict.go).
// TODO(phase-2): hide tools from tools/list when the agent could never call them.
package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tollgate/tollgate/services/evaluator"
	"github.com/tollgate/tollgate/services/relay"
)

// Name is the component name, used by tests and version output.
const Name = "services/gateway"

// JSON-RPC error codes the gateway uses.
const (
	CodeBlocked        = -32001 // a rule denied the call
	CodeNeedsApproval  = -32002 // a rule asks for a human to approve it
	CodeInternal       = -32603
	CodeInvalidRequest = -32600
)

// Limits we chose, not measured capacities.
const (
	maxRequestBytes  = 1 << 20 // 1 MB
	maxResponseBytes = 8 << 20 // 8 MB: a larger tool answer cannot be scanned, so it is refused
)

// Checker decides what happens to a call. The Go SDK client implements it.
type Checker interface {
	Check(evaluator.Call) evaluator.Result
}

// Upstream is one tool server the gateway fronts.
type Upstream struct {
	URL        string              `json:"url"`
	Headers    map[string]string   `json:"headers,omitempty"`    // sent to the tool server, such as its own API key
	ToolGroups map[string][]string `json:"toolGroups,omitempty"` // tool name -> groups, such as "destructive"
	ToolCosts  map[string]float64  `json:"toolCosts,omitempty"`  // tool name -> cost of one call, for spend budgets
}

// Server is the gateway.
type Server struct {
	Upstreams   map[string]Upstream
	AgentSecret string
	Checker     Checker
	Reporter    *Reporter // optional
	// AllowServerStream lets GET (the server to client stream) through. Messages on it are not scanned,
	// so it is off by default and the gateway answers 405, which MCP allows.
	AllowServerStream bool
	// AllowWithoutBundle lets calls through before the first bundle has arrived. Off by default: a gateway that
	// has not yet heard from the relay answers 503 instead of guarding nothing.
	AllowWithoutBundle bool
	Client             *http.Client
	Log                *slog.Logger
	// BundleVersion, if set, is shown on /healthz and used for the readiness check.
	BundleVersion func() uint64
}

// Handler returns the routes: /mcp/{server} and /healthz.
func (s *Server) Handler() http.Handler {
	if s.Client == nil {
		s.Client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second, Proxy: http.ProxyFromEnvironment}}
	}
	// Never follow a redirect: Go would send the tool server's own headers (its API key) to wherever it points.
	s.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if s.Log == nil {
		s.Log = slog.Default()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("/mcp/{server}", s.mcp)
	return mux
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	h := map[string]any{"status": "ok"}
	if s.BundleVersion != nil {
		h["bundleVersion"] = s.BundleVersion()
	}
	if s.Reporter != nil {
		h["decisionsSent"], h["decisionsDropped"] = s.Reporter.Sent(), s.Reporter.Dropped()
	}
	writeJSON(w, 200, h)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONRaw(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// rpcError builds a JSON-RPC error answer for a rule's verdict. data.reason is one of the fixed reason codes (SPEC section 5).
func rpcError(id json.RawMessage, code int, message, reason string, rules []string) []byte {
	return rpcErrorData(id, code, message, map[string]any{"reason": reason, "rules": rules, "source": "tollgate"})
}

// rpcFault builds an answer for a problem that is not a rule's verdict, such as a malformed request. It carries no
// reason code, because the reason codes are a fixed list of verdicts. data.error says what went wrong.
func rpcFault(id json.RawMessage, code int, message, kind string) []byte {
	return rpcErrorData(id, code, message, map[string]any{"error": kind, "source": "tollgate"})
}

func rpcErrorData(id json.RawMessage, code int, message string, data map[string]any) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message, "data": data}})
	return b
}

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	up, ok := s.Upstreams[r.PathValue("server")]
	if !ok {
		writeJSON(w, 404, map[string]string{"code": "NOT_FOUND", "message": "There is no tool server with that name."})
		return
	}
	id, err := identify(r, s.AgentSecret, time.Now())
	if err != nil {
		writeJSON(w, 401, map[string]string{"code": "UNAUTHENTICATED", "message": "Send a valid, current X-Tollgate-Agent, X-Tollgate-Groups, X-Tollgate-Timestamp and X-Tollgate-Signature."})
		return
	}
	if !s.AllowWithoutBundle && s.BundleVersion != nil && s.BundleVersion() == 0 {
		w.Header().Set("Retry-After", "2")
		writeJSON(w, 503, map[string]string{"code": "NOT_READY", "message": "This gateway has not received its rules yet, so it will not pass calls. Try again shortly."})
		return
	}

	switch r.Method {
	case http.MethodPost:
		s.post(w, r, up, id)
	case http.MethodGet:
		if !s.AllowServerStream {
			w.Header().Set("Allow", "POST")
			writeJSON(w, 405, map[string]string{"code": "METHOD_NOT_ALLOWED", "message": "The server stream is switched off at this gateway because its messages cannot be checked."})
			return
		}
		s.forward(w, r, up, nil, nil)
	case http.MethodDelete:
		s.forward(w, r, up, nil, nil)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeJSON(w, 405, map[string]string{"code": "METHOD_NOT_ALLOWED", "message": "Use POST."})
	}
}

func (s *Server) post(w http.ResponseWriter, r *http.Request, up Upstream, id Identity) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		writeJSON(w, 413, map[string]string{"code": "TOO_LARGE", "message": "The request is larger than 1 MB."})
		return
	}
	trimmed := bytes.TrimSpace(body)
	// A message that two parsers could read differently is refused before anything else happens.
	if err := checkStrict(trimmed); err != nil {
		writeJSONRaw(w, 400, rpcFault(nil, CodeInvalidRequest, "Tollgate refused this message: "+err.Error(), "ambiguous_message"))
		return
	}

	if len(trimmed) > 0 && trimmed[0] == '[' {
		// A batch can hide a tools/call among other messages. Refuse the ones that would.
		var batch []json.RawMessage
		if json.Unmarshal(trimmed, &batch) != nil {
			writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "The body is not valid JSON-RPC."})
			return
		}
		for _, el := range batch {
			if m, err := exactFields(el); err == nil {
				if method, _ := stringField(m, "method"); method == "tools/call" {
					writeJSONRaw(w, 200, rpcFault(nil, CodeInvalidRequest, "Tollgate does not accept tools/call inside a batch. Send each call on its own.", "batched_call"))
					return
				}
			}
		}
		s.forward(w, r, up, body, nil)
		return
	}

	top, err := exactFields(trimmed)
	if err != nil {
		writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "The body is not valid JSON-RPC."})
		return
	}
	if method, _ := stringField(top, "method"); method != "tools/call" {
		s.forward(w, r, up, body, nil)
		return
	}

	trace := callID(r)
	newBody, tool, refuse := s.guardRequest(top, up, id, trace)
	if refuse != nil {
		writeJSONRaw(w, 200, refuse)
		return
	}
	s.forward(w, r, up, newBody, &callContext{id: top["id"], tool: tool, ident: id, up: up, trace: trace})
}

// callContext is what response scanning needs to know about the call it belongs to.
type callContext struct {
	id    json.RawMessage
	tool  string
	ident Identity
	up    Upstream
	trace string
}

func decodeLoose(raw []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep 5000 and 0.1 exact until Cedar sees them
	return dec.Decode(into)
}

// guardRequest checks the arguments of a tools/call. It returns the body to forward, or an error answer to send back instead.
// The body it returns is built from the checked data, never the original bytes.
func (s *Server) guardRequest(top map[string]json.RawMessage, up Upstream, id Identity, trace string) (body []byte, tool string, refuse []byte) {
	msgID := top["id"]
	params, err := exactFields(top["params"])
	var name string
	var args map[string]any
	if err == nil {
		var ok bool
		name, ok = stringField(params, "name")
		if ok && name != "" {
			if raw, has := params["arguments"]; has && string(bytes.TrimSpace(raw)) != "null" {
				err = decodeLoose(raw, &args)
			}
		} else {
			err = fmt.Errorf("no tool name")
		}
	}
	if err != nil {
		return nil, "", rpcFault(msgID, CodeInvalidRequest, "tools/call needs a tool name and object arguments.", "invalid_call")
	}

	call := evaluator.Call{
		AgentID: id.AgentID, Groups: id.Groups, Tool: name, ToolGroups: up.ToolGroups[name],
		Phase: "request", Args: args, Cost: up.ToolCosts[name],
	}
	res, err := s.check(call)
	if err != nil {
		return nil, name, rpcError(msgID, CodeInternal, "Tollgate could not check this call, so it was not sent.", evaluator.ReasonFailClosed, nil)
	}
	s.report(call, res, trace)

	switch res.Outcome {
	case evaluator.Deny:
		return nil, name, rpcError(msgID, CodeBlocked, "Blocked by Tollgate: "+res.Reason, res.Reason, ruleNames(res))
	case evaluator.Escalate:
		return nil, name, rpcError(msgID, CodeNeedsApproval, "This call needs a human to approve it: "+res.Reason, res.Reason, ruleNames(res))
	}
	final := args
	if res.Outcome == evaluator.Redact {
		final = res.Args
	}
	out, err := withArguments(top, params, final)
	if err != nil {
		return nil, name, rpcError(msgID, CodeInternal, "Tollgate could not prepare this call, so it was not sent.", evaluator.ReasonFailClosed, nil)
	}
	return out, name, nil
}

// withArguments builds the message to send: the same fields, with the checked arguments put in.
func withArguments(top, params map[string]json.RawMessage, args map[string]any) ([]byte, error) {
	p := make(map[string]json.RawMessage, len(params)+1)
	for k, v := range params {
		p[k] = v
	}
	if args != nil {
		a, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		p["arguments"] = a
	} else {
		delete(p, "arguments")
	}
	pb, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	t := make(map[string]json.RawMessage, len(top))
	for k, v := range top {
		t[k] = v
	}
	t["params"] = pb
	return json.Marshal(t)
}

// check runs the checker. A panic in a rule must never let a call through, so it counts as a failure.
func (s *Server) check(c evaluator.Call) (res evaluator.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("the checker panicked", "panic", r)
			err = fmt.Errorf("checker panicked")
		}
	}()
	return s.Checker.Check(c), nil
}

func ruleNames(res evaluator.Result) []string {
	var out []string
	for _, d := range res.Decisions {
		if d.Mode == "enforce" && d.Outcome == res.Outcome {
			out = append(out, d.Rule)
		}
	}
	return out
}

func (s *Server) report(c evaluator.Call, res evaluator.Result, trace string) {
	if s.Reporter == nil {
		return
	}
	for _, d := range res.Decisions {
		// The tool name comes from the agent, so it is cleaned before it is stored or shown to anyone.
		s.Reporter.Record(relay.DecisionEvent{
			AgentID: scrub(c.AgentID, 200), Tool: scrub(c.Tool, 200), Phase: c.Phase, Rule: d.Rule, Version: d.Version,
			Mode: d.Mode, Outcome: d.Outcome, Reason: d.Reason, LatencyUS: d.LatencyUS, TraceID: trace,
		})
	}
}

var passHeaders = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"}
var returnHeaders = []string{"Content-Type", "Mcp-Session-Id", "Cache-Control", "Mcp-Protocol-Version"}

// forward sends the request to the tool server and relays the answer. When cc is set the answer belongs to a
// tools/call, so every part of it is scanned first, whatever its status.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, up Upstream, body []byte, cc *callContext) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, up.URL, rd)
	if err != nil {
		writeJSON(w, 502, map[string]string{"code": "BAD_GATEWAY", "message": "The tool server address is not valid."})
		return
	}
	// Only the MCP headers go on. The agent's Tollgate identity and any Authorization it sent stay here.
	for _, h := range passHeaders {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	for k, v := range up.Headers {
		req.Header.Set(k, v)
	}
	res, err := s.Client.Do(req)
	if err != nil {
		s.Log.Warn("tool server not reachable", "err", err)
		var id json.RawMessage
		if cc != nil {
			id = cc.id
		}
		writeJSONRaw(w, 200, rpcFault(id, CodeInternal, "The tool server is not reachable.", "upstream_unavailable"))
		return
	}
	defer res.Body.Close()

	for _, h := range returnHeaders {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	ct := res.Header.Get("Content-Type")
	switch {
	case cc != nil && strings.HasPrefix(ct, "text/event-stream"):
		w.WriteHeader(res.StatusCode)
		s.scanStream(w, res.Body, cc)
	case cc != nil:
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
		w.Header().Set("Content-Type", "application/json")
		if err != nil || len(raw) > maxResponseBytes {
			writeJSONRaw(w, 200, rpcError(cc.id, CodeBlocked, "The tool's answer is too large to check, so it was not returned.", evaluator.ReasonFailClosed, nil))
			return
		}
		out := s.scanMessage(raw, cc)
		if out == nil {
			out = rpcError(cc.id, CodeBlocked, "The tool's answer was blocked by Tollgate.", evaluator.ReasonFailClosed, nil)
		}
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(out)
	default:
		w.WriteHeader(res.StatusCode)
		copyFlushing(w, res.Body)
	}
}

func copyFlushing(w http.ResponseWriter, r io.Reader) {
	f, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// scanMessage checks one message from the tool server on its way to the agent. Every part that can carry data
// is scanned: a result, an error, and the params of a request or notification. A message it cannot read is
// blocked, not passed on. It returns nil when the message must be dropped.
func (s *Server) scanMessage(raw []byte, cc *callContext) []byte {
	raw = bytes.TrimSpace(raw)
	blocked := func(why string) []byte {
		return rpcError(cc.id, CodeBlocked, why, evaluator.ReasonFailClosed, nil)
	}
	if err := checkStrict(raw); err != nil {
		return blocked("The tool's answer could not be checked, so it was not returned.")
	}
	if len(raw) > 0 && raw[0] == '[' {
		var batch []json.RawMessage
		if json.Unmarshal(raw, &batch) != nil {
			return blocked("The tool's answer could not be read, so it was not returned.")
		}
		var out []json.RawMessage
		for _, el := range batch {
			if m := s.scanMessage(el, cc); m != nil {
				out = append(out, m)
			}
		}
		b, _ := json.Marshal(out)
		return b
	}
	top, err := exactFields(raw)
	if err != nil {
		return blocked("The tool's answer could not be read, so it was not returned.")
	}
	id := top["id"]
	if len(id) == 0 {
		id = cc.id
	}

	for _, key := range []string{"result", "error", "params"} {
		part, has := top[key]
		if !has || string(bytes.TrimSpace(part)) == "null" {
			continue
		}
		var data any
		if err := decodeLoose(part, &data); err != nil {
			return blocked("The tool's answer could not be read, so it was not returned.")
		}
		// Scan whatever shape it has. A bare string or list is wrapped so the same rules see it.
		m, isMap := data.(map[string]any)
		if !isMap {
			m = map[string]any{"value": data}
		}
		call := evaluator.Call{
			AgentID: cc.ident.AgentID, Groups: cc.ident.Groups, Tool: cc.tool, ToolGroups: cc.up.ToolGroups[cc.tool],
			Phase: "response", Args: m,
		}
		res, err := s.check(call)
		if err != nil {
			return rpcError(id, CodeInternal, "Tollgate could not check the tool's answer, so it was not returned.", evaluator.ReasonFailClosed, nil)
		}
		s.report(call, res, cc.trace)
		switch res.Outcome {
		case evaluator.Deny:
			if key == "params" {
				return nil // a notification or request from the server cannot be answered with an error: drop it
			}
			return rpcError(id, CodeBlocked, "The tool's answer was blocked by Tollgate: "+res.Reason, res.Reason, ruleNames(res))
		case evaluator.Escalate:
			if key == "params" {
				return nil
			}
			return rpcError(id, CodeNeedsApproval, "The tool's answer needs a human to approve it: "+res.Reason, res.Reason, ruleNames(res))
		case evaluator.Redact:
			var v any = res.Args
			if !isMap {
				v = res.Args["value"]
			}
			b, err := json.Marshal(v)
			if err != nil {
				return blocked("Tollgate could not rewrite the tool's answer, so it was not returned.")
			}
			top[key] = b
		}
	}
	out, err := json.Marshal(top)
	if err != nil {
		return blocked("Tollgate could not rewrite the tool's answer, so it was not returned.")
	}
	return out
}

// scanStream relays a text/event-stream answer event by event, scanning the data of each.
func (s *Server) scanStream(w http.ResponseWriter, body io.Reader, cc *callContext) {
	f, _ := w.(http.Flusher)
	var fields []string
	var data []string
	flush := func() {
		if len(fields) == 0 && len(data) == 0 {
			return
		}
		out := fields
		if len(data) > 0 {
			scanned := s.scanMessage([]byte(strings.Join(data, "\n")), cc)
			if scanned == nil {
				fields, data = nil, nil // dropped: nothing is written for this event
				return
			}
			out = append(append([]string{}, fields...), "data: "+strings.NewReplacer("\r", " ", "\n", " ").Replace(string(scanned)))
		}
		_, _ = io.WriteString(w, strings.Join(out, "\n")+"\n\n")
		if f != nil {
			f.Flush()
		}
		fields, data = nil, nil
	}
	rd := newLineReader(body, maxResponseBytes)
	for {
		line, err := rd.next()
		if err != nil {
			if err == errLineTooLong {
				flush()
				_, _ = io.WriteString(w, "event: message\ndata: "+string(rpcError(cc.id, CodeBlocked, "A message from the tool server was too large to check.", evaluator.ReasonFailClosed, nil))+"\n\n")
				return
			}
			flush()
			return
		}
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case strings.HasPrefix(line, ":"):
			// a comment: nothing to scan, keep the connection's rhythm
			fields = append(fields, line)
		default:
			fields = append(fields, line)
		}
	}
}

// scrub drops control characters and cuts the text to max characters.
func scrub(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) || r == utf8.RuneError || r == 0x2028 || r == 0x2029 {
			continue
		}
		if n++; n > max {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// callID marks the decisions of one tool call. It is the trace id followed by a part of its own, because agents often
// send one traceparent for a whole task, and the two versions of a rule must be compared call by call. At most 49
// characters, within the 64 the decision log keeps.
func callID(r *http.Request) string { return traceID(r) + "." + randomHex(8) }

func traceID(r *http.Request) string {
	// W3C traceparent: version-traceid-spanid-flags
	if p := strings.Split(r.Header.Get("traceparent"), "-"); len(p) == 4 && len(p[1]) == 32 && isHex(p[1]) {
		return p[1]
	}
	return randomHex(16)
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
