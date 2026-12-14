package applier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/lathuthavarajah/whop/internal/ledger"
)

// upsertEntityStateTx records or updates the latest known lifecycle state for an entity.
func upsertEntityStateTx(ctx context.Context, tx pgx.Tx, ev DecodedEvent, status string, src ledger.Source) error {
	if ev.EntityType == "" || ev.EntityID == "" {
		return nil
	}
	parentID := ""
	if ev.EntityType != "payment" {
		parentID = ev.PaymentID
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO entity_states (
			entity_type, entity_id, parent_id, status,
			currency, amount_minor, fee_minor, last_source, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW())
		ON CONFLICT (entity_type, entity_id) DO UPDATE SET
			parent_id    = CASE WHEN EXCLUDED.parent_id <> '' THEN EXCLUDED.parent_id ELSE entity_states.parent_id END,
			status       = EXCLUDED.status,
			currency     = EXCLUDED.currency,
			amount_minor = CASE WHEN EXCLUDED.amount_minor > 0 THEN EXCLUDED.amount_minor ELSE entity_states.amount_minor END,
			fee_minor    = CASE WHEN EXCLUDED.fee_minor > 0 THEN EXCLUDED.fee_minor ELSE entity_states.fee_minor END,
			last_source  = EXCLUDED.last_source,
			updated_at   = NOW()`,
		ev.EntityType,
		ev.EntityID,
		parentID,
		status,
		ev.Amount.Currency,
		ev.Amount.Minor,
		ev.Fee.Minor,
		string(src),
	)
	if err != nil {
		return fmt.Errorf("applier: upsert entity state %s/%s: %w", ev.EntityType, ev.EntityID, err)
	}
	return nil
}

// isPaymentSucceededTx checks whether the parent payment has already been posted
// as succeeded in the ledger or entity_states.
func isPaymentSucceededTx(ctx context.Context, tx pgx.Tx, paymentID string) (bool, error) {
	if paymentID == "" {
		return false, nil
	}
	var status string
	err := tx.QueryRow(ctx,
		`SELECT status FROM entity_states WHERE entity_type = 'payment' AND entity_id = $1`,
		paymentID,
	).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		// Fall back to journal_entries in case payment was posted directly.
		var exists bool
		err = tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM journal_entries WHERE idempotency_key = $1)`,
			fmt.Sprintf("payment:%s:succeeded", paymentID),
		).Scan(&exists)
		if err != nil {
			return false, fmt.Errorf("applier: check parent journal entry %s: %w", paymentID, err)
		}
		return exists, nil
	}
	if err != nil {
		return false, fmt.Errorf("applier: check parent payment state %s: %w", paymentID, err)
	}
	return status == "succeeded", nil
}

// recordDisputeAlertTx surfaces a dispute_alert.created early warning without posting ledger entries.
func recordDisputeAlertTx(ctx context.Context, tx pgx.Tx, ev DecodedEvent) error {
	details, _ := json.Marshal(map[string]any{
		"webhook_id": ev.WebhookID,
		"payment_id": ev.PaymentID,
		"event_type": ev.EventType,
	})
	_, err := tx.Exec(ctx, `
		INSERT INTO drift_incidents (
			kind, severity, entity_type, entity_id,
			idempotency_key, api_minor, currency, details
		)
		VALUES ('dispute_alert', 'warning', 'dispute_alert', $1, $2, $3, $4, $5)`,
		ev.EntityID,
		fmt.Sprintf("dispute_alert:%s:created", ev.EntityID),
		ev.Amount.Minor,
		ev.Amount.Currency,
		string(details),
	)
	if err != nil {
		return fmt.Errorf("applier: insert dispute alert %s: %w", ev.EntityID, err)
	}
	return nil
}
