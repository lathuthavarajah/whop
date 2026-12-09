package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/whopclient"
)

// Config configures a Reconciler.
type Config struct {
	Store       *ledger.Store
	Client      whopclient.Client
	Applier     *applier.Worker // optional; used for orphan lookup and waking unparked children
	Metrics     *Metrics
	Logger      *slog.Logger
	Interval    time.Duration
	Lookback    time.Duration
	OrphanAge   time.Duration
}

// Reconciler sweeps the Whop REST API, repairs missed financial transitions,
// unparks orphaned child events, and quarantines immutable amount mismatches.
type Reconciler struct {
	pool      *pgxpool.Pool
	ledger    *ledger.Store
	client    whopclient.Client
	applier   *applier.Worker
	metrics   *Metrics
	logger    *slog.Logger
	interval  time.Duration
	lookback  time.Duration
	orphanAge time.Duration
}

// New constructs a Reconciler.
func New(cfg Config) (*Reconciler, error) {
	if cfg.Store == nil {
		return nil, errors.New("reconciler: ledger store is required")
	}
	if cfg.Client == nil {
		return nil, errors.New("reconciler: whop client is required")
	}
	m := cfg.Metrics
	if m == nil {
		m = NewMetrics()
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	lookback := cfg.Lookback
	if lookback <= 0 {
		lookback = 24 * time.Hour
	}
	orphanAge := cfg.OrphanAge
	if orphanAge == 0 {
		orphanAge = 10 * time.Minute
	}
	return &Reconciler{
		pool:      cfg.Store.Pool(),
		ledger:    cfg.Store,
		client:    cfg.Client,
		applier:   cfg.Applier,
		metrics:   m,
		logger:    l,
		interval:  interval,
		lookback:  lookback,
		orphanAge: orphanAge,
	}, nil
}

// Metrics returns the reconciler's live telemetry collector.
func (r *Reconciler) Metrics() *Metrics {
	return r.metrics
}

// ReconcileSince runs one full sweep over Whop API resources created at or after
// since, writing repair entries with source (typically ledger.SourceReconciler or
// ledger.SourceBackfill).
func (r *Reconciler) ReconcileSince(ctx context.Context, since time.Time, src ledger.Source) (RunSummary, error) {
	start := time.Now().UTC()
	if src == "" {
		src = ledger.SourceReconciler
	}
	runID, err := startRun(ctx, r.pool, since, start)
	if err != nil {
		return RunSummary{}, err
	}

	sum := RunSummary{
		RunID:         runID,
		StartedAt:     start,
		WatermarkFrom: since.UTC(),
		WatermarkTo:   start,
		Status:        "ok",
	}

	var runErr error
	defer func() {
		sum.FinishedAt = time.Now().UTC()
		if runErr != nil {
			sum.Status = "failed"
		}
		_ = finishRun(ctx, r.pool, sum, runErr)
		r.metrics.RecordRun(sum, sum.FinishedAt.Sub(start), runErr != nil)
	}()

	// 1. Payments first so child refunds/disputes always see their parent ready.
	payments, err := r.client.ListPayments(ctx, since)
	if err != nil {
		runErr = fmt.Errorf("reconciler: list payments: %w", err)
		return sum, runErr
	}
	for _, p := range payments {
		sum.EntitiesChecked++
		if p.Status != "succeeded" && p.Status != "completed" {
			continue
		}
		req, err := ledger.PaymentSucceededEntry(ledger.PaymentSucceededParams{
			PaymentID:  p.ID,
			Gross:      p.Amount,
			Fee:        p.Fee,
			Source:     src,
			OccurredAt: p.CreatedAt,
			Metadata:   map[string]any{"reconcile_run_id": runID},
		})
		if err != nil {
			runErr = err
			return sum, runErr
		}
		repaired, quarantined, err := r.reconcileEntry(ctx, req, p.Amount.Minor, p.Amount.Currency, true)
		if err != nil {
			runErr = err
			return sum, runErr
		}
		if repaired {
			sum.RepairsPosted++
		}
		if quarantined {
			sum.IncidentsOpened++
		}
	}

	// 2. Refunds (full and partial).
	refunds, err := r.client.ListRefunds(ctx, since)
	if err != nil {
		runErr = fmt.Errorf("reconciler: list refunds: %w", err)
		return sum, runErr
	}
	for _, rf := range refunds {
		sum.EntitiesChecked++
		if rf.Status == "failed" || rf.Status == "canceled" {
			continue
		}
		req, err := ledger.RefundCreatedEntry(ledger.RefundCreatedParams{
			RefundID:   rf.ID,
			PaymentID:  rf.PaymentID,
			Amount:     rf.Amount,
			Source:     src,
			OccurredAt: rf.CreatedAt,
			Metadata:   map[string]any{"reconcile_run_id": runID},
		})
		if err != nil {
			runErr = err
			return sum, runErr
		}
		repaired, quarantined, err := r.reconcileEntry(ctx, req, rf.Amount.Minor, rf.Amount.Currency, false)
		if err != nil {
			runErr = err
			return sum, runErr
		}
		if repaired {
			sum.RepairsPosted++
		}
		if quarantined {
			sum.IncidentsOpened++
		}
	}

	// 3. Disputes: ensure hold entry exists before posting won/lost resolution.
	disputes, err := r.client.ListDisputes(ctx, since)
	if err != nil {
		runErr = fmt.Errorf("reconciler: list disputes: %w", err)
		return sum, runErr
	}
	for _, d := range disputes {
		sum.EntitiesChecked++
		createdReq, err := ledger.DisputeCreatedEntry(ledger.DisputeParams{
			DisputeID:  d.ID,
			PaymentID:  d.PaymentID,
			Amount:     d.Amount,
			Source:     src,
			OccurredAt: d.CreatedAt,
			Metadata:   map[string]any{"reconcile_run_id": runID},
		})
		if err != nil {
			runErr = err
			return sum, runErr
		}
		rep, quar, err := r.reconcileEntry(ctx, createdReq, d.Amount.Minor, d.Amount.Currency, false)
		if err != nil {
			runErr = err
			return sum, runErr
		}
		if rep {
			sum.RepairsPosted++
		}
		if quar {
			sum.IncidentsOpened++
		}

		switch d.Status {
		case "won":
			wonReq, err := ledger.DisputeWonEntry(ledger.DisputeParams{
				DisputeID:  d.ID,
				PaymentID:  d.PaymentID,
				Amount:     d.Amount,
				Source:     src,
				OccurredAt: d.CreatedAt,
				Metadata:   map[string]any{"reconcile_run_id": runID},
			})
			if err != nil {
				runErr = err
				return sum, runErr
			}
			rep, quar, err := r.reconcileEntry(ctx, wonReq, d.Amount.Minor, d.Amount.Currency, false)
			if err != nil {
				runErr = err
				return sum, runErr
			}
			if rep {
				sum.RepairsPosted++
			}
			if quar {
				sum.IncidentsOpened++
			}
		case "lost":
			lostReq, err := ledger.DisputeLostEntry(ledger.DisputeParams{
				DisputeID:  d.ID,
				PaymentID:  d.PaymentID,
				Amount:     d.Amount,
				DisputeFee: d.Fee,
				Source:     src,
				OccurredAt: d.CreatedAt,
				Metadata:   map[string]any{"reconcile_run_id": runID},
			})
			if err != nil {
				runErr = err
				return sum, runErr
			}
			expectedDebit := d.Amount.Minor + d.Fee.Minor
			rep, quar, err := r.reconcileEntry(ctx, lostReq, expectedDebit, d.Amount.Currency, false)
			if err != nil {
				runErr = err
				return sum, runErr
			}
			if rep {
				sum.RepairsPosted++
			}
			if quar {
				sum.IncidentsOpened++
			}
		}
	}

	// 4. Payouts (ensure paid exists before posting reversed).
	payouts, err := r.client.ListPayouts(ctx, since)
	if err != nil {
		runErr = fmt.Errorf("reconciler: list payouts: %w", err)
		return sum, runErr
	}
	for _, po := range payouts {
		sum.EntitiesChecked++
		if po.Status != "paid" && po.Status != "reversed" {
			continue
		}
		paidReq, err := ledger.PayoutPaidEntry(ledger.PayoutParams{
			PayoutID:   po.ID,
			Amount:     po.Amount,
			Source:     src,
			OccurredAt: po.CreatedAt,
			Metadata:   map[string]any{"reconcile_run_id": runID},
		})
		if err != nil {
			runErr = err
			return sum, runErr
		}
		rep, quar, err := r.reconcileEntry(ctx, paidReq, po.Amount.Minor, po.Amount.Currency, false)
		if err != nil {
			runErr = err
			return sum, runErr
		}
		if rep {
			sum.RepairsPosted++
		}
		if quar {
			sum.IncidentsOpened++
		}

		if po.Status == "reversed" {
			revReq, err := ledger.PayoutReversedEntry(ledger.PayoutParams{
				PayoutID:   po.ID,
				Amount:     po.Amount,
				Source:     src,
				OccurredAt: po.CreatedAt,
				Metadata:   map[string]any{"reconcile_run_id": runID},
			})
			if err != nil {
				runErr = err
				return sum, runErr
			}
			rep, quar, err := r.reconcileEntry(ctx, revReq, po.Amount.Minor, po.Amount.Currency, false)
			if err != nil {
				runErr = err
				return sum, runErr
			}
			if rep {
				sum.RepairsPosted++
			}
			if quar {
				sum.IncidentsOpened++
			}
		}
	}

	// 5. Transfers.
	transfers, err := r.client.ListTransfers(ctx, since)
	if err != nil {
		runErr = fmt.Errorf("reconciler: list transfers: %w", err)
		return sum, runErr
	}
	for _, tr := range transfers {
		sum.EntitiesChecked++
		if tr.Status != "completed" && tr.Status != "succeeded" {
			continue
		}
		trReq, err := ledger.TransferCompletedEntry(ledger.TransferParams{
			TransferID: tr.ID,
			Amount:     tr.Amount,
			Inbound:    tr.Inbound,
			Source:     src,
			OccurredAt: tr.CreatedAt,
			Metadata:   map[string]any{"reconcile_run_id": runID},
		})
		if err != nil {
			runErr = err
			return sum, runErr
		}
		rep, quar, err := r.reconcileEntry(ctx, trReq, tr.Amount.Minor, tr.Amount.Currency, false)
		if err != nil {
			runErr = err
			return sum, runErr
		}
		if rep {
			sum.RepairsPosted++
		}
		if quar {
			sum.IncidentsOpened++
		}
	}

	return sum, nil
}

// reconcileEntry compares req against the ledger inside one transaction:
// - if missing, posts repair entry (and unparks child events if payment.succeeded)
// - if already posted with matching amount/currency, no-ops cleanly
// - if already posted with different amount/currency, quarantines into drift_incidents
func (r *Reconciler) reconcileEntry(
	ctx context.Context,
	req ledger.EntryRequest,
	expectedDebitMinor int64,
	expectedCurrency string,
	isPaymentSucceeded bool,
) (repaired bool, quarantined bool, err error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, false, fmt.Errorf("reconciler: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ledgerMinor, ledgerCurr, exists, err := existingPostingSummary(ctx, tx, req.IdempotencyKey)
	if err != nil {
		return false, false, err
	}

	if exists {
		if ledgerCurr != expectedCurrency {
			opened, err := quarantineMismatchTx(ctx, tx, "currency_mismatch", req.EntityType, req.EntityID, req.IdempotencyKey, ledgerMinor, expectedDebitMinor, ledgerCurr, expectedCurrency)
			if err != nil {
				return false, false, err
			}
			if err := tx.Commit(ctx); err != nil {
				return false, false, err
			}
			return false, opened, nil
		}
		if ledgerMinor != expectedDebitMinor {
			opened, err := quarantineMismatchTx(ctx, tx, "amount_mismatch", req.EntityType, req.EntityID, req.IdempotencyKey, ledgerMinor, expectedDebitMinor, ledgerCurr, expectedCurrency)
			if err != nil {
				return false, false, err
			}
			if err := tx.Commit(ctx); err != nil {
				return false, false, err
			}
			return false, opened, nil
		}
		return false, false, nil
	}

	res, err := r.ledger.PostEntryTx(ctx, tx, req)
	if err != nil {
		return false, false, err
	}
	if !res.AlreadyPosted {
		repaired = true
	}

	if isPaymentSucceeded {
		if err := upsertPaidStateTx(ctx, tx, req.EntityID, expectedCurrency, expectedDebitMinor, req.Source); err != nil {
			return false, false, err
		}
		unparked, err := applier.UnparkByParentTx(ctx, tx, req.EntityID)
		if err != nil {
			return false, false, err
		}
		if unparked > 0 && r.applier != nil {
			defer r.applier.Nudge()
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, false, fmt.Errorf("reconciler: commit %s: %w", req.IdempotencyKey, err)
	}
	return repaired, false, nil
}

func upsertPaidStateTx(ctx context.Context, tx pgx.Tx, paymentID, currency string, amountMinor int64, src ledger.Source) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO entity_states (entity_type, entity_id, parent_id, status, currency, amount_minor, fee_minor, last_source, updated_at)
		VALUES ('payment', $1, '', 'succeeded', $2, $3, 0, $4, NOW())
		ON CONFLICT (entity_type, entity_id) DO UPDATE SET
			status = 'succeeded',
			last_source = EXCLUDED.last_source,
			updated_at = NOW()`,
		paymentID, currency, amountMinor, string(src),
	)
	return err
}

// RescueOrphans looks up any parent payments whose child events have been parked
// longer than r.orphanAge, fetches each payment directly via GetPayment, repairs
// it if settled, and unparks its children immediately.
func (r *Reconciler) RescueOrphans(ctx context.Context) (int, error) {
	if r.applier == nil {
		return 0, nil
	}
	parentIDs, err := r.applier.ListStaleParkedParents(ctx, r.orphanAge)
	if err != nil {
		return 0, err
	}

	rescued := 0
	for _, pid := range parentIDs {
		p, err := r.client.GetPayment(ctx, pid)
		if err != nil {
			r.logger.Warn("reconciler orphan fetch failed", "payment_id", pid, "err", err)
			continue
		}
		if p.Status != "succeeded" && p.Status != "completed" {
			continue
		}
		req, err := ledger.PaymentSucceededEntry(ledger.PaymentSucceededParams{
			PaymentID:  p.ID,
			Gross:      p.Amount,
			Fee:        p.Fee,
			Source:     ledger.SourceReconciler,
			OccurredAt: p.CreatedAt,
			Metadata:   map[string]any{"orphan_rescue": true},
		})
		if err != nil {
			return rescued, err
		}
		repaired, _, err := r.reconcileEntry(ctx, req, p.Amount.Minor, p.Amount.Currency, true)
		if err != nil {
			return rescued, err
		}
		if repaired {
			rescued++
		}
	}
	return rescued, nil
}

// ReconcileOnce runs a standard reconciliation sweep over the configured lookback
// window plus stale-orphan escalation.
func (r *Reconciler) ReconcileOnce(ctx context.Context) (RunSummary, error) {
	orphans, err := r.RescueOrphans(ctx)
	if err != nil {
		return RunSummary{}, err
	}
	since := time.Now().UTC().Add(-r.lookback)
	sum, err := r.ReconcileSince(ctx, since, ledger.SourceReconciler)
	sum.OrphansFetched = orphans
	if orphans > 0 && err == nil {
		_, _ = r.pool.Exec(ctx, `UPDATE reconcile_runs SET orphans_fetched = $2 WHERE id = $1`, sum.RunID, orphans)
	}
	return sum, err
}

// Backfill imports all historical Whop resources starting from since (zero time = all history).
func (r *Reconciler) Backfill(ctx context.Context, since time.Time) (RunSummary, error) {
	return r.ReconcileSince(ctx, since, ledger.SourceBackfill)
}

// Run executes ReconcileOnce on r.interval until ctx is canceled.
func (r *Reconciler) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			sum, err := r.ReconcileOnce(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				r.logger.Error("scheduled reconcile failed", "err", err)
				continue
			}
			r.logger.Info("reconcile sweep finished",
				"run_id", sum.RunID,
				"checked", sum.EntitiesChecked,
				"repairs", sum.RepairsPosted,
				"incidents", sum.IncidentsOpened,
				"orphans", sum.OrphansFetched,
			)
		}
	}
}
