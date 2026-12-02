package canaryjudge

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// MinTokenLength is the shortest bearer token the service accepts at start.
const MinTokenLength = 32

// maxBody caps a request. 5000 latencies per group is about 200 KB, so this leaves a lot of room.
const maxBody = 8 << 20

// Handler serves the judge over HTTP and JSON. Only the controller should reach it.
//
//	GET  /healthz     open
//	POST /v1/judge    Request -> Response. Needs the bearer token.
func Handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { write(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("POST /v1/judge", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				write(w, 413, map[string]string{"message": "request is too large"})
			} else {
				write(w, 400, map[string]string{"message": "could not read the request"})
			}
			return
		}
		var req Request
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			write(w, 400, map[string]string{"message": "request is not valid JSON for the judge: " + err.Error()})
			return
		}
		resp, err := Judge(req)
		if err != nil {
			// A request the judge cannot make sense of is refused. It is never answered with a pass.
			write(w, 422, map[string]string{"message": err.Error()})
			return
		}
		write(w, 200, resp)
	})
	return requireToken(mux, token)
}

func requireToken(next http.Handler, token string) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		got := sha256.Sum256([]byte(strings.TrimPrefix(auth, "Bearer ")))
		if token == "" || !strings.HasPrefix(auth, "Bearer ") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			write(w, 401, map[string]string{"message": "missing or wrong judge token"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
