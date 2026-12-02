package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits on what a gateway may send in one request. They stop a bad client from filling the log
// or the relay's memory. They are limits we chose, not measured capacities.
const (
	MaxDecisionBatch = 500
	maxDecisionBody  = 1 << 20 // 1 MB
)

var (
	phases   = map[string]bool{"request": true, "response": true}
	modes    = map[string]bool{"enforce": true, "shadow": true}
	outcomes = map[string]bool{"allow": true, "deny": true, "redact": true, "escalate": true}
)

func tooLong(s string, n int) bool { return utf8.RuneCountInString(s) > n }

// validateDecision checks one event against the same rules as the database, so a bad one is refused with a clear message.
func validateDecision(e DecisionEvent) error {
	switch {
	case e.AgentID == "" || tooLong(e.AgentID, 200):
		return errors.New("agentId must be 1 to 200 characters")
	case e.Tool == "" || tooLong(e.Tool, 200):
		return errors.New("tool must be 1 to 200 characters")
	case !phases[e.Phase]:
		return errors.New("phase must be request or response")
	case e.Rule == "" || tooLong(e.Rule, 500):
		return errors.New("rule must be 1 to 500 characters")
	case e.Version < 0:
		return errors.New("version cannot be negative")
	case !modes[e.Mode]:
		return errors.New("mode must be enforce or shadow")
	case !outcomes[e.Outcome]:
		return errors.New("outcome must be allow, deny, redact or escalate")
	case tooLong(e.Reason, 100):
		return errors.New("reason is too long")
	case e.LatencyUS < 0:
		return errors.New("latencyUs cannot be negative")
	case tooLong(e.TraceID, 64):
		return errors.New("traceId is too long")
	}
	return nil
}

// cleanText removes control characters (including NUL, which Postgres refuses in text) and invalid UTF-8, and cuts
// the text to max characters. Agent names and tool names come from outside, so they are never trusted as they arrive.
func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || r == 0x2028 || r == 0x2029 {
			continue
		}
		if n++; n > max {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sanitizeDecision(e DecisionEvent) DecisionEvent {
	e.AgentID, e.Tool = cleanText(e.AgentID, 200), cleanText(e.Tool, 200)
	e.Rule, e.Reason, e.TraceID = cleanText(e.Rule, 500), cleanText(e.Reason, 100), cleanText(e.TraceID, 64)
	return e
}

func (s *Server) decisions(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	if s.Sink == nil {
		writeJSON(w, 501, map[string]string{"code": "NOT_IMPLEMENTED", "message": "This relay does not accept decisions."})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxDecisionBody))
	if err != nil {
		writeJSON(w, 413, map[string]string{"code": "TOO_LARGE", "message": "The request is larger than 1 MB. Send smaller batches."})
		return
	}
	var in struct {
		Decisions []DecisionEvent `json:"decisions"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": `Send {"decisions": [ ... ]}. ` + err.Error()})
		return
	}
	if len(in.Decisions) == 0 || len(in.Decisions) > MaxDecisionBatch {
		writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": fmt.Sprintf("Send 1 to %d decisions per request.", MaxDecisionBatch)})
		return
	}

	// One bad event must not cost the good ones: clean each, keep the valid, and say how many were refused.
	valid := make([]DecisionEvent, 0, len(in.Decisions))
	var firstProblem string
	for i, e := range in.Decisions {
		e = sanitizeDecision(e)
		if err := validateDecision(e); err != nil {
			if firstProblem == "" {
				firstProblem = fmt.Sprintf("decision %d: %v", i, err)
			}
			continue
		}
		valid = append(valid, e)
	}
	if len(valid) == 0 {
		writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": "No valid decisions in the request. " + firstProblem})
		return
	}
	// The relay's clock stamps the rows. A sender cannot backdate its own events.
	if err := s.Sink.InsertDecisions(r.Context(), p, valid, time.Now()); err != nil {
		s.cfg.Logger.Error("storing decisions failed", "err", err)
		s.decisionBatchesFailed.Add(1)
		w.Header().Set("Retry-After", "5")
		writeJSON(w, 503, map[string]string{"code": "UNAVAILABLE", "message": "Could not store decisions right now. Keep them and retry."})
		return
	}
	s.decisionsAccepted.Add(int64(len(valid)))
	s.decisionsRejected.Add(int64(len(in.Decisions) - len(valid)))
	writeJSON(w, 202, map[string]int{"accepted": len(valid), "rejected": len(in.Decisions) - len(valid)})
}

// SanitizeDecision is the same cleaning the relay applies on ingest. The decision sink applies it again to what it
// reads from the queue, because it must not trust the queue's contents either.
func SanitizeDecision(e DecisionEvent) DecisionEvent { return sanitizeDecision(e) }

// ValidateDecision reports why a decision is not acceptable, or nil.
func ValidateDecision(e DecisionEvent) error { return validateDecision(e) }
