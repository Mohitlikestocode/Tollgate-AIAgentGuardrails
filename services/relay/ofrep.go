package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"

	"github.com/tollgate/tollgate/services/compiler"
	"github.com/tollgate/tollgate/services/evaluator"
)

// OFREP (OpenFeature Remote Evaluation Protocol) for thin clients that cannot hold a bundle. The answers come from the
// same evaluator the SDKs use (evaluator.EvaluateFlag, checked by conformance/flags.json). The relay reads the bundle
// it already holds. It does not verify the signature here, because the relay is part of the trusted side. A client that
// must not trust the relay should use an SDK, which verifies the signature itself.
//
// POST /ofrep/v1/evaluate/flags/{key}   {"context": {"targetingKey": "agent-1", "team": "support"}}
// POST /ofrep/v1/evaluate/flags         the same body, answers every flag of the environment

const maxOFREPBody = 64 * 1024

type decodedBundle struct {
	version uint64
	bundle  *compiler.Bundle
}

func (s *Server) currentBundle(env string) (*compiler.Bundle, bool, error) {
	u, ok := s.hub.Latest(env)
	if !ok {
		return nil, false, nil
	}
	if c, hit := s.ofrep.Load(env); hit && c.(decodedBundle).version == u.Version {
		return c.(decodedBundle).bundle, true, nil
	}
	var b compiler.Bundle
	if err := json.Unmarshal(u.Bundle, &b); err != nil {
		return nil, true, err
	}
	s.ofrep.Store(env, decodedBundle{u.Version, &b})
	return &b, true, nil
}

type ofrepRequest struct {
	Context map[string]any `json:"context"`
}

// contextOf splits an OFREP context into the targeting key and the attributes, which are compared as text.
func contextOf(c map[string]any) (string, map[string]string, bool) {
	attrs := make(map[string]string, len(c))
	tk := ""
	for k, v := range c {
		var text string
		switch x := v.(type) {
		case string:
			text = x
		case bool:
			text = strconv.FormatBool(x)
		case float64:
			text = strconv.FormatFloat(x, 'f', -1, 64)
		default:
			continue // objects and lists are not compared
		}
		if k == "targetingKey" {
			tk = text
			continue
		}
		attrs[k] = text
	}
	return tk, attrs, true
}

func ofrepBody(r *http.Request) (ofrepRequest, error) {
	var req ofrepRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxOFREPBody+1))
	if err != nil || len(raw) > maxOFREPBody {
		return req, fmt.Errorf("the request body is missing or too large")
	}
	if len(raw) == 0 {
		return req, nil
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return req, fmt.Errorf("the body is not valid JSON")
	}
	return req, nil
}

func flagAnswer(res evaluator.FlagResult) (int, map[string]any) {
	if res.ErrorCode != "" {
		status := http.StatusBadRequest
		details := "The flag could not be evaluated."
		if res.ErrorCode == evaluator.ErrFlagNotFound {
			status, details = http.StatusNotFound, "There is no flag with this key in this environment."
		}
		return status, map[string]any{"key": res.Key, "errorCode": res.ErrorCode, "errorDetails": details}
	}
	return http.StatusOK, map[string]any{
		"key": res.Key, "value": res.Value, "reason": res.Reason, "variant": res.Variant,
		"metadata": map[string]any{"version": res.Version},
	}
}

func (s *Server) ofrepFlag(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	key := r.PathValue("key")
	req, err := ofrepBody(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"key": key, "errorCode": "PARSE_ERROR", "errorDetails": err.Error()})
		return
	}
	b, held, err := s.currentBundle(p.EnvironmentID)
	if err != nil {
		writeJSON(w, 500, map[string]any{"key": key, "errorCode": "GENERAL", "errorDetails": "The bundle could not be read."})
		return
	}
	if !held {
		writeJSON(w, 404, map[string]any{"key": key, "errorCode": evaluator.ErrFlagNotFound, "errorDetails": "Nothing has been published to this environment yet."})
		return
	}
	tk, attrs, _ := contextOf(req.Context)
	status, body := flagAnswer(evaluator.EvaluateFlag(b, key, tk, attrs))
	writeJSON(w, status, body)
}

func (s *Server) ofrepAll(w http.ResponseWriter, r *http.Request) {
	p, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	req, err := ofrepBody(r)
	if err != nil {
		writeJSON(w, 400, map[string]any{"errorCode": "PARSE_ERROR", "errorDetails": err.Error()})
		return
	}
	b, held, err := s.currentBundle(p.EnvironmentID)
	if err != nil {
		writeJSON(w, 500, map[string]any{"errorCode": "GENERAL", "errorDetails": "The bundle could not be read."})
		return
	}
	flags := []map[string]any{}
	if held {
		tk, attrs, _ := contextOf(req.Context)
		keys := make([]string, 0, len(b.Items))
		for _, it := range b.Items {
			keys = append(keys, it.Key)
		}
		sort.Strings(keys)
		for _, k := range keys {
			res := evaluator.EvaluateFlag(b, k, tk, attrs)
			if res.ErrorCode == evaluator.ErrFlagNotFound {
				continue // not a flag: other guardrails are not listed
			}
			_, body := flagAnswer(res)
			flags = append(flags, body)
		}
	}
	writeJSON(w, 200, map[string]any{"flags": flags})
}
