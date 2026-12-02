package relay

import (
	"fmt"
	"net/http"
)

// MetricsHandler serves Prometheus text format. Run it on its own, private address: it has no authentication,
// so it must never share the port that clients and the internet can reach.
func (s *Server) MetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		conns, envs := s.hub.Stats()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		gauge := func(name, help string, v int) {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, v)
		}
		counter := func(name, help string, v int64) {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
		}
		gauge("tollgate_relay_connections", "Open streaming connections.", conns)
		gauge("tollgate_relay_environments", "Environments with a bundle in memory.", envs)
		counter("tollgate_relay_auth_failures_total", "Requests with a missing or invalid SDK key.", s.authFailures.Load())
		counter("tollgate_relay_decisions_accepted_total", "Decisions accepted from gateways and SDKs.", s.decisionsAccepted.Load())
		counter("tollgate_relay_decisions_rejected_total", "Decisions refused as invalid.", s.decisionsRejected.Load())
		counter("tollgate_relay_decision_batches_failed_total", "Decision batches that could not be stored.", s.decisionBatchesFailed.Load())
	})
	return mux
}
