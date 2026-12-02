package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"unicode/utf8"
)

// Limits on what a gateway may send in one request. They stop a bad client from filling the log
// or the relay's memory. They are limits we chose, not measured capacities.
const (
	MaxDecisionBatch = 500
	maxDecisionBody  = 1 << 20 // 1 MB
	maxClockSkew     = 24 * time.Hour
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
	for i, e := range in.Decisions {
		if err := validateDecision(e); err != nil {
			writeJSON(w, 400, map[string]string{"code": "INVALID_REQUEST", "message": fmt.Sprintf("decision %d: %v", i, err)})
			return
		}
	}
	now := time.Now()
	if err := s.Sink.InsertDecisions(r.Context(), p, in.Decisions, now); err != nil {
		s.cfg.Logger.Error("storing decisions failed", "err", err)
		w.Header().Set("Retry-After", "5")
		writeJSON(w, 503, map[string]string{"code": "UNAVAILABLE", "message": "Could not store decisions right now. Keep them and retry."})
		return
	}
	writeJSON(w, 202, map[string]int{"accepted": len(in.Decisions)})
}

// eventTime picks the time to store: the sender's if it is believable, otherwise ours.
// A gateway that was offline for a while sends old events with their real times.
func eventTime(e DecisionEvent, now time.Time) time.Time {
	if e.Time == nil {
		return now
	}
	d := now.Sub(*e.Time)
	if d > maxClockSkew || d < -time.Minute {
		return now
	}
	return *e.Time
}
