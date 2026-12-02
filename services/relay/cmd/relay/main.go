// Command relay runs the Tollgate relay.
//
//	TG_RELAY_DATABASE_URL  required. Postgres URL that logs in as a member of tg_relay (ADR 0011).
//	TG_RELAY_ADDR          listen address, default 127.0.0.1:8082. Set 0.0.0.0:8082 to accept outside clients.
//	TG_RELAY_MAX_CONNS     connection limit, default 10000. It is a limit, not a measured capacity.
//	TG_RELAY_MAX_CONNS_PER_KEY  limit per SDK key, default 0 (none). A fleet normally shares one key.
//	TG_RELAY_METRICS_ADDR   optional: a private address for Prometheus metrics, for example 0.0.0.0:9102 inside a cluster
//	TG_RELAY_VALKEY_ADDR    Scale mode: host:port of a Valkey that relays share for key lookups (optional)
//	TG_RELAY_KAFKA_BROKERS  Scale mode: comma separated brokers. Decisions go to the queue instead of Postgres.
//	TG_RELAY_KAFKA_TOPIC    queue topic for decisions, default tollgate.decisions
package main

import (
	"context"
	"errors"
	"github.com/tollgate/tollgate/internal/health"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tollgate/tollgate/services/relay"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	dsn := os.Getenv("TG_RELAY_DATABASE_URL")
	if dsn == "" {
		log.Error("set TG_RELAY_DATABASE_URL to a Postgres URL for the relay role")
		os.Exit(1)
	}
	addr := env("TG_RELAY_ADDR", "127.0.0.1:8082")
	health.Maybe(os.Args, health.Local(addr))
	maxConns, err := strconv.Atoi(env("TG_RELAY_MAX_CONNS", "10000"))
	if err != nil || maxConns < 0 {
		log.Error("TG_RELAY_MAX_CONNS must be a whole number, 0 or more")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := relay.NewPgStore(ctx, dsn, log)
	if err != nil {
		log.Error("cannot connect to the database", "err", err)
		os.Exit(1)
	}
	defer store.Close()

	perKey, err := strconv.Atoi(env("TG_RELAY_MAX_CONNS_PER_KEY", "0"))
	if err != nil || perKey < 0 {
		log.Error("TG_RELAY_MAX_CONNS_PER_KEY must be a whole number, 0 or more")
		os.Exit(1)
	}
	hub := relay.NewHub(maxConns)
	hub.SetMaxPerKey(perKey)
	go relay.Sync(ctx, store, hub, 10*time.Second, log)

	var keys relay.Store = store
	if addr := os.Getenv("TG_RELAY_VALKEY_ADDR"); addr != "" {
		if vc, err := relay.NewValkeyAuthCache(store, addr, os.Getenv("TG_RELAY_VALKEY_PASSWORD"), 30*time.Second); err != nil {
			log.Warn("Valkey is not reachable, so key lookups go to the database", "err", err) // an optimisation, never a requirement
		} else {
			defer vc.Close()
			keys = vc
		}
	}
	rs := relay.NewServer(keys, hub, relay.Config{Logger: log})
	rs.Sink = store
	if brokers := os.Getenv("TG_RELAY_KAFKA_BROKERS"); brokers != "" {
		// Scale mode: the queue takes the decisions, and the decision sink writes them to the stores.
		ks, err := relay.NewKafkaSink(strings.Split(brokers, ","), env("TG_RELAY_KAFKA_TOPIC", "tollgate.decisions"))
		if err != nil {
			log.Error("cannot set up the decision queue", "err", err)
			os.Exit(1)
		}
		defer ks.Close()
		rs.Sink = ks
		log.Info("decisions go to the queue", "topic", env("TG_RELAY_KAFKA_TOPIC", "tollgate.decisions"))
	}
	if maddr := os.Getenv("TG_RELAY_METRICS_ADDR"); maddr != "" {
		// A separate listener, so the metrics are never on the port clients reach.
		go func() {
			_ = (&http.Server{Addr: maddr, Handler: rs.MetricsHandler(), ReadHeaderTimeout: 5 * time.Second}).ListenAndServe()
		}()
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           rs.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// No WriteTimeout: streams are long lived. Each write has its own deadline instead.
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("relay listening", "addr", addr, "max_connections", maxConns)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
