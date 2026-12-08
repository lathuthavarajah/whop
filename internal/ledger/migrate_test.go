package ledger

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMigrateIdempotent(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()

	// Running Migrate a second time must succeed without error.
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("second Migrate call failed: %v", err)
	}
}

func TestDeferredZeroSumAndAppendOnlyTriggers(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()

	var cashID, revID, eurID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO accounts (code, currency, kind) VALUES ('whop_balance', 'USD', 'asset') RETURNING id`,
	).Scan(&cashID); err != nil {
		t.Fatalf("insert cash account: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO accounts (code, currency, kind) VALUES ('gross_sales', 'USD', 'revenue') RETURNING id`,
	).Scan(&revID); err != nil {
		t.Fatalf("insert revenue account: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO accounts (code, currency, kind) VALUES ('whop_balance', 'EUR', 'asset') RETURNING id`,
	).Scan(&eurID); err != nil {
		t.Fatalf("insert eur account: %v", err)
	}

	// 1. Balanced entry succeeds.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin balanced tx: %v", err)
	}
	var entryID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO journal_entries (idempotency_key, event_type, entity_type, entity_id, payment_id, source, occurred_at)
		VALUES ('payment:pay_1:succeeded', 'payment.succeeded', 'payment', 'pay_1', 'pay_1', 'webhook', $1)
		RETURNING id`, time.Now().UTC()).Scan(&entryID)
	if err != nil {
		t.Fatalf("insert journal entry: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor) VALUES ($1, $2, 'USD', 5000)`, entryID, cashID); err != nil {
		t.Fatalf("insert debit posting: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor) VALUES ($1, $2, 'USD', -5000)`, entryID, revID); err != nil {
		t.Fatalf("insert credit posting: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit balanced entry failed: %v", err)
	}

	// 2. Unbalanced entry must fail at COMMIT due to deferred constraint trigger.
	txUnbal, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin unbalanced tx: %v", err)
	}
	var unbalID int64
	_ = txUnbal.QueryRow(ctx, `
		INSERT INTO journal_entries (idempotency_key, event_type, entity_type, entity_id, payment_id, source, occurred_at)
		VALUES ('payment:pay_unbal:succeeded', 'payment.succeeded', 'payment', 'pay_unbal', 'pay_unbal', 'webhook', $1)
		RETURNING id`, time.Now().UTC()).Scan(&unbalID)
	_, _ = txUnbal.Exec(ctx, `INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor) VALUES ($1, $2, 'USD', 5000)`, unbalID, cashID)
	_, _ = txUnbal.Exec(ctx, `INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor) VALUES ($1, $2, 'USD', -4999)`, unbalID, revID)
	err = txUnbal.Commit(ctx)
	if err == nil || !strings.Contains(err.Error(), "unbalanced") {
		t.Fatalf("expected unbalanced commit error, got %v", err)
	}

	// 3. Account/posting currency mismatch must fail on insert.
	txCurr, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin currency tx: %v", err)
	}
	var currID int64
	_ = txCurr.QueryRow(ctx, `
		INSERT INTO journal_entries (idempotency_key, event_type, entity_type, entity_id, payment_id, source, occurred_at)
		VALUES ('payment:pay_curr:succeeded', 'payment.succeeded', 'payment', 'pay_curr', 'pay_curr', 'webhook', $1)
		RETURNING id`, time.Now().UTC()).Scan(&currID)
	_, err = txCurr.Exec(ctx, `INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor) VALUES ($1, $2, 'USD', 100)`, currID, eurID)
	_ = txCurr.Rollback(ctx)
	if err == nil || !strings.Contains(err.Error(), "does not match account") {
		t.Fatalf("expected currency mismatch error, got %v", err)
	}

	// 4. UPDATE and DELETE on posted journal_entries and postings must be blocked.
	if _, err := pool.Exec(ctx, `UPDATE journal_entries SET source = 'manual' WHERE id = $1`, entryID); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only error on journal_entries UPDATE, got %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM postings WHERE journal_entry_id = $1`, entryID); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only error on postings DELETE, got %v", err)
	}
}
