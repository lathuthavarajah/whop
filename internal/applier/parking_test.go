package applier

import (
	"context"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/ledger"
)

func TestOutOfOrderRefundParksAndAutoUnparks(t *testing.T) {
	_, lStore, rStore, w := openTestDB(t)
	ctx := context.Background()

	// 1. Refund and dispute arrive BEFORE payment.succeeded.
	insertRaw(t, rStore, "msg_early_ref", "refund.created", "ref_ooo_1",
		`{"id":"msg_early_ref","type":"refund.created","data":{"id":"ref_ooo_1","payment_id":"pay_ooo_1","amount":20.0,"currency":"usd"}}`)
	insertRaw(t, rStore, "msg_early_dsp", "dispute.created", "dsp_ooo_1",
		`{"id":"msg_early_dsp","type":"dispute.created","data":{"id":"dsp_ooo_1","payment_id":"pay_ooo_1","amount":30.0,"currency":"usd"}}`)

	if _, err := w.Drain(ctx, 10); err != nil {
		t.Fatalf("Drain early children: %v", err)
	}

	parked, err := w.CountParked(ctx)
	if err != nil {
		t.Fatalf("CountParked: %v", err)
	}
	if parked != 2 {
		t.Fatalf("parked = %d, want 2", parked)
	}

	// Stale orphan query with 0s cutoff must find pay_ooo_1.
	orphans, err := w.ListStaleParkedParents(ctx, 0)
	if err != nil {
		t.Fatalf("ListStaleParkedParents: %v", err)
	}
	if len(orphans) != 1 || orphans[0] != "pay_ooo_1" {
		t.Fatalf("orphans = %v, want [pay_ooo_1]", orphans)
	}

	// No ledger postings should exist yet while parent is missing.
	invBefore, _ := lStore.CheckInvariants(ctx)
	if invBefore.EntryCount != 0 {
		t.Fatalf("expected 0 entries while parked, got %d", invBefore.EntryCount)
	}

	// 2. Parent payment.succeeded arrives -> commits, auto-unparks both children, Drain applies them.
	insertRaw(t, rStore, "msg_parent_pay", "payment.succeeded", "pay_ooo_1",
		`{"id":"msg_parent_pay","type":"payment.succeeded","data":{"id":"pay_ooo_1","status":"succeeded","amount":100.0,"fee":3.0,"currency":"usd"}}`)

	if _, err := w.Drain(ctx, 20); err != nil {
		t.Fatalf("Drain after parent arrival: %v", err)
	}

	parkedAfter, _ := w.CountParked(ctx)
	if parkedAfter != 0 {
		t.Fatalf("parked after parent = %d, want 0", parkedAfter)
	}

	// Net = 97.00 - 20.00 refund - 30.00 dispute held = 47.00 (4700 cents).
	bal, err := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if err != nil {
		t.Fatalf("BalanceByCode: %v", err)
	}
	if bal.Minor != 4700 {
		t.Fatalf("whop_balance = %d, want 4700", bal.Minor)
	}

	// 3. Replaying raw_events since 1 hour ago must be strictly idempotent (zero double-counting).
	stats, err := w.ReplaySince(ctx, time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatalf("ReplaySince: %v", err)
	}
	if stats.Requeued != 3 || stats.Processed != 3 {
		t.Fatalf("unexpected replay stats: %+v", stats)
	}

	balAfterReplay, _ := lStore.BalanceByCode(ctx, ledger.AccountWhopBalance, "USD")
	if balAfterReplay.Minor != 4700 {
		t.Fatalf("whop_balance after replay = %d, want 4700", balAfterReplay.Minor)
	}
}
