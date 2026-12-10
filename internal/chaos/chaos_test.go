package chaos

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
	"github.com/lathuthavarajah/whop/internal/whopclient"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func newTestRunner(t *testing.T) (*Runner, *whopwebhook.Verifier, *receiver.Handler, *applier.Worker, *ledger.Store) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = defaultTestDSN
	}
	ctx := context.Background()
	pool, err := ledger.OpenPool(ctx, dsn)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("connect test postgres: %v", err)
		}
		t.Skipf("skipping postgres integration test (%v)", err)
	}
	t.Cleanup(pool.Close)

	if err := ledger.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	lStore := ledger.NewStore(pool)
	rStore := receiver.NewStore(pool)
	worker, err := applier.NewWorker(applier.Config{Store: lStore, Logger: logger})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	verifier, _ := whopwebhook.New("ws_chaos_test_secret", whopwebhook.WithTolerance(0))
	recHandler, err := receiver.NewHandler(receiver.Config{
		Verifier: verifier,
		Store:    rStore,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	sim := whopclient.NewSimulator()
	rec, err := reconciler.New(reconciler.Config{
		Store:     lStore,
		Client:    sim,
		Applier:   worker,
		Logger:    logger,
		OrphanAge: -time.Second,
	})
	if err != nil {
		t.Fatalf("reconciler.New: %v", err)
	}
	runner := NewRunner(verifier, recHandler, worker, rec, lStore, sim)
	if err := runner.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	return runner, verifier, recHandler, worker, lStore
}

func TestAllFiveChaosScenariosRecoverCleanly(t *testing.T) {
	runner, _, _, _, store := newTestRunner(t)
	ctx := context.Background()

	scenarios := []string{
		"duplicate_storm",
		"dropped_refund",
		"out_of_order",
		"late_after_reconcile",
		"dispute_after_payout",
	}

	for _, name := range scenarios {
		t.Run(name, func(t *testing.T) {
			if err := runner.Reset(ctx); err != nil {
				t.Fatalf("Reset: %v", err)
			}
			rep, err := runner.RunScenario(ctx, name)
			if err != nil {
				t.Fatalf("RunScenario(%s): %v", name, err)
			}
			if !rep.Balanced {
				t.Fatalf("scenario %s left ledger unbalanced: %+v", name, rep)
			}
			switch name {
			case "dropped_refund":
				if rep.RepairsPosted != 1 {
					t.Fatalf("expected 1 repair posted, got %d", rep.RepairsPosted)
				}
			case "out_of_order":
				if rep.ParkedObserved != 1 {
					t.Fatalf("expected 1 parked event observed, got %d", rep.ParkedObserved)
				}
			case "late_after_reconcile":
				if rep.RepairsPosted != 1 || rep.SupersededCount != 1 {
					t.Fatalf("expected 1 repair and 1 superseded late webhook, got %+v", rep)
				}
			}

			inv, err := store.CheckInvariants(ctx)
			if err != nil || !inv.Balanced {
				t.Fatalf("CheckInvariants after %s: inv=%+v err=%v", name, inv, err)
			}
		})
	}
}

func TestRunBenchmarkZeroDoubleCount(t *testing.T) {
	runner, verifier, recHandler, worker, store := newTestRunner(t)
	ctx := context.Background()
	if err := runner.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}

	res, err := RunBenchmark(ctx, verifier, recHandler, worker, store, BenchConfig{
		UniquePayments:  40,
		DuplicateFactor: 5,
		Concurrency:     8,
	})
	if err != nil {
		t.Fatalf("RunBenchmark: %v", err)
	}
	if res.DoubleCounted != 0 || !res.LedgerBalanced || res.JournalEntries != 40 {
		t.Fatalf("unexpected bench result: %+v", res)
	}
}
