package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

type flagVectors struct {
	Bundle json.RawMessage `json:"bundle"`
	Cases  []struct {
		Name         string            `json:"name"`
		Flag         string            `json:"flag"`
		TargetingKey string            `json:"targetingKey"`
		Attributes   map[string]string `json:"attributes"`
		Expected     struct {
			Value     any    `json:"value"`
			Variant   string `json:"variant"`
			Reason    string `json:"reason"`
			ErrorCode string `json:"errorCode"`
			Version   uint64 `json:"version"`
		} `json:"expected"`
	} `json:"cases"`
}

func ofrepServer(t *testing.T) (*httptest.Server, flagVectors) {
	t.Helper()
	raw, err := os.ReadFile("../../conformance/flags.json")
	if err != nil {
		t.Fatal(err)
	}
	var v flagVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	hub := NewHub(0)
	hub.Set("env1", Update{Version: 7, Hash: "h", Signature: "s", Bundle: v.Bundle})
	srv := httptest.NewServer(NewServer(&fakeStore{}, hub, Config{}).Handler())
	t.Cleanup(srv.Close)
	return srv, v
}

func ofrepPost(t *testing.T, url, key string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", url, bytes.NewReader(raw))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestOFREPAnswersEveryConformanceVector(t *testing.T) {
	srv, v := ofrepServer(t)
	for _, c := range v.Cases {
		ctx := map[string]any{"targetingKey": c.TargetingKey}
		for k, val := range c.Attributes {
			ctx[k] = val
		}
		status, got := ofrepPost(t, srv.URL+"/ofrep/v1/evaluate/flags/"+c.Flag, goodKey, map[string]any{"context": ctx})
		if c.Expected.ErrorCode != "" {
			if status < 400 || got["errorCode"] != c.Expected.ErrorCode {
				t.Errorf("%s: want error %s, got %d %v", c.Name, c.Expected.ErrorCode, status, got)
			}
			continue
		}
		meta, _ := got["metadata"].(map[string]any)
		if status != 200 || !reflect.DeepEqual(got["value"], c.Expected.Value) || got["variant"] != c.Expected.Variant ||
			got["reason"] != c.Expected.Reason || meta["version"] != float64(c.Expected.Version) {
			t.Errorf("%s: got %d %v", c.Name, status, got)
		}
	}
}

func TestOFREPNeedsAKeyAndAUnknownFlagIs404(t *testing.T) {
	srv, _ := ofrepServer(t)
	if s, _ := ofrepPost(t, srv.URL+"/ofrep/v1/evaluate/flags/static-flag", "", map[string]any{}); s != 401 {
		t.Fatalf("no key: %d", s)
	}
	s, got := ofrepPost(t, srv.URL+"/ofrep/v1/evaluate/flags/nope", goodKey, map[string]any{})
	if s != 404 || got["errorCode"] != "FLAG_NOT_FOUND" {
		t.Fatalf("unknown flag: %d %v", s, got)
	}
}

func TestOFREPBulkListsOnlyFlags(t *testing.T) {
	srv, _ := ofrepServer(t)
	s, got := ofrepPost(t, srv.URL+"/ofrep/v1/evaluate/flags", goodKey, map[string]any{"context": map[string]any{"targetingKey": "u3"}})
	flags, _ := got["flags"].([]any)
	if s != 200 || len(flags) == 0 {
		t.Fatalf("bulk: %d %v", s, got)
	}
	for _, f := range flags {
		if f.(map[string]any)["key"] == "not-a-flag" {
			t.Fatal("a rule that is not a flag was listed")
		}
	}
}

func TestOFREPBadBodyAndNothingPublished(t *testing.T) {
	srv, _ := ofrepServer(t)
	req, _ := http.NewRequest("POST", srv.URL+"/ofrep/v1/evaluate/flags/static-flag", bytes.NewReader([]byte("{nope")))
	req.Header.Set("Authorization", "Bearer "+goodKey)
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("bad json: %d", res.StatusCode)
	}
	empty := httptest.NewServer(NewServer(&fakeStore{}, NewHub(0), Config{}).Handler())
	defer empty.Close()
	if s, _ := ofrepPost(t, empty.URL+"/ofrep/v1/evaluate/flags/static-flag", goodKey, map[string]any{}); s != 404 {
		t.Fatalf("nothing published: %d", s)
	}
}
