package reconciler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DriftIncident represents a quarantined discrepancy or early warning alert.
type DriftIncident struct {
	ID             int64      `json:"id"`
	Kind           string     `json:"kind"`
	Severity       string     `json:"severity"`
	EntityType     string     `json:"entity_type"`
	EntityID       string     `json:"entity_id"`
	IdempotencyKey string     `json:"idempotency_key"`
	LedgerMinor    *int64     `json:"ledger_minor,omitempty"`
	APIMinor       *int64     `json:"api_minor,omitempty"`
	Currency       string     `json:"currency,omitempty"`
	Resolved       bool       `json:"resolved"`
	DetectedAt     time.Time  `json:"detected_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
}

// RunSummary captures the outcome of a single reconciliation pass.
type RunSummary struct {
	RunID           int64     `json:"run_id"`
	StartedAt       time.Time `json:"started_at"`
	FinishedAt      time.Time `json:"finished_at"`
	WatermarkFrom   time.Time `json:"watermark_from"`
	WatermarkTo     time.Time `json:"watermark_to"`
	EntitiesChecked int       `json:"entities_checked"`
	RepairsPosted   int       `json:"repairs_posted"`
	IncidentsOpened int       `json:"incidents_opened"`
	OrphansFetched  int       `json:"orphans_fetched"`
	Status          string    `json:"status"`
}

// existingPostingSummary returns the positive (debit) minor-unit total and currency
// already posted for idempotencyKey, or exists=false when no journal entry exists.
func existingPostingSummary(ctx context.Context, tx pgx.Tx, idempotencyKey string) (debitMinor int64, currency string, exists bool, err error) {
	err = tx.QueryRow(ctx, `
		SELECT p.currency, COALESCE(SUM(CASE WHEN p.amount_minor > 0 THEN p.amount_minor ELSE 0 END), 0)
		FROM journal_entries je
		JOIN postings p ON p.journal_entry_id = je.id
		WHERE je.idempotency_key = $1
		GROUP BY p.currency
		LIMIT 1`,
		idempotencyKey,
	).Scan(&currency, &debitMinor)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, fmt.Errorf("reconciler: lookup posted summary %s: %w", idempotencyKey, err)
	}
	return debitMinor, currency, true, nil
}

// quarantineMismatchTx records an open drift_incidents row when an existing
// immutable journal entry disagrees with the Whop API on amount or currency.
// Duplicate open incidents for the same idempotency_key are suppressed.
func quarantineMismatchTx(
	ctx context.Context,
	tx pgx.Tx,
	kind, entityType, entityID, idemKey string,
	ledgerMinor, apiMinor int64,
	ledgerCurr, apiCurr string,
) (bool, error) {
	var alreadyOpen bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM drift_incidents
			WHERE idempotency_key = $1 AND kind = $2 AND NOT resolved
		)`,
		idemKey, kind,
	).Scan(&alreadyOpen)
	if err != nil {
		return false, fmt.Errorf("reconciler: check open incident %s: %w", idemKey, err)
	}
	if alreadyOpen {
		return false, nil
	}

	details, _ := json.Marshal(map[string]any{
		"ledger_currency": ledgerCurr,
		"api_currency":    apiCurr,
		"ledger_minor":    ledgerMinor,
		"api_minor":       apiMinor,
	})
	_, err = tx.Exec(ctx, `
		INSERT INTO drift_incidents (
			kind, severity, entity_type, entity_id, idempotency_key,
			ledger_minor, api_minor, currency, details
		)
		VALUES ($1, 'critical', $2, $3, $4, $5, $6, $7, $8)`,
		kind, entityType, entityID, idemKey,
		ledgerMinor, apiMinor, apiCurr, string(details),
	)
	if err != nil {
		return false, fmt.Errorf("reconciler: insert drift incident %s: %w", idemKey, err)
	}
	return true, nil
}

func startRun(ctx context.Context, pool *pgxpool.Pool, from, to time.Time) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO reconcile_runs (watermark_from, watermark_to, status)
		VALUES ($1, $2, 'running')
		RETURNING id`,
		from.UTC(), to.UTC(),
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("reconciler: start run: %w", err)
	}
	return id, nil
}

func finishRun(ctx context.Context, pool *pgxpool.Pool, sum RunSummary, runErr error) error {
	status := "ok"
	errMsg := ""
	if runErr != nil {
		status = "failed"
		errMsg = runErr.Error()
	}
	_, err := pool.Exec(ctx, `
		UPDATE reconcile_runs
		SET finished_at = NOW(),
		    entities_checked = $2,
		    repairs_posted = $3,
		    incidents_opened = $4,
		    orphans_fetched = $5,
		    status = $6,
		    error_message = $7
		WHERE id = $1`,
		sum.RunID,
		sum.EntitiesChecked,
		sum.RepairsPosted,
		sum.IncidentsOpened,
		sum.OrphansFetched,
		status,
		errMsg,
	)
	if err != nil {
		return fmt.Errorf("reconciler: finish run %d: %w", sum.RunID, err)
	}
	return nil
}
