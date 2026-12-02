// Command canary-judge runs the Tollgate canary judge.
//
//	TG_JUDGE_TOKEN  required, at least 32 characters. The controller sends it as a bearer token.
//	TG_JUDGE_ADDR   listen address, default 127.0.0.1:8084 (keep it private)
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/tollgate/tollgate/internal/health"
	canaryjudge "github.com/tollgate/tollgate/services/canary-judge"
)

func main() {
	addr := os.Getenv("TG_JUDGE_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8084"
	}
	health.Maybe(os.Args, health.Local(addr))
	token := os.Getenv("TG_JUDGE_TOKEN")
	if len(token) < canaryjudge.MinTokenLength {
		log.Fatalf("set TG_JUDGE_TOKEN to a secret of at least %d characters", canaryjudge.MinTokenLength)
	}
	srv := &http.Server{
		Addr: addr, Handler: canaryjudge.Handler(token),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second,
	}
	log.Printf("canary-judge listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
