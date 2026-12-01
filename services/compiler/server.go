package compiler

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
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
//	GET  /healthz, GET /v1/public-key                   open (the key is public)
//	POST /v1/check  {"spec": "<yaml>"}                  -> Checked   needs the bearer token
//	POST /v1/build  {"bundle": Bundle}                  -> Signed    needs the bearer token
//
// /v1/build signs whatever tenant and environment it is given, so only policy-api may call it.
// The token is the lock on that door. Bind the service to a private network as well.
func Handler(key *ecdsa.PrivateKey, token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { write(w, 200, map[string]string{"status": "ok"}) })

	// Clients pin this key. KeyID is stamped into every bundle so a key change is visible.
	keyID := KeyID(&key.PublicKey)
	mux.HandleFunc("GET /v1/public-key", func(w http.ResponseWriter, _ *http.Request) {
		pem, err := EncodePublicKey(&key.PublicKey)
		if err != nil {
			write(w, 500, map[string]string{"message": "could not encode the public key"})
			return
		}
		write(w, 200, map[string]string{"keyId": keyID, "publicKeyPem": string(pem)})
	})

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
		if in.Bundle.KeyID != "" && in.Bundle.KeyID != keyID {
			write(w, 422, map[string]string{"message": "the bundle names a different signing key than this compiler holds"})
			return
		}
		in.Bundle.KeyID = keyID
		s, err := Build(in.Bundle, key)
		if err != nil {
			write(w, 422, map[string]string{"message": err.Error()})
			return
		}
		write(w, 200, s)
	})
	return requireToken(mux, token)
}

// requireToken guards every route except the two open ones.
func requireToken(next http.Handler, token string) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/v1/public-key" {
			next.ServeHTTP(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		got := sha256.Sum256([]byte(strings.TrimPrefix(auth, "Bearer ")))
		if token == "" || !strings.HasPrefix(auth, "Bearer ") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			write(w, 401, map[string]string{"message": "missing or wrong compiler token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// MinTokenLength is the shortest compiler token the service accepts at start.
const MinTokenLength = 32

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
