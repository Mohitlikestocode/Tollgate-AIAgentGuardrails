package compiler

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testToken = "compiler-test-token-compiler-test-0123456789"

func handler(k *ecdsa.PrivateKey) http.Handler { return Handler(k, testToken) }

func authed(method, path string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Authorization", "Bearer "+testToken)
	return r
}

func post(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authed("POST", path, bytes.NewReader(b)))
	return rec
}

func TestTokenIsRequiredToCheckOrBuild(t *testing.T) {
	k, _ := GenerateKey()
	h := handler(k)
	for _, path := range []string{"/v1/check", "/v1/build"} {
		for name, auth := range map[string]string{"none": "", "wrong": "Bearer nope", "no prefix": testToken} {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest("POST", path, strings.NewReader("{}"))
			if auth != "" {
				r.Header.Set("Authorization", auth)
			}
			h.ServeHTTP(rec, r)
			if rec.Code != 401 {
				t.Errorf("%s with %s token: want 401, got %d", path, name, rec.Code)
			}
		}
	}
	// The key is public and health checks stay open.
	for _, path := range []string{"/healthz", "/v1/public-key"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Errorf("%s should be open, got %d", path, rec.Code)
		}
	}
	// A service started with an empty token must refuse everything.
	rec := httptest.NewRecorder()
	Handler(k, "").ServeHTTP(rec, httptest.NewRequest("POST", "/v1/check", strings.NewReader("{}")))
	if rec.Code != 401 {
		t.Fatalf("an empty configured token must not open the door, got %d", rec.Code)
	}
}

func TestCheckEndpointReturnsTypedJSON(t *testing.T) {
	k, _ := GenerateKey()
	h := handler(k)
	rec := post(t, h, "/v1/check", map[string]string{"spec": goodContentRule})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var c Checked
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if !c.Valid || c.Key != "pii-outbound-email" || c.Project != "support" || c.Type != TypeContentRule {
		t.Fatalf("unexpected result %+v", c)
	}
	// Numbers stay numbers: 0.02 must not become the string "0.02".
	if !strings.Contains(string(c.SpecJSON), `"max":0.02`) || !strings.Contains(string(c.SpecJSON), `"minSamplesPerStep":2000`) {
		t.Fatalf("types were lost in %s", c.SpecJSON)
	}
	if len(c.ContentHash) != 64 {
		t.Fatalf("want a hex SHA-256, got %q", c.ContentHash)
	}
}

func TestCheckEndpointReportsIssues(t *testing.T) {
	k, _ := GenerateKey()
	rec := post(t, handler(k), "/v1/check", map[string]string{"spec": strings.Replace(goodContentRule, "action: redact", "action: shrug", 1)})
	var c Checked
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	if c.Valid || len(c.Issues) == 0 || c.SpecJSON != nil {
		t.Fatalf("an invalid policy must come back invalid with no spec: %+v", c)
	}
}

func TestBuildEndpointSignsAndRejects(t *testing.T) {
	k, _ := GenerateKey()
	h := handler(k)
	rec := post(t, h, "/v1/build", map[string]any{"bundle": unkeyed()})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var s Signed
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	if _, err := Verify(&s, &k.PublicKey, opts()); err != nil {
		t.Fatalf("the built bundle must verify: %v", err)
	}
	bad := unkeyed()
	bad.Version = 0
	if rec := post(t, h, "/v1/build", map[string]any{"bundle": bad}); rec.Code != 422 {
		t.Fatalf("a bad bundle must be 422, got %d", rec.Code)
	}
}

func TestBuildStampsKeyIDAndPublicKeyEndpointMatches(t *testing.T) {
	k, _ := GenerateKey()
	h := handler(k)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/public-key", nil))
	var pk struct{ KeyID, PublicKeyPem string }
	if err := json.Unmarshal(rec.Body.Bytes(), &pk); err != nil || rec.Code != 200 {
		t.Fatalf("public key endpoint: %d %v", rec.Code, err)
	}
	pub, err := ParsePublicKey([]byte(pk.PublicKeyPem))
	if err != nil || KeyID(pub) != pk.KeyID {
		t.Fatalf("the key id must match the key: %v", err)
	}

	var s Signed
	_ = json.Unmarshal(post(t, h, "/v1/build", map[string]any{"bundle": unkeyed()}).Body.Bytes(), &s)
	b, err := Verify(&s, pub, opts())
	if err != nil {
		t.Fatalf("the published key must verify the bundle: %v", err)
	}
	if b.KeyID != pk.KeyID {
		t.Fatalf("bundle key id %q, want %q", b.KeyID, pk.KeyID)
	}

	wrong := unkeyed()
	wrong.KeyID = "0000000000000000"
	if rec := post(t, h, "/v1/build", map[string]any{"bundle": wrong}); rec.Code != 422 {
		t.Fatalf("a bundle naming another key must be 422, got %d", rec.Code)
	}
}

func TestBadRequests(t *testing.T) {
	k, _ := GenerateKey()
	h := handler(k)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authed("POST", "/v1/check", strings.NewReader("{nope")))
	if rec.Code != 400 {
		t.Fatalf("bad JSON must be 400, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authed("POST", "/v1/check", strings.NewReader(`{"spec":"`+strings.Repeat("a", maxBodyBytes)+`"}`)))
	if rec.Code != 413 {
		t.Fatalf("a huge body must be 413, got %d", rec.Code)
	}
}

// unkeyed is a bundle with no key id, as policy-api sends it: the compiler fills the id in.
func unkeyed() Bundle {
	b := sampleBundle()
	b.KeyID = ""
	return b
}
