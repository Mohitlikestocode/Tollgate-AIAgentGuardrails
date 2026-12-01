package compiler

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Checked is what the compiler tells the control plane about one policy document.
// policy-api stores SpecJSON, so there is one parser for policies and it lives here.
type Checked struct {
	Valid       bool            `json:"valid"`
	Issues      []Issue         `json:"issues"`
	Key         string          `json:"key,omitempty"`
	Project     string          `json:"project,omitempty"`
	Type        string          `json:"type,omitempty"`
	ContentHash string          `json:"contentHash,omitempty"`
	SpecJSON    json.RawMessage `json:"specJson,omitempty"`
}

// Check validates a document and, when it is valid, returns its fields and canonical JSON.
func Check(doc []byte) Checked {
	g, issues := ValidateDoc(doc)
	if issues == nil {
		issues = []Issue{}
	}
	out := Checked{Valid: !HasErrors(issues), Issues: issues}
	if !out.Valid || g == nil {
		return out
	}
	js, err := json.Marshal(g)
	if err != nil {
		out.Valid = false
		out.Issues = append(out.Issues, Issue{Severity: SeverityError, Message: "could not encode the policy"})
		return out
	}
	sum := sha256.Sum256(doc)
	out.Key, out.Project, out.Type = g.Metadata.Key, g.Metadata.Project, g.Spec.Type
	out.ContentHash = hex.EncodeToString(sum[:])
	out.SpecJSON = js
	return out
}

// Handler serves the compiler over HTTP and JSON. Only policy-api should reach it.
// TODO(phase-1): move to gRPC when generated proto code is in place (ADR 0010).
//
//	POST /v1/check  {"spec": "<yaml>"}                  -> Checked
//	POST /v1/build  {"bundle": Bundle}                  -> Signed
func Handler(key *ecdsa.PrivateKey) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { write(w, 200, map[string]string{"status": "ok"}) })

	mux.HandleFunc("POST /v1/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Spec string `json:"spec"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		write(w, 200, Check([]byte(in.Spec)))
	})

	mux.HandleFunc("POST /v1/build", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Bundle Bundle `json:"bundle"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		s, err := Build(in.Bundle, key)
		if err != nil {
			write(w, 422, map[string]string{"message": err.Error()})
			return
		}
		write(w, 200, s)
	})
	return mux
}

// maxBodyBytes caps any request to the compiler. A policy is at most MaxDocBytes.
const maxBodyBytes = 2 * 1024 * 1024

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err == nil {
		err = json.Unmarshal(body, into)
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			write(w, 413, map[string]string{"message": "request is too large"})
		} else {
			write(w, 400, map[string]string{"message": "request is not valid JSON"})
		}
		return false
	}
	return true
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
