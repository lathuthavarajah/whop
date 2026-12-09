package applier

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/ledger"
)

// Worker consumes pending raw_events rows via SELECT ... FOR UPDATE SKIP LOCKED
// and commits balanced journal entries atomically alongside raw_events status updates.
type Worker struct {
	pool         *pgxpool.Pool
	ledger       *ledger.Store
	metrics      *Metrics
	logger       *slog.Logger
	pollInterval time.Duration
	nudgeCh      chan struct{}
	parkHook     func(ctx context.Context, tx pgx.Tx, rawEventID int64, parentID, reason string) error
	unparkHook   func(ctx context.Context, tx pgx.Tx, paymentID string) (int, error)
}

// Config configures an applier Worker.
type Config struct {
	Store        *ledger.Store
	Metrics      *Metrics
	Logger       *slog.Logger
	PollInterval time.Duration
}

// NewWorker constructs an applier Worker.
func NewWorker(cfg Config) (*Worker, error) {
	if cfg.Store == nil {
		return nil, errors.New("applier: ledger store is required")
	}
	m := cfg.Metrics
	if m == nil {
		m = NewMetrics(2048)
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	interval := cfg.PollInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	return &Worker{
		pool:         cfg.Store.Pool(),
		ledger:       cfg.Store,
		metrics:      m,
		logger:       l,
		pollInterval: interval,
		nudgeCh:      make(chan struct{}, 1),
		parkHook:     parkEventTx,
		unparkHook:   UnparkByParentTx,
	}, nil
}

// Metrics returns the worker's live telemetry collector.
func (w *Worker) Metrics() *Metrics {
	return w.metrics
}

// Nudge wakes the background Run loop without blocking.
func (w *Worker) Nudge() {
	select {
	case w.nudgeCh <- struct{}{}:
	default:
	}
}

// Run processes pending events until ctx is canceled.
func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		if _, err := w.Drain(ctx, 100); err != nil && !errors.Is(err, context.Canceled) {
			w.logger.Error("applier drain error", "err", err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.nudgeCh:
		case <-ticker.C:
		}
	}
}

// Drain processes up to maxEvents pending raw_events sequentially and returns
// the number of rows claimed.
func (w *Worker) Drain(ctx context.Context, maxEvents int) (int, error) {
	if maxEvents <= 0 {
		maxEvents = 1000
	}
	processed := 0
	for processed < maxEvents {
		claimed, err := w.ProcessOne(ctx)
		if err != nil {
			return processed, err
		}
		if !claimed {
			break
		}
		processed++
	}
	return processed, nil
}

// ProcessOne claims one pending raw_event row using FOR UPDATE SKIP LOCKED and
// applies it inside a single ACID transaction. Returns false when queue is empty.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("applier: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		rawID       int64
		webhookID   string
		webhookTS   time.Time
		receivedAt  time.Time
		payload     []byte
	)
	err = tx.QueryRow(ctx, `
		SELECT id, webhook_id, webhook_timestamp, received_at, payload
		FROM raw_events
		WHERE status = 'pending'
		ORDER BY id ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1`,
	).Scan(&rawID, &webhookID, &webhookTS, &receivedAt, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("applier: claim raw_event: %w", err)
	}

	ev, err := DecodeWebhook(webhookID, webhookTS, payload)
	if err != nil {
		if mErr := markRawStatusTx(ctx, tx, rawID, "failed", err.Error()); mErr != nil {
			return true, mErr
		}
		if err := tx.Commit(ctx); err != nil {
			return true, err
		}
		w.metrics.Failed.Add(1)
		return true, nil
	}

	tr, err := EvaluateTransition(ev, ledger.SourceWebhook)
	if err != nil {
		if mErr := markRawStatusTx(ctx, tx, rawID, "failed", err.Error()); mErr != nil {
			return true, mErr
		}
		if err := tx.Commit(ctx); err != nil {
			return true, err
		}
		w.metrics.Failed.Add(1)
		return true, nil
	}

	// Check parent readiness for child events (refund/dispute before payment.succeeded).
	if tr.RequiresPaid {
		paid, err := isPaymentSucceededTx(ctx, tx, ev.PaymentID)
		if err != nil {
			return true, err
		}
		if !paid {
			if w.parkHook != nil {
				if err := w.parkHook(ctx, tx, rawID, ev.PaymentID, "waiting_for_parent_payment"); err != nil {
					return true, err
				}
				if err := markRawStatusTx(ctx, tx, rawID, "parked", ""); err != nil {
					return true, err
				}
				if err := tx.Commit(ctx); err != nil {
					return true, err
				}
				w.metrics.Parked.Add(1)
				return true, nil
			}
			// Without parking enabled, record error clearly.
			if mErr := markRawStatusTx(ctx, tx, rawID, "failed", ParentMissingError{ParentID: ev.PaymentID}.Error()); mErr != nil {
				return true, mErr
			}
			if err := tx.Commit(ctx); err != nil {
				return true, err
			}
			w.metrics.Failed.Add(1)
			return true, nil
		}
	}

	nextRawStatus := "applied"
	switch tr.Action {
	case ActionIgnore:
		nextRawStatus = "ignored"
	case ActionStateOnly:
		if err := upsertEntityStateTx(ctx, tx, ev, tr.NextStatus, ledger.SourceWebhook); err != nil {
			return true, err
		}
	case ActionDisputeAlert:
		if err := recordDisputeAlertTx(ctx, tx, ev); err != nil {
			return true, err
		}
		if err := upsertEntityStateTx(ctx, tx, ev, tr.NextStatus, ledger.SourceWebhook); err != nil {
			return true, err
		}
	case ActionPostEntry:
		res, err := w.ledger.PostEntryTx(ctx, tx, tr.Entry)
		if err != nil {
			return true, fmt.Errorf("applier: post entry %s: %w", tr.Entry.IdempotencyKey, err)
		}
		if res.AlreadyPosted && res.ExistingSrc == ledger.SourceReconciler {
			nextRawStatus = "superseded_by_reconciler"
		}
		if err := upsertEntityStateTx(ctx, tx, ev, tr.NextStatus, ledger.SourceWebhook); err != nil {
			return true, err
		}
		if ev.EventType == "payment.succeeded" && w.unparkHook != nil {
			unparked, err := w.unparkHook(ctx, tx, ev.EntityID)
			if err != nil {
				return true, err
			}
			if unparked > 0 {
				w.metrics.Unparked.Add(int64(unparked))
			}
		}
	}

	if err := markRawStatusTx(ctx, tx, rawID, nextRawStatus, ""); err != nil {
		return true, err
	}
	if err := tx.Commit(ctx); err != nil {
		return true, fmt.Errorf("applier: commit raw_event %d: %w", rawID, err)
	}

	w.metrics.ObserveLag(time.Since(receivedAt))
	switch nextRawStatus {
	case "applied":
		w.metrics.Applied.Add(1)
	case "superseded_by_reconciler":
		w.metrics.Superseded.Add(1)
	case "ignored":
		w.metrics.Ignored.Add(1)
	}
	return true, nil
}

func markRawStatusTx(ctx context.Context, tx pgx.Tx, rawID int64, status, errMsg string) error {
	_, err := tx.Exec(ctx, `
		UPDATE raw_events
		SET status = $2,
		    applied_at = CASE WHEN $2 IN ('applied', 'superseded_by_reconciler', 'ignored') THEN NOW() ELSE applied_at END,
		    error_message = $3
		WHERE id = $1`,
		rawID, status, errMsg,
	)
	if err != nil {
		return fmt.Errorf("applier: mark raw_event %d %s: %w", rawID, status, err)
	}
	return nil
}
