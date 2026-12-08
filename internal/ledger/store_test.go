package ledger

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

func TestStorePostEntryIdempotentAndMultiCurrency(t *testing.T) {
	pool := openTestPool(t)
	store := NewStore(pool)
	ctx := context.Background()

	usd := func(minor int64) money.Amount {
		a, _ := money.New(minor, "USD")
		return a
	}
	eur := func(minor int64) money.Amount {
		a, _ := money.New(minor, "EUR")
		return a
	}

	// Reconciler posts a missed payment first.
	req := EntryRequest{
		IdempotencyKey: "payment:pay_100:succeeded",
		EventType:      "payment.succeeded",
		EntityType:     "payment",
		EntityID:       "pay_100",
		PaymentID:      "pay_100",
		Source:         SourceReconciler,
		OccurredAt:     time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC),
		Postings: []PostingInput{
			{Account: AccountWhopBalance, Amount: usd(9680)},
			{Account: AccountFees, Amount: usd(320)},
			{Account: AccountGrossSales, Amount: usd(-10000)},
		},
	}

	first, err := store.PostEntry(ctx, req)
	if err != nil {
		t.Fatalf("PostEntry first failed: %v", err)
	}
	if first.AlreadyPosted || first.EntryID == 0 {
		t.Fatalf("unexpected first result: %+v", first)
	}

	// Delayed webhook arrives later with a brand-new webhook-id for the same semantic key.
	lateWebhook := req
	lateWebhook.Source = SourceWebhook
	lateWebhook.WebhookID = "msg_late_100"

	dup, err := store.PostEntry(ctx, lateWebhook)
	if err != nil {
		t.Fatalf("PostEntry late webhook failed: %v", err)
	}
	if !dup.AlreadyPosted || dup.EntryID != first.EntryID || dup.ExistingSrc != SourceReconciler {
		t.Fatalf("expected superseded by reconciler, got %+v", dup)
	}

	// Post a EUR sale to verify currency isolation.
	eurReq := EntryRequest{
		IdempotencyKey: "payment:pay_eur_1:succeeded",
		EventType:      "payment.succeeded",
		EntityType:     "payment",
		EntityID:       "pay_eur_1",
		PaymentID:      "pay_eur_1",
		Source:         SourceWebhook,
		WebhookID:      "msg_eur_1",
		OccurredAt:     time.Date(2026, 12, 7, 15, 5, 0, 0, time.UTC),
		Postings: []PostingInput{
			{Account: AccountWhopBalance, Amount: eur(4850)},
			{Account: AccountFees, Amount: eur(150)},
			{Account: AccountGrossSales, Amount: eur(-5000)},
		},
	}
	if _, err := store.PostEntry(ctx, eurReq); err != nil {
		t.Fatalf("PostEntry EUR failed: %v", err)
	}

	// Unbalanced request rejected locally before opening a tx.
	bad := req
	bad.IdempotencyKey = "payment:pay_bad:succeeded"
	bad.Postings = []PostingInput{
		{Account: AccountWhopBalance, Amount: usd(500)},
		{Account: AccountGrossSales, Amount: usd(-499)},
	}
	if _, err := store.PostEntry(ctx, bad); !errors.Is(err, ErrUnbalancedEntry) {
		t.Fatalf("expected ErrUnbalancedEntry, got %v", err)
	}

	usdBal, err := store.BalanceByCode(ctx, AccountWhopBalance, "usd")
	if err != nil {
		t.Fatalf("BalanceByCode USD failed: %v", err)
	}
	if usdBal.Minor != 9680 {
		t.Fatalf("USD whop_balance = %d, want 9680", usdBal.Minor)
	}

	eurBal, err := store.BalanceByCode(ctx, AccountWhopBalance, "eur")
	if err != nil {
		t.Fatalf("BalanceByCode EUR failed: %v", err)
	}
	if eurBal.Minor != 4850 {
		t.Fatalf("EUR whop_balance = %d, want 4850", eurBal.Minor)
	}

	timeline, err := store.PaymentTimeline(ctx, "pay_100")
	if err != nil {
		t.Fatalf("PaymentTimeline failed: %v", err)
	}
	if len(timeline) != 1 || len(timeline[0].Postings) != 3 {
		t.Fatalf("unexpected timeline: %+v", timeline)
	}

	inv, err := store.CheckInvariants(ctx)
	if err != nil {
		t.Fatalf("CheckInvariants failed: %v", err)
	}
	if !inv.Balanced || inv.EntryCount != 2 || inv.PostingCount != 6 || inv.UnbalancedEntries != 0 {
		t.Fatalf("unexpected invariant report: %+v", inv)
	}
}

func TestStorePostEntryConcurrentRace(t *testing.T) {
	pool := openTestPool(t)
	store := NewStore(pool)
	ctx := context.Background()

	const workers = 50
	start := make(chan struct{})
	var created atomic.Int64
	var skipped atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	amtNet, _ := money.New(4850, "USD")
	amtFee, _ := money.New(150, "USD")
	amtGross, _ := money.New(-5000, "USD")

	// 50 goroutines race to post the exact same semantic idempotency_key.
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, err := store.PostEntry(ctx, EntryRequest{
				IdempotencyKey: "payment:pay_race_same:succeeded",
				EventType:      "payment.succeeded",
				EntityType:     "payment",
				EntityID:       "pay_race_same",
				PaymentID:      "pay_race_same",
				Source:         SourceWebhook,
				WebhookID:      fmt.Sprintf("msg_race_%d", idx),
				OccurredAt:     time.Now().UTC(),
				Postings: []PostingInput{
					{Account: AccountWhopBalance, Amount: amtNet},
					{Account: AccountFees, Amount: amtFee},
					{Account: AccountGrossSales, Amount: amtGross},
				},
			})
			if err != nil {
				errs <- err
				return
			}
			if res.AlreadyPosted {
				skipped.Add(1)
			} else {
				created.Add(1)
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent PostEntry error: %v", err)
	}
	if created.Load() != 1 || skipped.Load() != workers-1 {
		t.Fatalf("created=%d skipped=%d, want created=1 skipped=%d", created.Load(), skipped.Load(), workers-1)
	}

	bal, err := store.BalanceByCode(ctx, AccountWhopBalance, "USD")
	if err != nil {
		t.Fatalf("BalanceByCode failed: %v", err)
	}
	if bal.Minor != 4850 {
		t.Fatalf("whop_balance = %d, want 4850 (zero double-counting)", bal.Minor)
	}
}
