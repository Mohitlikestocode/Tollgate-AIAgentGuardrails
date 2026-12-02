package health

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalAddress(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:8082":   "http://127.0.0.1:8082/healthz",
		":8082":          "http://127.0.0.1:8082/healthz",
		"127.0.0.1:9000": "http://127.0.0.1:9000/healthz",
		"[::]:8081":      "http://127.0.0.1:8081/healthz",
		"nonsense":       "http://127.0.0.1/healthz",
	} {
		if got := Local(in); got != want {
			t.Errorf("Local(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer bad.Close()
	if Check(ok.URL) != 0 || Check(bad.URL) != 1 || Check("http://127.0.0.1:1") != 1 {
		t.Fatal("200 is healthy, anything else or no answer is not")
	}
}
