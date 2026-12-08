package ledger

import (
	"context"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

func TestPostingRulesFullLifecycle(t *testing.T) {
	pool := openTestPool(t)
	store := NewStore(pool)
	ctx := context.Background()

	usd := func(minor int64) money.Amount {
		a, err := money.New(minor, "USD")
		if err != nil {
			t.Fatalf("money.New: %v", err)
		}
		return a
	}

	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)

	// 1. $100.00 payment with $3.20 fee -> whop_balance = +96.80, fees = +3.20, gross_sales = -100.00
	e1, err := PaymentSucceededEntry(PaymentSucceededParams{
		PaymentID:  "pay_life_1",
		Gross:      usd(10000),
		Fee:        usd(320),
		Source:     SourceWebhook,
		WebhookID:  "msg_1",
		OccurredAt: now,
	})
	if err != nil {
		t.Fatalf("PaymentSucceededEntry: %v", err)
	}

	// 2. Partial refund $20.00 -> refunds = +20.00, whop_balance = 76.80
	e2, err := RefundCreatedEntry(RefundCreatedParams{
		RefundID:   "ref_part_1",
		PaymentID:  "pay_life_1",
		Amount:     usd(2000),
		Source:     SourceWebhook,
		WebhookID:  "msg_2",
		OccurredAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("RefundCreatedEntry: %v", err)
	}

	// 3. Payout $76.80 to bank -> paid_out = +76.80, whop_balance = 0.00
	e3, err := PayoutPaidEntry(PayoutParams{
		PayoutID:   "po_1",
		Amount:     usd(7680),
		Source:     SourceWebhook,
		WebhookID:  "msg_3",
		OccurredAt: now.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("PayoutPaidEntry: %v", err)
	}

	// 4. Dispute created AFTER payout for remaining $80.00 -> disputes_held = +80.00, whop_balance = -80.00
	e4, err := DisputeCreatedEntry(DisputeParams{
		DisputeID:  "dsp_1",
		PaymentID:  "pay_life_1",
		Amount:     usd(8000),
		Source:     SourceWebhook,
		WebhookID:  "msg_4",
		OccurredAt: now.Add(3 * time.Minute),
	})
	if err != nil {
		t.Fatalf("DisputeCreatedEntry: %v", err)
	}

	// 5. Dispute lost with $15.00 processor fee -> dispute_losses = +80.00, disputes_held = 0, fees = +18.20, whop_balance = -95.00
	e5, err := DisputeLostEntry(DisputeParams{
		DisputeID:  "dsp_1",
		PaymentID:  "pay_life_1",
		Amount:     usd(8000),
		DisputeFee: usd(1500),
		Source:     SourceReconciler,
		OccurredAt: now.Add(4 * time.Minute),
	})
	if err != nil {
		t.Fatalf("DisputeLostEntry: %v", err)
	}

	// 6. Payout reversal returns $76.80 to whop_balance -> paid_out = 0, whop_balance = -18.20
	e6, err := PayoutReversedEntry(PayoutParams{
		PayoutID:   "po_1",
		Amount:     usd(7680),
		Source:     SourceWebhook,
		WebhookID:  "msg_6",
		OccurredAt: now.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("PayoutReversedEntry: %v", err)
	}

	for _, req := range []EntryRequest{e1, e2, e3, e4, e5, e6} {
		if _, err := store.PostEntry(ctx, req); err != nil {
			t.Fatalf("PostEntry(%s) failed: %v", req.IdempotencyKey, err)
		}
	}

	checks := map[AccountCode]int64{
		AccountGrossSales:    -10000,
		AccountFees:          1820,
		AccountRefunds:       2000,
		AccountDisputesHeld:  0,
		AccountDisputeLosses: 8000,
		AccountPaidOut:       0,
		AccountWhopBalance:   -1820,
	}
	for acct, want := range checks {
		got, err := store.BalanceByCode(ctx, acct, "USD")
		if err != nil {
			t.Fatalf("BalanceByCode(%s): %v", acct, err)
		}
		if got.Minor != want {
			t.Fatalf("account %s = %d, want %d", acct, got.Minor, want)
		}
	}

	inv, err := store.CheckInvariants(ctx)
	if err != nil {
		t.Fatalf("CheckInvariants: %v", err)
	}
	if !inv.Balanced || inv.UnbalancedEntries != 0 || inv.CurrencySums["USD"] != 0 {
		t.Fatalf("expected strictly balanced ledger, got %+v", inv)
	}
}

func TestDisputeWonAndTransfers(t *testing.T) {
	jpy := func(minor int64) money.Amount {
		a, _ := money.New(minor, "JPY")
		return a
	}

	won, err := DisputeWonEntry(DisputeParams{
		DisputeID: "dsp_jpy_1",
		PaymentID: "pay_jpy_1",
		Amount:    jpy(5000),
		Source:    SourceWebhook,
	})
	if err != nil {
		t.Fatalf("DisputeWonEntry: %v", err)
	}
	if won.IdempotencyKey != "dispute:dsp_jpy_1:won" {
		t.Fatalf("unexpected idempotency key: %s", won.IdempotencyKey)
	}

	out, err := TransferCompletedEntry(TransferParams{
		TransferID: "tr_out_1",
		Amount:     jpy(2500),
		Inbound:    false,
		Source:     SourceWebhook,
	})
	if err != nil {
		t.Fatalf("TransferCompletedEntry outbound: %v", err)
	}
	if out.Postings[0].Account != AccountTransfersOut || out.Postings[1].Account != AccountWhopBalance {
		t.Fatalf("unexpected outbound transfer postings: %+v", out.Postings)
	}

	in, err := TransferCompletedEntry(TransferParams{
		TransferID: "tr_in_1",
		Amount:     jpy(2500),
		Inbound:    true,
		Source:     SourceWebhook,
	})
	if err != nil {
		t.Fatalf("TransferCompletedEntry inbound: %v", err)
	}
	if in.Postings[0].Account != AccountWhopBalance || in.Postings[1].Account != AccountTransfersIn {
		t.Fatalf("unexpected inbound transfer postings: %+v", in.Postings)
	}
}
