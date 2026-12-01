package compiler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func post(t *testing.T, h http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", path, bytes.NewReader(b)))
	return rec
}

func TestCheckEndpointReturnsTypedJSON(t *testing.T) {
	k, _ := GenerateKey()
	h := Handler(k)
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
	rec := post(t, Handler(k), "/v1/check", map[string]string{"spec": strings.Replace(goodContentRule, "action: redact", "action: shrug", 1)})
	var c Checked
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	if c.Valid || len(c.Issues) == 0 || c.SpecJSON != nil {
		t.Fatalf("an invalid policy must come back invalid with no spec: %+v", c)
	}
}

func TestBuildEndpointSignsAndRejects(t *testing.T) {
	k, _ := GenerateKey()
	h := Handler(k)
	rec := post(t, h, "/v1/build", map[string]any{"bundle": sampleBundle()})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var s Signed
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	if _, err := Verify(&s, &k.PublicKey, opts()); err != nil {
		t.Fatalf("the built bundle must verify: %v", err)
	}
	bad := sampleBundle()
	bad.Version = 0
	if rec := post(t, h, "/v1/build", map[string]any{"bundle": bad}); rec.Code != 422 {
		t.Fatalf("a bad bundle must be 422, got %d", rec.Code)
	}
}

func TestBadRequests(t *testing.T) {
	k, _ := GenerateKey()
	h := Handler(k)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/check", strings.NewReader("{nope")))
	if rec.Code != 400 {
		t.Fatalf("bad JSON must be 400, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/check", strings.NewReader(`{"spec":"`+strings.Repeat("a", maxBodyBytes)+`"}`)))
	if rec.Code != 413 {
		t.Fatalf("a huge body must be 413, got %d", rec.Code)
	}
}
