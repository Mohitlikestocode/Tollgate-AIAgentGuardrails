// Command decision-sink reads decisions from the queue and writes them to Postgres and ClickHouse (Scale mode).
//
//	TG_SINK_BROKERS        required, comma separated
//	TG_SINK_TOPIC          default tollgate.decisions
//	TG_SINK_GROUP          consumer group, default tollgate-decision-sink
//	TG_SINK_DATABASE_URL   Postgres URL for the relay role. Optional: leave it out to write only to ClickHouse.
//	TG_SINK_CLICKHOUSE_URL ClickHouse HTTP address such as http://clickhouse:8123. Optional.
//	TG_SINK_CLICKHOUSE_DB, _USER, _PASSWORD
//	TG_SINK_ADDR           address for /healthz and /metrics, default 127.0.0.1:8085
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/tollgate/tollgate/internal/health"
	decisionsink "github.com/tollgate/tollgate/services/decision-sink"
	"github.com/tollgate/tollgate/services/relay"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	addr := env("TG_SINK_ADDR", "127.0.0.1:8085")
	health.Maybe(os.Args, health.Local(addr))
	brokers := os.Getenv("TG_SINK_BROKERS")
	if brokers == "" {
		log.Error("set TG_SINK_BROKERS")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var writers []decisionsink.Writer
	if dsn := os.Getenv("TG_SINK_DATABASE_URL"); dsn != "" {
		store, err := relay.NewPgStore(ctx, dsn, log)
		if err != nil {
			log.Error("cannot connect to Postgres", "err", err)
			os.Exit(1)
		}
		defer store.Close()
		writers = append(writers, decisionsink.PgWriter{Store: store})
	}
	if url := os.Getenv("TG_SINK_CLICKHOUSE_URL"); url != "" {
		ch := decisionsink.ClickHouseWriter{URL: url, Database: env("TG_SINK_CLICKHOUSE_DB", "tollgate"), User: os.Getenv("TG_SINK_CLICKHOUSE_USER"), Password: os.Getenv("TG_SINK_CLICKHOUSE_PASSWORD")}
		for i := 0; ; i++ {
			err := ch.EnsureSchema(ctx)
			if err == nil {
				break
			}
			if i >= 30 || ctx.Err() != nil {
				log.Error("cannot prepare ClickHouse", "err", err)
				os.Exit(1)
			}
			time.Sleep(2 * time.Second)
		}
		writers = append(writers, ch)
	}
	if len(writers) == 0 {
		log.Error("set TG_SINK_DATABASE_URL or TG_SINK_CLICKHOUSE_URL, or both")
		os.Exit(1)
	}
	sink, err := decisionsink.New(decisionsink.Config{
		Brokers: strings.Split(brokers, ","), Topic: env("TG_SINK_TOPIC", "tollgate.decisions"), Group: env("TG_SINK_GROUP", "tollgate-decision-sink"), Logger: log,
	}, writers...)
	if err != nil {
		log.Error("cannot start", "err", err)
		os.Exit(1)
	}
	defer sink.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		s := sink.Snapshot()
		fmt.Fprintf(w, "# TYPE tollgate_sink_written_total counter\ntollgate_sink_written_total %d\n# TYPE tollgate_sink_skipped_total counter\ntollgate_sink_skipped_total %d\n# TYPE tollgate_sink_write_failures_total counter\ntollgate_sink_write_failures_total %d\n", s.Written, s.Skipped, s.Failures)
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.ListenAndServe() }()
	log.Info("decision sink running", "writers", len(writers))
	_ = sink.Run(ctx)
	_ = srv.Close()
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
