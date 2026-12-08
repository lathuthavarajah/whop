package receiver

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func openTestPool(t *testing.T) *pgxpool.Pool {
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
	if _, err := pool.Exec(ctx, `TRUNCATE TABLE parked_events, raw_events RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate raw_events: %v", err)
	}
	return pool
}

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestHandlerVerifyAndReject(t *testing.T) {
	pool := openTestPool(t)
	now := time.Unix(1796666400, 0)
	verifier, err := whopwebhook.New("ws_receiver_test_secret", whopwebhook.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("whopwebhook.New: %v", err)
	}

	var nudges atomic.Int64
	h, err := NewHandler(Config{
		Verifier:  verifier,
		Store:     NewStore(pool),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnPersist: func() { nudges.Add(1) },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	body := loadFixture(t, "payment_succeeded.json")

	// Bad signature rejected with 401.
	badReq := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
	badReq.Header = verifier.SignHeaders("msg_01JWHOPPAY000001", now, []byte(`{"tampered":true}`))
	badRR := httptest.NewRecorder()
	h.ServeHTTP(badRR, badReq)
	if badRR.Code != http.StatusUnauthorized {
		t.Fatalf("bad sig status = %d, want 401", badRR.Code)
	}

	// Valid signed fixture persisted and triggers applier nudge.
	okReq := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
	okReq.Header = verifier.SignHeaders("msg_01JWHOPPAY000001", now, body)
	okRR := httptest.NewRecorder()
	h.ServeHTTP(okRR, okReq)
	if okRR.Code != http.StatusOK {
		t.Fatalf("valid webhook status = %d, want 200", okRR.Code)
	}
	if nudges.Load() != 1 {
		t.Fatalf("nudges = %d, want 1", nudges.Load())
	}

	snap := h.Metrics().Snapshot()
	if snap.Persisted != 1 || snap.RejectedSig != 1 || snap.Deduped != 0 {
		t.Fatalf("unexpected metrics snapshot: %+v", snap)
	}
}

func TestHandlerConcurrent50xDuplicateStorm(t *testing.T) {
	pool := openTestPool(t)
	now := time.Unix(1796666700, 0)
	verifier, _ := whopwebhook.New("ws_concurrent_secret", whopwebhook.WithClock(func() time.Time { return now }))

	var nudges atomic.Int64
	h, err := NewHandler(Config{
		Verifier:  verifier,
		Store:     NewStore(pool),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnPersist: func() { nudges.Add(1) },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	body := loadFixture(t, "refund_created.json")
	headers := verifier.SignHeaders("msg_01JWHOPREF000001", now, body)

	const workers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	badStatus := make(chan int, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(body))
			req.Header = headers.Clone()
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				badStatus <- rr.Code
			}
		}()
	}

	close(start)
	wg.Wait()
	close(badStatus)

	for code := range badStatus {
		t.Fatalf("unexpected non-200 status during duplicate storm: %d", code)
	}

	var count int64
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM raw_events WHERE webhook_id = 'msg_01JWHOPREF000001'`).Scan(&count); err != nil {
		t.Fatalf("count raw_events: %v", err)
	}
	if count != 1 {
		t.Fatalf("raw_events count = %d, want 1", count)
	}

	snap := h.Metrics().Snapshot()
	if snap.Persisted != 1 || snap.Deduped != workers-1 || nudges.Load() != 1 {
		t.Fatalf("unexpected storm metrics: %+v nudges=%d", snap, nudges.Load())
	}
}
