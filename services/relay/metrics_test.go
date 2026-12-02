package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMetricsCountConnectionsAndFailures(t *testing.T) {
	hub := NewHub(10)
	s := NewServer(&fakeStore{}, hub, Config{})
	api := httptest.NewServer(s.Handler())
	defer api.Close()
	metrics := httptest.NewServer(s.MetricsHandler())
	defer metrics.Close()

	req, _ := http.NewRequest("GET", api.URL+"/v1/stream", nil) // no key
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	req2, _ := http.NewRequest("GET", api.URL+"/v1/bundle", nil)
	req2.Header.Set("Authorization", "Bearer tg_live_wrongwrongwrongwrongwrongwrongwrongwrong")
	res, _ = http.DefaultClient.Do(req2)
	res.Body.Close()

	got, err := http.Get(metrics.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	b, _ := io.ReadAll(got.Body)
	text := string(b)
	for _, want := range []string{
		"# TYPE tollgate_relay_connections gauge", "tollgate_relay_connections 0",
		"tollgate_relay_auth_failures_total 2", "tollgate_relay_decisions_accepted_total 0",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in\n%s", want, text)
		}
	}
	// The API port never serves the metrics.
	if r, _ := http.Get(api.URL + "/metrics"); r != nil {
		defer r.Body.Close()
		if r.StatusCode != 404 {
			t.Fatalf("metrics must not be on the public port, got %d", r.StatusCode)
		}
	}
}
