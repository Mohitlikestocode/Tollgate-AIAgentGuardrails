// Command toolbox runs the fake company tool server on TG_TOOLBOX_ADDR (default 127.0.0.1:9000).
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/tollgate/tollgate/services/toolbox"
)

func main() {
	addr := os.Getenv("TG_TOOLBOX_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9000"
	}
	srv := &http.Server{Addr: addr, Handler: (&toolbox.Server{}).Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("toolbox (a fake company tool server, not real) listening on %s", addr)
	log.Fatal(srv.ListenAndServe())
}
