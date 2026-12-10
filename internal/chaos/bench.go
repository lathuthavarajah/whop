package chaos

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

// BenchConfig configures a concurrent webhook ingest and ledger commit benchmark.
type BenchConfig struct {
	UniquePayments  int
	DuplicateFactor int
	Concurrency     int
}

// BenchResult reports real measured ingest latency, throughput, commit lag, and accuracy.
type BenchResult struct {
	TotalRequests     int     `json:"total_requests"`
	UniquePayments    int     `json:"unique_payments"`
	DuplicateFactor   int     `json:"duplicate_factor"`
	Concurrency       int     `json:"concurrency"`
	IngestDurationMs  int64   `json:"ingest_duration_ms"`
	ThroughputRPS     float64 `json:"throughput_rps"`
	IngestP50Ms       float64 `json:"ingest_p50_ms"`
	IngestP99Ms       float64 `json:"ingest_p99_ms"`
	DrainDurationMs   int64   `json:"drain_duration_ms"`
	JournalEntries    int64   `json:"journal_entries"`
	DoubleCounted     int64   `json:"double_counted"`
	LedgerBalanced    bool    `json:"ledger_balanced"`
}

// RunBenchmark drives real ws_-signed POST /webhooks/whop traffic concurrently
// into Postgres 16 and measures intake throughput, p50/p99 latency, and zero double-counting.
func RunBenchmark(
	ctx context.Context,
	verifier *whopwebhook.Verifier,
	recHandler *receiver.Handler,
	worker *applier.Worker,
	store *ledger.Store,
	cfg BenchConfig,
) (BenchResult, error) {
	if cfg.UniquePayments <= 0 {
		cfg.UniquePayments = 200
	}
	if cfg.DuplicateFactor <= 0 {
		cfg.DuplicateFactor = 5
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 16
	}

	type job struct {
		msgID   string
		body    []byte
		headers http.Header
	}

	now := time.Now().UTC()
	total := cfg.UniquePayments * cfg.DuplicateFactor
	jobs := make([]job, 0, total)
	for i := 0; i < cfg.UniquePayments; i++ {
		payID := fmt.Sprintf("pay_bench_%d_%d", now.Unix(), i)
		msgID := fmt.Sprintf("msg_bench_%d_%d", now.Unix(), i)
		body, _ := json.Marshal(map[string]any{
			"id":        msgID,
			"type":      "payment.succeeded",
			"timestamp": now.Format(time.RFC3339),
			"data": map[string]any{
				"id": payID, "status": "succeeded", "amount": 20.0, "fee": 0.60, "currency": "usd",
			},
		})
		hdr := verifier.SignHeaders(msgID, now, body)
		for d := 0; d < cfg.DuplicateFactor; d++ {
			jobs = append(jobs, job{msgID: msgID, body: body, headers: hdr})
		}
	}

	jobCh := make(chan job, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	latencies := make([]time.Duration, len(jobs))
	var idx atomic.Int64
	var errCount atomic.Int64

	start := time.Now()
	var wg sync.WaitGroup
	for w := 0; w < cfg.Concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobCh {
				t0 := time.Now()
				req := httptest.NewRequest(http.MethodPost, "/webhooks/whop", bytes.NewReader(j.body)).WithContext(ctx)
				req.Header = j.headers.Clone()
				rr := httptest.NewRecorder()
				recHandler.ServeHTTP(rr, req)
				if rr.Code != http.StatusOK {
					errCount.Add(1)
				}
				slot := idx.Add(1) - 1
				if int(slot) < len(latencies) {
					latencies[slot] = time.Since(t0)
				}
			}
		}()
	}
	wg.Wait()
	ingestDur := time.Since(start)

	if errCount.Load() > 0 {
		return BenchResult{}, fmt.Errorf("chaos bench: %d requests failed", errCount.Load())
	}

	drainStart := time.Now()
	if _, err := worker.Drain(ctx, cfg.UniquePayments*2); err != nil {
		return BenchResult{}, fmt.Errorf("chaos bench drain: %w", err)
	}
	drainDur := time.Since(drainStart)

	inv, err := store.CheckInvariants(ctx)
	if err != nil {
		return BenchResult{}, err
	}

	slices.Sort(latencies)
	p50 := latencies[(len(latencies)*50)/100]
	p99Idx := (len(latencies)*99 + 99) / 100
	if p99Idx >= len(latencies) {
		p99Idx = len(latencies) - 1
	}
	p99 := latencies[p99Idx]

	rps := float64(total) / ingestDur.Seconds()
	doubleCounted := inv.EntryCount - int64(cfg.UniquePayments)
	if doubleCounted < 0 {
		doubleCounted = 0
	}

	return BenchResult{
		TotalRequests:    total,
		UniquePayments:   cfg.UniquePayments,
		DuplicateFactor:  cfg.DuplicateFactor,
		Concurrency:      cfg.Concurrency,
		IngestDurationMs: ingestDur.Milliseconds(),
		ThroughputRPS:    rps,
		IngestP50Ms:      float64(p50.Microseconds()) / 1000.0,
		IngestP99Ms:      float64(p99.Microseconds()) / 1000.0,
		DrainDurationMs:  drainDur.Milliseconds(),
		JournalEntries:   inv.EntryCount,
		DoubleCounted:    doubleCounted,
		LedgerBalanced:   inv.Balanced,
	}, nil
}
