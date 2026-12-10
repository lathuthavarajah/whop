package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"time"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
	"github.com/lathuthavarajah/whop/internal/whopclient"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

// StepLog records one human-readable milestone during a chaos scenario.
type StepLog struct {
	Step   string `json:"step"`
	Detail string `json:"detail"`
}

// ScenarioReport summarizes what faults were injected and how the ledger recovered.
type ScenarioReport struct {
	Scenario         string    `json:"scenario"`
	Title            string    `json:"title"`
	StartedAt        time.Time `json:"started_at"`
	DurationMs       int64     `json:"duration_ms"`
	WebhooksSent     int       `json:"webhooks_sent"`
	WebhooksDropped  int       `json:"webhooks_dropped"`
	DuplicatesFired  int       `json:"duplicates_fired"`
	RepairsPosted    int       `json:"repairs_posted"`
	SupersededCount  int64     `json:"superseded_count"`
	ParkedObserved   int64     `json:"parked_observed"`
	Balanced         bool      `json:"balanced"`
	PaymentIDs       []string  `json:"payment_ids"`
	Steps            []StepLog `json:"steps"`
}

// Runner executes real ws_-signed fault scenarios against the live receiver,
// Postgres ledger, applier, and reconciler.
type Runner struct {
	verifier   *whopwebhook.Verifier
	receiver   *receiver.Handler
	applier    *applier.Worker
	reconciler *reconciler.Reconciler
	ledger     *ledger.Store
	sim        *whopclient.Simulator
	seq        atomic.Int64
}

// NewRunner wires a Chaos Runner around live service components.
func NewRunner(
	verifier *whopwebhook.Verifier,
	recHandler *receiver.Handler,
	worker *applier.Worker,
	rec *reconciler.Reconciler,
	store *ledger.Store,
	sim *whopclient.Simulator,
) *Runner {
	return &Runner{
		verifier:   verifier,
		receiver:   recHandler,
		applier:    worker,
		reconciler: rec,
		ledger:     store,
		sim:        sim,
	}
}

func (r *Runner) nextID(prefix string) string {
	n := r.seq.Add(1)
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UTC().Unix()%100000, n)
}

// sendSignedWebhook posts a genuinely ws_-signed HTTP request straight into POST /webhooks/whop.
func (r *Runner) sendSignedWebhook(ctx context.Context, msgID, eventType string, data map[string]any) (int, error) {
	now := time.Now().UTC()
	body, err := json.Marshal(map[string]any{
		"id":               msgID,
		"type":             eventType,
		"api_version":      "v1",
		"api_version_date": whopclient.DefaultAPIVersionDate,
		"timestamp":        now.Format(time.RFC3339),
		"account_id":       "biz_chaos_lab",
		"data":             data,
	})
	if err != nil {
		return 0, err
	}
	req := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body)).WithContext(ctx)
	req.Header = r.verifier.SignHeaders(msgID, now, body)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	r.receiver.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		return rr.Code, fmt.Errorf("chaos: receiver returned %d: %s", rr.Code, rr.Body.String())
	}
	return rr.Code, nil
}

// Reset truncates sandbox tables and clears simulator state for clean re-runs.
func (r *Runner) Reset(ctx context.Context) error {
	const stmt = `
TRUNCATE TABLE
	postings, journal_entries, parked_events, raw_events,
	entity_states, reconcile_runs, drift_incidents, accounts
RESTART IDENTITY CASCADE;`
	if _, err := r.ledger.Pool().Exec(ctx, stmt); err != nil {
		return fmt.Errorf("chaos: reset tables: %w", err)
	}
	if r.sim != nil {
		r.sim.Reset()
	}
	return nil
}
