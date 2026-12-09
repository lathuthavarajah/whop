package reconciler

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/whopclient"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func openTestEnv(t *testing.T) (*pgxpool.Pool, *ledger.Store, *receiver.Store, *applier.Worker, *whopclient.Simulator, *Reconciler) {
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
	const trunc = `
TRUNCATE TABLE
	postings, journal_entries, parked_events, raw_events,
	entity_states, reconcile_runs, drift_incidents, accounts
RESTART IDENTITY CASCADE;`
	if _, err := pool.Exec(ctx, trunc); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	lStore := ledger.NewStore(pool)
	rStore := receiver.NewStore(pool)
	worker, err := applier.NewWorker(applier.Config{Store: lStore, Logger: logger})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	sim := whopclient.NewSimulator()
	rec, err := New(Config{
		Store:     lStore,
		Client:    sim,
		Applier:   worker,
		Logger:    logger,
		OrphanAge: -time.Second, // immediate orphan rescue in tests
	})
	if err != nil {
		t.Fatalf("reconciler.New: %v", err)
	}
	return pool, lStore, rStore, worker, sim, rec
}

func TestReconcilerRepairsDroppedRefundAndQuarantinesMismatch(t *testing.T) {
	pool, lStore, rStore, worker, sim, rec := openTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()

	usd := func(minor int64) money.Amount {
		a, _ := money.New(minor, "USD")
		return a
	}

	// Upstream Whop has a $100 payment (fee $3) and a $25 refund.
	sim.UpsertPayment(whopclient.Payment{
		ID: "pay_rec_1", Status: "succeeded", Amount: usd(10000), Fee: usd(300), CreatedAt: now,
	})
	sim.UpsertRefund(whopclient.Refund{
		ID: "ref_rec_1", PaymentID: "pay_rec_1", Status: "succeeded", Amount: usd(2500), CreatedAt: now,
	})

	// Only payment.succeeded webhook arrives; refund.created webhook is dropped.
	_, err := rStore.InsertRaw(ctx, receiver.RawEventRecord{
		WebhookID: "msg_pay_rec_1", EventType: "payment.succeeded", EntityID: "pay_rec_1",
		WebhookTimestamp: now,
		Payload:          []byte(`{"id":"msg_pay_rec_1","type":"payment.succeeded","data":{"id":"pay_rec_1","status":"succeeded","amount":100.0,"fee":3.0,"currency":"usd"}}`),
	})
	if err != nil {
		t.Fatalf("InsertRaw: %v", err)
	}
	if _, err := worker.Drain(ctx, 10); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	// Reconciler catches dropped refund and repairs it in one pass.
	sum, err := rec.ReconcileOnce(ctx)
	if err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if sum.RepairsPosted != 1 || sum.IncidentsOpened != 0 {
		t.Fatalf("unexpected reconcile summary: %+v", sum)
	}

	// Net balance: 9700 - 2500 = 7200.
	bal, _ := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if bal.Minor != 7200 {
		t.Fatalf("whop_balance = %d, want 7200", bal.Minor)
	}

	// Now suppose upstream mutates the refund amount to $30 (impossible discrepancy) -> must quarantine, NOT mutate!
	sim.UpsertRefund(whopclient.Refund{
		ID: "ref_rec_1", PaymentID: "pay_rec_1", Status: "succeeded", Amount: usd(3000), CreatedAt: now,
	})
	sum2, err := rec.ReconcileOnce(ctx)
	if err != nil {
		t.Fatalf("ReconcileOnce mismatch: %v", err)
	}
	if sum2.RepairsPosted != 0 || sum2.IncidentsOpened != 1 {
		t.Fatalf("expected 1 quarantined incident, got %+v", sum2)
	}

	// Balance must remain immutable at 7200, and drift_incidents must record the mismatch.
	balAfter, _ := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if balAfter.Minor != 7200 {
		t.Fatalf("ledger mutated during mismatch: got %d, want 7200", balAfter.Minor)
	}
	var openIncidents int64
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM drift_incidents WHERE kind = 'amount_mismatch' AND NOT resolved`).Scan(&openIncidents)
	if openIncidents != 1 {
		t.Fatalf("open amount_mismatch incidents = %d, want 1", openIncidents)
	}
}

func TestReconcilerOrphanRescueUnparksChildRefund(t *testing.T) {
	_, lStore, rStore, worker, sim, rec := openTestEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()

	usd := func(minor int64) money.Amount {
		a, _ := money.New(minor, "USD")
		return a
	}

	// Upstream has payment pay_orphan_1, whose webhook was permanently dropped.
	sim.UpsertPayment(whopclient.Payment{
		ID: "pay_orphan_1", Status: "succeeded", Amount: usd(8000), Fee: usd(240), CreatedAt: now,
	})

	// Only the child refund webhook arrives -> gets parked.
	_, err := rStore.InsertRaw(ctx, receiver.RawEventRecord{
		WebhookID: "msg_ref_orphan_1", EventType: "refund.created", EntityID: "ref_orphan_1",
		WebhookTimestamp: now,
		Payload:          []byte(`{"id":"msg_ref_orphan_1","type":"refund.created","data":{"id":"ref_orphan_1","payment_id":"pay_orphan_1","amount":20.0,"currency":"usd"}}`),
	})
	if err != nil {
		t.Fatalf("InsertRaw: %v", err)
	}
	_, _ = worker.Drain(ctx, 10)
	if parked, _ := worker.CountParked(ctx); parked != 1 {
		t.Fatalf("expected 1 parked event, got %d", parked)
	}

	// Reconciler rescues the missing parent payment via GetPayment and unparks the child refund!
	rescued, err := rec.RescueOrphans(ctx)
	if err != nil {
		t.Fatalf("RescueOrphans: %v", err)
	}
	if rescued != 1 {
		t.Fatalf("rescued = %d, want 1", rescued)
	}

	if _, err := worker.Drain(ctx, 10); err != nil {
		t.Fatalf("Drain unparked refund: %v", err)
	}
	if parked, _ := worker.CountParked(ctx); parked != 0 {
		t.Fatalf("expected 0 parked after rescue, got %d", parked)
	}

	// 8000 - 240 fee - 2000 refund = 5760.
	bal, _ := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if bal.Minor != 5760 {
		t.Fatalf("whop_balance = %d, want 5760", bal.Minor)
	}
}
