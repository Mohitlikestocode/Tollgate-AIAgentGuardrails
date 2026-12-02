// Package health lets a service check itself, so a container with no curl can still have a health check.
//
//	app healthcheck [url]
//
// exits 0 if the url (default: the service's own /healthz) answers 200, and 1 otherwise.
package health

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// Local turns a listen address such as 0.0.0.0:8082 or :8082 into a URL that reaches it from the same container.
func Local(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://127.0.0.1/healthz"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

// Check performs the check and returns the process exit code.
func Check(url string) int {
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy: status", res.Status)
		return 1
	}
	return 0
}

// Maybe runs the check and exits if the program was started as `app healthcheck [url]`. Otherwise it returns.
func Maybe(args []string, defaultURL string) {
	if len(args) < 2 || args[1] != "healthcheck" {
		return
	}
	url := defaultURL
	if len(args) > 2 && strings.HasPrefix(args[2], "http") {
		url = args[2]
	}
	os.Exit(Check(url))
}
