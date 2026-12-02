// Command gateway runs the Tollgate MCP gateway.
//
// Settings that are secrets come from the environment. The rest come from a JSON file (TG_GATEWAY_CONFIG).
//
//	TG_SDK_KEY        the SDK key of the environment this gateway guards (tg_live_...)
//	TG_AGENT_SECRET   the secret agents sign their identity with (at least 32 characters)
//	TG_GATEWAY_CONFIG path of the JSON file, see config.example.json
package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/tollgate/tollgate/internal/health"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	tollgate "github.com/tollgate/tollgate/sdks/go"
	"github.com/tollgate/tollgate/services/evaluator"
	"github.com/tollgate/tollgate/services/gateway"
)

type fileConfig struct {
	Listen        string                      `json:"listen"`
	RelayURL      string                      `json:"relayUrl"`
	TenantID      string                      `json:"tenantId"`
	EnvironmentID string                      `json:"environmentId"`
	PublicKeyFile string                      `json:"publicKeyFile"`
	CachePath     string                      `json:"cachePath"`
	Servers       map[string]gateway.Upstream `json:"servers"`
	// AllowWithoutBundle lets calls through before the first bundle arrives. Off by default.
	AllowWithoutBundle bool `json:"allowWithoutBundle"`
	// AllowServerStream lets the tool server's own GET stream through. Its messages are not scanned. Off by default.
	AllowServerStream bool `json:"allowServerStream"`
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	die := func(msg string, args ...any) { log.Error(msg, args...); os.Exit(1) }

	path := os.Getenv("TG_GATEWAY_CONFIG")
	if path == "" {
		die("set TG_GATEWAY_CONFIG to the path of the gateway's JSON config")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		die("cannot read the config", "err", err)
	}
	var cfg fileConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		die("the config is not valid JSON", "err", err)
	}
	key, agentSecret := os.Getenv("TG_SDK_KEY"), os.Getenv("TG_AGENT_SECRET")
	if key == "" || len(agentSecret) < 32 {
		die("set TG_SDK_KEY, and TG_AGENT_SECRET of at least 32 characters")
	}
	if len(cfg.Servers) == 0 {
		die("the config lists no tool servers")
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8083"
	}
	health.Maybe(os.Args, health.Local(cfg.Listen))
	pub, err := os.ReadFile(cfg.PublicKeyFile)
	if err != nil {
		die("cannot read the pinned public key", "path", cfg.PublicKeyFile, "err", err)
	}

	opts := tollgate.Options{
		RelayURL: cfg.RelayURL, SDKKey: key, PublicKeyPEM: pub, TenantID: cfg.TenantID, EnvironmentID: cfg.EnvironmentID,
		CachePath: cfg.CachePath, Logger: log,
	}
	// TG_CLASSIFIER_URL turns on classifier rules. Without it they follow their failure mode.
	if u := os.Getenv("TG_CLASSIFIER_URL"); u != "" {
		opts.Classifier = evaluator.NewHTTPClassifier(u, os.Getenv("TG_CLASSIFIER_TOKEN"))
	}
	sdk, err := tollgate.New(opts)
	if err != nil {
		die("cannot start the SDK", "err", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go sdk.Start(ctx)
	rep := gateway.NewReporter(cfg.RelayURL, key, 10000, time.Second, log)
	go rep.Run(ctx)

	gw := &gateway.Server{Upstreams: cfg.Servers, AgentSecret: agentSecret, Checker: sdk, Reporter: rep, Log: log, BundleVersion: sdk.Version, AllowWithoutBundle: cfg.AllowWithoutBundle, AllowServerStream: cfg.AllowServerStream}
	srv := &http.Server{Addr: cfg.Listen, Handler: gw.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("gateway listening", "addr", cfg.Listen, "servers", len(cfg.Servers), "bundle_version", sdk.Version())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		die("server stopped", "err", err)
	}
}
