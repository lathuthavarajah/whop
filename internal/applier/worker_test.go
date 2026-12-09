package applier

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
	"github.com/lathuthavarajah/whop/internal/receiver"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func openTestDB(t *testing.T) (*pgxpool.Pool, *ledger.Store, *receiver.Store, *Worker) {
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

	lStore := ledger.NewStore(pool)
	rStore := receiver.NewStore(pool)
	w, err := NewWorker(Config{
		Store:  lStore,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	return pool, lStore, rStore, w
}

func insertRaw(t *testing.T, rStore *receiver.Store, webhookID, evType, entityID, payload string) {
	t.Helper()
	_, err := rStore.InsertRaw(context.Background(), receiver.RawEventRecord{
		WebhookID:        webhookID,
		EventType:        evType,
		APIVersionDate:   "2026-12-08-4",
		AccountID:        "biz_test",
		EntityID:         entityID,
		WebhookTimestamp: time.Now().UTC(),
		Payload:          []byte(payload),
	})
	if err != nil {
		t.Fatalf("InsertRaw(%s): %v", webhookID, err)
	}
}

func TestWorkerAppliesLifecycleAndSupersededLateWebhook(t *testing.T) {
	pool, lStore, rStore, w := openTestDB(t)
	ctx := context.Background()

	// 1. Non-posting pending event updates entity_states without posting.
	insertRaw(t, rStore, "msg_pending_1", "payment.pending", "pay_1",
		`{"id":"msg_pending_1","type":"payment.pending","data":{"id":"pay_1","status":"pending","amount":50.0,"currency":"usd"}}`)
	// 2. Payment succeeds -> posts $50 gross, $1.75 fee, $48.25 net.
	insertRaw(t, rStore, "msg_paid_1", "payment.succeeded", "pay_1",
		`{"id":"msg_paid_1","type":"payment.succeeded","data":{"id":"pay_1","status":"succeeded","amount":50.0,"fee":1.75,"currency":"usd"}}`)
	// 3. Dispute alert raises warning incident without posting.
	insertRaw(t, rStore, "msg_alert_1", "dispute_alert.created", "da_1",
		`{"id":"msg_alert_1","type":"dispute_alert.created","data":{"id":"da_1","payment_id":"pay_1","amount":50.0,"currency":"usd"}}`)

	n, err := w.Drain(ctx, 10)
	if err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if n != 3 {
		t.Fatalf("drained = %d, want 3", n)
	}

	// Simulate reconciler repairing a missing refund before the delayed webhook arrives.
	refAmt, _ := money.New(1500, "USD")
	refReq, err := ledger.RefundCreatedEntry(ledger.RefundCreatedParams{
		RefundID:   "ref_late_1",
		PaymentID:  "pay_1",
		Amount:     refAmt,
		Source:     ledger.SourceReconciler,
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("RefundCreatedEntry: %v", err)
	}
	if _, err := lStore.PostEntry(ctx, refReq); err != nil {
		t.Fatalf("reconciler PostEntry: %v", err)
	}

	// Now the delayed refund webhook arrives with a brand-new webhook-id!
	insertRaw(t, rStore, "msg_late_ref_1", "refund.created", "ref_late_1",
		`{"id":"msg_late_ref_1","type":"refund.created","data":{"id":"ref_late_1","payment_id":"pay_1","amount":15.0,"currency":"usd"}}`)

	if _, err := w.Drain(ctx, 10); err != nil {
		t.Fatalf("Drain late webhook: %v", err)
	}

	// Verify raw_event was marked superseded_by_reconciler and zero double-counting happened.
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM raw_events WHERE webhook_id = 'msg_late_ref_1'`).Scan(&status); err != nil {
		t.Fatalf("query raw_event status: %v", err)
	}
	if status != "superseded_by_reconciler" {
		t.Fatalf("late webhook status = %q, want superseded_by_reconciler", status)
	}

	bal, err := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if err != nil {
		t.Fatalf("BalanceByCode: %v", err)
	}
	// 4825 net - 1500 refund = 3325 (NOT 1825!).
	if bal.Minor != 3325 {
		t.Fatalf("whop_balance = %d, want 3325", bal.Minor)
	}

	var alerts int64
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM drift_incidents WHERE kind = 'dispute_alert'`).Scan(&alerts)
	if alerts != 1 {
		t.Fatalf("dispute alerts = %d, want 1", alerts)
	}
}

func TestWorkerConcurrentSkipLocked(t *testing.T) {
	_, lStore, rStore, w := openTestDB(t)
	ctx := context.Background()

	const count = 25
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("pay_conc_%d", i)
		msg := fmt.Sprintf("msg_conc_%d", i)
		insertRaw(t, rStore, msg, "payment.succeeded", id,
			fmt.Sprintf(`{"id":%q,"type":"payment.succeeded","data":{"id":%q,"status":"succeeded","amount":10.0,"fee":0.30,"currency":"usd"}}`, msg, id))
	}

	// Run 5 concurrent workers draining the same raw_events queue via SKIP LOCKED.
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.Drain(ctx, count); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent worker error: %v", err)
	}

	bal, err := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if err != nil {
		t.Fatalf("BalanceByCode: %v", err)
	}
	// 25 * $9.70 = 24250 minor units.
	if bal.Minor != count*970 {
		t.Fatalf("whop_balance = %d, want %d", bal.Minor, count*970)
	}
}
