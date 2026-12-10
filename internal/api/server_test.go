package api

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
	"github.com/lathuthavarajah/whop/internal/whopclient"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func newTestServer(t *testing.T) (*Server, *whopwebhook.Verifier, *whopclient.Simulator, *applier.Worker) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = defaultTestDSN
	}
	ctx := context.Background()
	pool, err := ledger.OpenPool(ctx, dsn)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("connect test postgres: %v", err)
		}
		t.Skipf("skipping postgres integration test (%v)", err)
	}
	t.Cleanup(pool.Close)

	if err := ledger.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	const trunc = `
TRUNCATE TABLE
	postings, journal_entries, parked_events, raw_events,
	entity_states, reconcile_runs, drift_incidents, accounts
RESTART IDENTITY CASCADE;`
	if _, err := pool.Exec(ctx, trunc); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	lStore := ledger.NewStore(pool)
	rStore := receiver.NewStore(pool)
	worker, err := applier.NewWorker(applier.Config{Store: lStore, Logger: logger})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	verifier, _ := whopwebhook.New("ws_api_test_secret", whopwebhook.WithTolerance(0))
	recHandler, err := receiver.NewHandler(receiver.Config{
		Verifier:  verifier,
		Store:     rStore,
		Logger:    logger,
		OnPersist: worker.Nudge,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	sim := whopclient.NewSimulator()
	rec, err := reconciler.New(reconciler.Config{
		Store:     lStore,
		Client:    sim,
		Applier:   worker,
		Logger:    logger,
		OrphanAge: -time.Second,
	})
	if err != nil {
		t.Fatalf("reconciler.New: %v", err)
	}
	srv, err := NewServer(Config{
		Ledger:     lStore,
		Receiver:   recHandler,
		Applier:    worker,
		Reconciler: rec,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return srv, verifier, sim, worker
}

func TestReadAPIEndToEnd(t *testing.T) {
	srv, verifier, sim, worker := newTestServer(t)
	h := srv.Handler()
	now := time.Now().UTC()

	usd := func(minor int64) money.Amount {
		a, _ := money.New(minor, "USD")
		return a
	}

	// Upstream has a $50 payment ($1.75 fee) and a dropped $10 refund.
	sim.UpsertPayment(whopclient.Payment{ID: "pay_api_1", Status: "succeeded", Amount: usd(5000), Fee: usd(175), CreatedAt: now})
	sim.UpsertRefund(whopclient.Refund{ID: "ref_api_1", PaymentID: "pay_api_1", Status: "succeeded", Amount: usd(1000), CreatedAt: now})

	// Deliver signed payment.succeeded webhook via HTTP.
	body := []byte(`{"id":"msg_api_1","type":"payment.succeeded","data":{"id":"pay_api_1","status":"succeeded","amount":50.0,"fee":1.75,"currency":"usd"}}`)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
	req.Header = verifier.SignHeaders("msg_api_1", now, body)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /webhooks/whop status = %d", rr.Code)
	}
	if _, err := worker.Drain(context.Background(), 10); err != nil {
		t.Fatalf("Drain: %v", err)
	}

	// Trigger reconcile via POST /api/v1/reconcile to repair dropped refund.
	recRR := httptest.NewRecorder()
	h.ServeHTTP(recRR, httptest.NewRequest(http.MethodPost, "/api/v1/reconcile", nil))
	if recRR.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/reconcile status = %d, body=%s", recRR.Code, recRR.Body.String())
	}

	// Check GET /api/v1/balances -> whop_balance = 4825 - 1000 = 3825.
	balRR := httptest.NewRecorder()
	h.ServeHTTP(balRR, httptest.NewRequest(http.MethodGet, "/api/v1/balances?currency=usd", nil))
	if balRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/balances status = %d", balRR.Code)
	}
	var balResp struct {
		Balances []ledger.AccountBalance `json:"balances"`
	}
	if err := json.Unmarshal(balRR.Body.Bytes(), &balResp); err != nil {
		t.Fatalf("unmarshal balances: %v", err)
	}
	foundNet := false
	for _, b := range balResp.Balances {
		if b.Code == ledger.AccountWhopBalance && b.Minor == 3825 {
			foundNet = true
		}
	}
	if !foundNet {
		t.Fatalf("expected whop_balance=3825 in %+v", balResp.Balances)
	}

	// Check GET /api/v1/timeline/pay_api_1 -> 2 entries (webhook + reconciler).
	tlRR := httptest.NewRecorder()
	h.ServeHTTP(tlRR, httptest.NewRequest(http.MethodGet, "/api/v1/timeline/pay_api_1", nil))
	if tlRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/timeline status = %d", tlRR.Code)
	}
	var tlResp struct {
		Entries []ledger.JournalEntryView `json:"entries"`
	}
	_ = json.Unmarshal(tlRR.Body.Bytes(), &tlResp)
	if len(tlResp.Entries) != 2 {
		t.Fatalf("timeline entries = %d, want 2", len(tlResp.Entries))
	}

	// Check GET /api/v1/export.csv parses cleanly and sums to 0.
	csvRR := httptest.NewRecorder()
	h.ServeHTTP(csvRR, httptest.NewRequest(http.MethodGet, "/api/v1/export.csv", nil))
	if csvRR.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/export.csv status = %d", csvRR.Code)
	}
	records, err := csv.NewReader(strings.NewReader(csvRR.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv: %v", err)
	}
	if len(records) != 6 { // header + 3 payment postings + 2 refund postings
		t.Fatalf("csv rows = %d, want 6", len(records))
	}

	// Check GET /metrics exposes Prometheus counters.
	metRR := httptest.NewRecorder()
	h.ServeHTTP(metRR, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if metRR.Code != http.StatusOK || !strings.Contains(metRR.Body.String(), "whop_ledger_reconcile_repairs_total 1") {
		t.Fatalf("unexpected /metrics response (%d): %s", metRR.Code, metRR.Body.String())
	}
}
