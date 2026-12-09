package applier

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// parkEventTx records a child event whose parent payment has not yet succeeded.
func parkEventTx(ctx context.Context, tx pgx.Tx, rawEventID int64, parentID, reason string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO parked_events (raw_event_id, parent_id, reason, parked_at, unparked_at)
		VALUES ($1, $2, $3, NOW(), NULL)
		ON CONFLICT (raw_event_id) DO UPDATE SET
			parent_id   = EXCLUDED.parent_id,
			reason      = EXCLUDED.reason,
			parked_at   = NOW(),
			unparked_at = NULL`,
		rawEventID, parentID, reason,
	)
	if err != nil {
		return fmt.Errorf("applier: park raw_event %d for parent %s: %w", rawEventID, parentID, err)
	}
	return nil
}

// UnparkByParentTx wakes all parked child events waiting on paymentID by
// marking parked_events.unparked_at and returning their raw_events rows back
// to status='pending' inside the same transaction that committed the parent.
func UnparkByParentTx(ctx context.Context, tx pgx.Tx, paymentID string) (int, error) {
	if paymentID == "" {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
		UPDATE parked_events
		SET unparked_at = NOW()
		WHERE parent_id = $1 AND unparked_at IS NULL
		RETURNING raw_event_id`,
		paymentID,
	)
	if err != nil {
		return 0, fmt.Errorf("applier: unpark children for %s: %w", paymentID, err)
	}
	defer rows.Close()

	var rawIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return 0, fmt.Errorf("applier: scan unparked raw_event_id: %w", err)
		}
		rawIDs = append(rawIDs, id)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("applier: iterate unparked children: %w", err)
	}
	if len(rawIDs) == 0 {
		return 0, nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE raw_events
		SET status = 'pending', error_message = ''
		WHERE id = ANY($1) AND status = 'parked'`,
		rawIDs,
	); err != nil {
		return 0, fmt.Errorf("applier: requeue unparked raw_events: %w", err)
	}
	return len(rawIDs), nil
}

// ListStaleParkedParents returns distinct parent payment IDs that have child
// events still parked older than olderThan so the reconciler can fetch them directly.
func (w *Worker) ListStaleParkedParents(ctx context.Context, olderThan time.Duration) ([]string, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := w.pool.Query(ctx, `
		SELECT DISTINCT parent_id
		FROM parked_events
		WHERE unparked_at IS NULL AND parked_at <= $1
		ORDER BY parent_id`,
		cutoff,
	)
	if err != nil {
		return nil, fmt.Errorf("applier: list stale parked parents: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("applier: scan stale parent id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("applier: iterate stale parents: %w", err)
	}
	return ids, nil
}

// CountParked returns the number of currently parked child events awaiting a parent.
func (w *Worker) CountParked(ctx context.Context) (int64, error) {
	var n int64
	if err := w.pool.QueryRow(ctx, `SELECT COUNT(*) FROM parked_events WHERE unparked_at IS NULL`).Scan(&n); err != nil {
		return 0, fmt.Errorf("applier: count parked events: %w", err)
	}
	return n, nil
}
