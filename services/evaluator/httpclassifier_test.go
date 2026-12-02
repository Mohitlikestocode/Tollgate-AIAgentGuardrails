package evaluator

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPClassifier(t *testing.T) {
	var gotModel, gotAuth string
	var gotLen int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in scoreReq
		json.NewDecoder(r.Body).Decode(&in)
		gotModel, gotAuth, gotLen = in.Model, r.Header.Get("Authorization"), len(in.Text)
		if strings.Contains(in.Text, "boom") {
			http.Error(w, "x", 500)
			return
		}
		if strings.Contains(in.Text, "slow") {
			time.Sleep(400 * time.Millisecond)
		}
		if strings.Contains(in.Text, "range") {
			w.Write([]byte(`{"score": 1.5}`))
			return
		}
		w.Write([]byte(`{"score": 0.93}`))
	}))
	defer srv.Close()
	c := NewHTTPClassifier(srv.URL+"/", "tok")

	s, err := c.Score("inj@v2", "hello")
	if err != nil || s != 0.93 || gotModel != "inj@v2" || gotAuth != "Bearer tok" {
		t.Fatalf("score=%v err=%v model=%q auth=%q", s, err, gotModel, gotAuth)
	}
	if _, err := c.Score("m", strings.Repeat("a", MaxClassifierText*2)); err != nil || gotLen != MaxClassifierText {
		t.Fatalf("long text must be cut to the limit: len=%d err=%v", gotLen, err)
	}
	for _, bad := range []string{"boom", "slow", "range"} {
		if _, err := c.Score("m", bad); err == nil {
			t.Fatalf("%s must be an error", bad)
		}
	}
	if _, err := NewHTTPClassifier("http://127.0.0.1:1", "").Score("m", "x"); err == nil {
		t.Fatal("an unreachable service must be an error")
	}
}
