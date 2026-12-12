package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/chaos"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
	"github.com/lathuthavarajah/whop/internal/whopclient"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

type runtimeConfig struct {
	DatabaseURL       string
	Addr              string
	WebhookSecret     string
	WhopAPIKey        string
	WhopAccountID     string
	WhopAPIBaseURL    string
	WhopAPIVersion    string
	ReconcileInterval time.Duration
	EnableChaosLab    bool
	SeedDemo          bool
}

func loadConfig() runtimeConfig {
	addr := envOr("ADDR", "")
	if addr == "" {
		if port := envOr("PORT", ""); port != "" {
			addr = ":" + port
		} else {
			addr = ":8080"
		}
	}
	interval := 5 * time.Minute
	if raw := envOr("RECONCILE_INTERVAL", ""); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			interval = d
		}
	}
	chaosFlag := strings.ToLower(envOr("ENABLE_CHAOS_LAB", "true"))
	seedFlag := strings.ToLower(envOr("SEED_DEMO", "false"))
	return runtimeConfig{
		DatabaseURL:       envOr("DATABASE_URL", "postgres://localhost:5432/whop_ledger?sslmode=disable"),
		Addr:              addr,
		WebhookSecret:     envOr("WHOP_WEBHOOK_SECRET", "ws_sandbox_local_dev_secret"),
		WhopAPIKey:        envOr("WHOP_API_KEY", ""),
		WhopAccountID:     envOr("WHOP_ACCOUNT_ID", ""),
		WhopAPIBaseURL:    envOr("WHOP_API_BASE_URL", whopclient.DefaultSandboxBaseURL),
		WhopAPIVersion:    envOr("WHOP_API_VERSION_DATE", whopclient.DefaultAPIVersionDate),
		ReconcileInterval: interval,
		EnableChaosLab:    chaosFlag != "false" && chaosFlag != "0",
		SeedDemo:          seedFlag == "true" || seedFlag == "1",
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

type appStack struct {
	cfg        runtimeConfig
	logger     *slog.Logger
	ledger     *ledger.Store
	receiver   *receiver.Handler
	applier    *applier.Worker
	reconciler *reconciler.Reconciler
	verifier   *whopwebhook.Verifier
	client     whopclient.Client
	sim        *whopclient.Simulator
	chaos      *chaos.Runner
	closeFn    func()
}

func buildStack(ctx context.Context, cfg runtimeConfig, forceSim bool) (*appStack, error) {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	pool, err := ledger.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	if err := ledger.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}

	lStore := ledger.NewStore(pool)
	rStore := receiver.NewStore(pool)

	worker, err := applier.NewWorker(applier.Config{
		Store:  lStore,
		Logger: logger,
	})
	if err != nil {
		pool.Close()
		return nil, err
	}

	verifier, err := whopwebhook.New(cfg.WebhookSecret)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init webhook verifier: %w", err)
	}

	recHandler, err := receiver.NewHandler(receiver.Config{
		Verifier:  verifier,
		Store:     rStore,
		Logger:    logger,
		OnPersist: worker.Nudge,
	})
	if err != nil {
		pool.Close()
		return nil, err
	}

	var client whopclient.Client
	var sim *whopclient.Simulator
	if !forceSim && cfg.WhopAPIKey != "" && !cfg.EnableChaosLab {
		hc, err := whopclient.NewHTTPClient(whopclient.Config{
			APIKey:         cfg.WhopAPIKey,
			AccountID:      cfg.WhopAccountID,
			BaseURL:        cfg.WhopAPIBaseURL,
			APIVersionDate: cfg.WhopAPIVersion,
		})
		if err != nil {
			pool.Close()
			return nil, err
		}
		client = hc
	} else {
		sim = whopclient.NewSimulator()
		client = sim
	}

	rec, err := reconciler.New(reconciler.Config{
		Store:    lStore,
		Client:   client,
		Applier:  worker,
		Logger:   logger,
		Interval: cfg.ReconcileInterval,
	})
	if err != nil {
		pool.Close()
		return nil, err
	}

	var chaosRunner *chaos.Runner
	if sim != nil {
		chaosRunner = chaos.NewRunner(verifier, recHandler, worker, rec, lStore, sim)
	}

	return &appStack{
		cfg:        cfg,
		logger:     logger,
		ledger:     lStore,
		receiver:   recHandler,
		applier:    worker,
		reconciler: rec,
		verifier:   verifier,
		client:     client,
		sim:        sim,
		chaos:      chaosRunner,
		closeFn:    pool.Close,
	}, nil
}
