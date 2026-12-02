// Package gateway is an MCP proxy. An agent points its MCP server URL at the gateway
// (https://gateway/mcp/<server-name>) and nothing else changes. The gateway checks every tools/call
// before it reaches the tool server, and scans the answer on the way back, because that is where
// indirect prompt injection hides.
//
// Only tools/call is changed. Everything else (initialize, tools/list, notifications) passes through.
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
	Client            *http.Client
	Log               *slog.Logger
	// BundleVersion, if set, is shown on /healthz.
	BundleVersion func() uint64
}

// Handler returns the routes: /mcp/{server} and /healthz.
func (s *Server) Handler() http.Handler {
	if s.Client == nil {
		s.Client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second, Proxy: http.ProxyFromEnvironment}}
	}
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

type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// rpcError builds a JSON-RPC error answer. data.reason carries the fixed reason code (SPEC section 5).
func rpcError(id json.RawMessage, code int, message, reason string, rules []string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message, "data": map[string]any{"reason": reason, "rules": rules, "source": "tollgate"}},
	})
	return b
}

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	up, ok := s.Upstreams[r.PathValue("server")]
	if !ok {
		writeJSON(w, 404, map[string]string{"code": "NOT_FOUND", "message": "There is no tool server with that name."})
		return
	}
	id, err := identify(r, s.AgentSecret)
	if err != nil {
		writeJSON(w, 401, map[string]string{"code": "UNAUTHENTICATED", "message": "Send X-Tollgate-Agent, X-Tollgate-Groups and a valid X-Tollgate-Signature."})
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
	if len(trimmed) > 0 && trimmed[0] == '[' {
		// A batch can hide a tools/call among other messages. Refuse the ones that would.
		var batch []rpcMessage
		if json.Unmarshal(trimmed, &batch) != nil {
			writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "The body is not valid JSON-RPC."})
			return
		}
		for _, m := range batch {
			if m.Method == "tools/call" {
				writeJSONRaw(w, 200, rpcError(nil, CodeInvalidRequest, "Tollgate does not accept tools/call inside a batch. Send each call on its own.", "INVALID_REQUEST", nil))
				return
			}
		}
		s.forward(w, r, up, body, nil)
		return
	}

	var msg rpcMessage
	if err := json.Unmarshal(trimmed, &msg); err != nil {
		writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "The body is not valid JSON-RPC."})
		return
	}
	if msg.Method != "tools/call" {
		s.forward(w, r, up, body, nil)
		return
	}

	trace := traceID(r)
	newBody, tool, refuse := s.guardRequest(msg, trimmed, up, id, trace)
	if refuse != nil {
		writeJSONRaw(w, 200, refuse)
		return
	}
	s.forward(w, r, up, newBody, &callContext{id: msg.ID, tool: tool, ident: id, up: up, trace: trace})
}

func writeJSONRaw(w http.ResponseWriter, status int, b []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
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
func (s *Server) guardRequest(msg rpcMessage, raw []byte, up Upstream, id Identity, trace string) (body []byte, tool string, refuse []byte) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := decodeLoose(msg.Params, &p); err != nil || p.Name == "" {
		return nil, "", rpcError(msg.ID, CodeInvalidRequest, "tools/call needs a tool name.", "INVALID_REQUEST", nil)
	}
	call := evaluator.Call{
		AgentID: id.AgentID, Groups: id.Groups, Tool: p.Name, ToolGroups: up.ToolGroups[p.Name],
		Phase: "request", Args: p.Arguments, Cost: up.ToolCosts[p.Name],
	}
	res, err := s.check(call)
	if err != nil {
		return nil, p.Name, rpcError(msg.ID, CodeInternal, "Tollgate could not check this call, so it was not sent.", evaluator.ReasonFailClosed, nil)
	}
	s.report(call, res, trace)

	switch res.Outcome {
	case evaluator.Deny:
		return nil, p.Name, rpcError(msg.ID, CodeBlocked, "Blocked by Tollgate: "+res.Reason, res.Reason, ruleNames(res))
	case evaluator.Escalate:
		return nil, p.Name, rpcError(msg.ID, CodeNeedsApproval, "This call needs a human to approve it: "+res.Reason, res.Reason, ruleNames(res))
	case evaluator.Redact:
		rewritten, err := withArguments(raw, res.Args)
		if err != nil {
			return nil, p.Name, rpcError(msg.ID, CodeInternal, "Tollgate could not rewrite this call, so it was not sent.", evaluator.ReasonFailClosed, nil)
		}
		return rewritten, p.Name, nil
	}
	return raw, p.Name, nil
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

// withArguments puts new arguments into a tools/call body and leaves everything else as it was.
func withArguments(raw []byte, args map[string]any) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(top["params"], &params); err != nil {
		return nil, err
	}
	a, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	params["arguments"] = a
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	top["params"] = p
	return json.Marshal(top)
}

func (s *Server) report(c evaluator.Call, res evaluator.Result, trace string) {
	if s.Reporter == nil {
		return
	}
	for _, d := range res.Decisions {
		s.Reporter.Record(relay.DecisionEvent{
			AgentID: c.AgentID, Tool: c.Tool, Phase: c.Phase, Rule: d.Rule, Version: d.Version,
			Mode: d.Mode, Outcome: d.Outcome, Reason: d.Reason, LatencyUS: d.LatencyUS, TraceID: trace,
		})
	}
}

var passHeaders = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"}
var returnHeaders = []string{"Content-Type", "Mcp-Session-Id", "Cache-Control", "Mcp-Protocol-Version"}

// forward sends the request to the tool server and relays the answer. When cc is set the answer is
// the result of a tools/call, so it is scanned first.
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
		writeJSONRaw(w, 200, rpcError(id, CodeInternal, "The tool server is not reachable.", "UPSTREAM_UNAVAILABLE", nil))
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
	case cc != nil && res.StatusCode == http.StatusOK:
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
		if err != nil || len(raw) > maxResponseBytes {
			w.Header().Set("Content-Type", "application/json")
			writeJSONRaw(w, 200, rpcError(cc.id, CodeBlocked, "The tool's answer is too large to check, so it was not returned.", evaluator.ReasonFailClosed, nil))
			return
		}
		out := s.scanMessage(raw, cc)
		w.Header().Set("Content-Type", "application/json")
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

// scanMessage checks one JSON-RPC message from the tool server. Only the answer to our own call is touched.
func (s *Server) scanMessage(raw []byte, cc *callContext) []byte {
	var msg rpcMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &msg); err != nil || len(msg.Result) == 0 || !sameID(msg.ID, cc.id) {
		return raw // not the answer to this call: notifications, progress, errors
	}
	var result map[string]any
	if err := decodeLoose(msg.Result, &result); err != nil {
		return rpcError(cc.id, CodeBlocked, "The tool's answer could not be read, so it was not returned.", evaluator.ReasonFailClosed, nil)
	}
	call := evaluator.Call{
		AgentID: cc.ident.AgentID, Groups: cc.ident.Groups, Tool: cc.tool, ToolGroups: cc.up.ToolGroups[cc.tool],
		Phase: "response", Args: result,
	}
	res, err := s.check(call)
	if err != nil {
		return rpcError(cc.id, CodeInternal, "Tollgate could not check the tool's answer, so it was not returned.", evaluator.ReasonFailClosed, nil)
	}
	s.report(call, res, cc.trace)
	switch res.Outcome {
	case evaluator.Deny:
		return rpcError(cc.id, CodeBlocked, "The tool's answer was blocked by Tollgate: "+res.Reason, res.Reason, ruleNames(res))
	case evaluator.Escalate:
		return rpcError(cc.id, CodeNeedsApproval, "The tool's answer needs a human to approve it: "+res.Reason, res.Reason, ruleNames(res))
	case evaluator.Redact:
		var top map[string]json.RawMessage
		if json.Unmarshal(bytes.TrimSpace(raw), &top) != nil {
			return rpcError(cc.id, CodeInternal, "Tollgate could not rewrite the tool's answer.", evaluator.ReasonFailClosed, nil)
		}
		top["result"], _ = json.Marshal(res.Args)
		out, err := json.Marshal(top)
		if err != nil {
			return rpcError(cc.id, CodeInternal, "Tollgate could not rewrite the tool's answer.", evaluator.ReasonFailClosed, nil)
		}
		return out
	}
	return raw
}

func sameID(a, b json.RawMessage) bool {
	return len(a) > 0 && bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
}

// scanStream relays a text/event-stream answer event by event, scanning the data of each.
func (s *Server) scanStream(w http.ResponseWriter, body io.Reader, cc *callContext) {
	f, _ := w.(http.Flusher)
	var lines []string
	var data []string
	flush := func() {
		if len(lines) == 0 && len(data) == 0 {
			return
		}
		out := lines
		if len(data) > 0 {
			scanned := s.scanMessage([]byte(strings.Join(data, "\n")), cc)
			out = append(append([]string{}, lines...), "data: "+strings.ReplaceAll(string(scanned), "\n", " "))
		}
		_, _ = io.WriteString(w, strings.Join(out, "\n")+"\n\n")
		if f != nil {
			f.Flush()
		}
		lines, data = nil, nil
	}
	buf := make([]byte, 0, 64*1024)
	rd := newLineReader(body, maxResponseBytes)
	for {
		line, err := rd.next(buf)
		if err != nil {
			if err == errLineTooLong {
				_, _ = io.WriteString(w, "event: message\ndata: "+string(rpcError(cc.id, CodeBlocked, "A message from the tool server was too large to check.", evaluator.ReasonFailClosed, nil))+"\n\n")
			}
			flush()
			return
		}
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		default:
			lines = append(lines, line)
		}
	}
}

func traceID(r *http.Request) string {
	// W3C traceparent: version-traceid-spanid-flags
	if p := strings.Split(r.Header.Get("traceparent"), "-"); len(p) == 4 && len(p[1]) == 32 {
		return p[1]
	}
	return randomHex(16)
}
