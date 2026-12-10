package api

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/reconciler"
)

// RawEventSummary is a lightweight audit view of an ingested webhook.
type RawEventSummary struct {
	ID               int64      `json:"id"`
	WebhookID        string     `json:"webhook_id"`
	EventType        string     `json:"event_type"`
	EntityID         string     `json:"entity_id"`
	Status           string     `json:"status"`
	WebhookTimestamp time.Time  `json:"webhook_timestamp"`
	ReceivedAt       time.Time  `json:"received_at"`
	AppliedAt        *time.Time `json:"applied_at,omitempty"`
	ErrorMessage     string     `json:"error_message,omitempty"`
}

// DriftReport aggregates recent reconciliation runs, open incidents, and raw event counts.
type DriftReport struct {
	OpenIncidents  []reconciler.DriftIncident `json:"open_incidents"`
	RecentRuns     []reconciler.RunSummary    `json:"recent_runs"`
	ParkedCount    int64                      `json:"parked_count"`
	Superseded     int64                      `json:"superseded_count"`
	RepairsPosted  int64                      `json:"repairs_posted_total"`
	RecentWebhooks []RawEventSummary          `json:"recent_webhooks"`
}

func queryDriftReport(ctx context.Context, pool *pgxpool.Pool) (DriftReport, error) {
	rep := DriftReport{
		OpenIncidents:  []reconciler.DriftIncident{},
		RecentRuns:     []reconciler.RunSummary{},
		RecentWebhooks: []RawEventSummary{},
	}

	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM parked_events WHERE unparked_at IS NULL`).Scan(&rep.ParkedCount)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM raw_events WHERE status = 'superseded_by_reconciler'`).Scan(&rep.Superseded)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries WHERE source = 'reconciler'`).Scan(&rep.RepairsPosted)

	incRows, err := pool.Query(ctx, `
		SELECT id, kind, severity, entity_type, entity_id, idempotency_key,
		       ledger_minor, api_minor, COALESCE(currency, ''), resolved, detected_at, resolved_at
		FROM drift_incidents
		WHERE NOT resolved
		ORDER BY detected_at DESC
		LIMIT 50`)
	if err != nil {
		return rep, fmt.Errorf("api: query open drift incidents: %w", err)
	}
	defer incRows.Close()
	for incRows.Next() {
		var inc reconciler.DriftIncident
		if err := incRows.Scan(
			&inc.ID, &inc.Kind, &inc.Severity, &inc.EntityType, &inc.EntityID, &inc.IdempotencyKey,
			&inc.LedgerMinor, &inc.APIMinor, &inc.Currency, &inc.Resolved, &inc.DetectedAt, &inc.ResolvedAt,
		); err != nil {
			return rep, fmt.Errorf("api: scan drift incident: %w", err)
		}
		rep.OpenIncidents = append(rep.OpenIncidents, inc)
	}

	runRows, err := pool.Query(ctx, `
		SELECT id, started_at, COALESCE(finished_at, started_at),
		       COALESCE(watermark_from, started_at), COALESCE(watermark_to, started_at),
		       entities_checked, repairs_posted, incidents_opened, orphans_fetched, status
		FROM reconcile_runs
		ORDER BY id DESC
		LIMIT 15`)
	if err != nil {
		return rep, fmt.Errorf("api: query reconcile runs: %w", err)
	}
	defer runRows.Close()
	for runRows.Next() {
		var r reconciler.RunSummary
		if err := runRows.Scan(
			&r.RunID, &r.StartedAt, &r.FinishedAt, &r.WatermarkFrom, &r.WatermarkTo,
			&r.EntitiesChecked, &r.RepairsPosted, &r.IncidentsOpened, &r.OrphansFetched, &r.Status,
		); err != nil {
			return rep, fmt.Errorf("api: scan reconcile run: %w", err)
		}
		rep.RecentRuns = append(rep.RecentRuns, r)
	}

	evRows, err := pool.Query(ctx, `
		SELECT id, webhook_id, event_type, entity_id, status,
		       webhook_timestamp, received_at, applied_at, error_message
		FROM raw_events
		ORDER BY id DESC
		LIMIT 25`)
	if err != nil {
		return rep, fmt.Errorf("api: query recent webhooks: %w", err)
	}
	defer evRows.Close()
	for evRows.Next() {
		var ev RawEventSummary
		if err := evRows.Scan(
			&ev.ID, &ev.WebhookID, &ev.EventType, &ev.EntityID, &ev.Status,
			&ev.WebhookTimestamp, &ev.ReceivedAt, &ev.AppliedAt, &ev.ErrorMessage,
		); err != nil {
			return rep, fmt.Errorf("api: scan raw event: %w", err)
		}
		rep.RecentWebhooks = append(rep.RecentWebhooks, ev)
	}

	return rep, nil
}
