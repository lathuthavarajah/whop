package applier

import (
	"context"
	"fmt"
	"time"
)

// ReplayStats reports the result of replaying stored raw_events.
type ReplayStats struct {
	Requeued  int64 `json:"requeued"`
	Processed int   `json:"processed"`
}

// ReplaySince marks raw_events received at or after since as pending and drains
// them through the applier. Because journal_entries enforces UNIQUE(idempotency_key),
// replaying already-applied events is strictly idempotent and repairs any previously
// failed or skipped rows.
func (w *Worker) ReplaySince(ctx context.Context, since time.Time) (ReplayStats, error) {
	tag, err := w.pool.Exec(ctx, `
		UPDATE raw_events
		SET status = 'pending', error_message = ''
		WHERE received_at >= $1 AND status <> 'pending'`,
		since.UTC(),
	)
	if err != nil {
		return ReplayStats{}, fmt.Errorf("applier: requeue raw_events since %s: %w", since.Format(time.RFC3339), err)
	}

	processed, err := w.Drain(ctx, 10000)
	if err != nil {
		return ReplayStats{Requeued: tag.RowsAffected(), Processed: processed}, err
	}
	return ReplayStats{
		Requeued:  tag.RowsAffected(),
		Processed: processed,
	}, nil
}
