package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/lathuthavarajah/whop/internal/api"
)

// dashboardHandlerHook is optionally set by the embedded UI package in PR #16.
var dashboardHandlerHook func() http.Handler

func runServe(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&cfg.Addr, "addr", cfg.Addr, "HTTP listen address")
	fs.BoolVar(&cfg.EnableChaosLab, "chaos-lab", cfg.EnableChaosLab, "enable interactive chaos sandbox endpoints")
	fs.BoolVar(&cfg.SeedDemo, "seed-demo", cfg.SeedDemo, "seed initial demo scenarios when ledger starts empty")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	stack, err := buildStack(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	if cfg.SeedDemo && stack.chaos != nil {
		if inv, err := stack.ledger.CheckInvariants(ctx); err == nil && inv.EntryCount == 0 {
			for _, sc := range []string{"dropped_refund", "late_after_reconcile"} {
				if _, err := stack.chaos.RunScenario(ctx, sc); err != nil {
					stack.logger.Warn("demo seed scenario failed", "scenario", sc, "err", err)
				}
			}
		}
	}

	var staticFS http.Handler
	if dashboardHandlerHook != nil {
		staticFS = dashboardHandlerHook()
	}

	srv, err := api.NewServer(api.Config{
		Ledger:     stack.ledger,
		Receiver:   stack.receiver,
		Applier:    stack.applier,
		Reconciler: stack.reconciler,
		Logger:     stack.logger,
		StaticFS:   staticFS,
	})
	if err != nil {
		return err
	}
	if cfg.EnableChaosLab && stack.chaos != nil {
		srv.MountChaosLab(stack.chaos)
	}

	go func() {
		if err := stack.applier.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			stack.logger.Error("applier worker stopped", "err", err)
		}
	}()
	go func() {
		if err := stack.reconciler.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			stack.logger.Error("reconciler stopped", "err", err)
		}
	}()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		stack.logger.Info("whop-ledger listening", "addr", cfg.Addr, "chaos_lab", cfg.EnableChaosLab)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("http server: %w", err)
		}
		return nil
	}
}
