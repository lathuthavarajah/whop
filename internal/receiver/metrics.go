package receiver

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics tracks webhook intake counts and recent HTTP handler latencies.
type Metrics struct {
	Received        atomic.Int64
	Verified        atomic.Int64
	Persisted       atomic.Int64
	Deduped         atomic.Int64
	RejectedSig     atomic.Int64
	RejectedPayload atomic.Int64
	StoreErrors     atomic.Int64

	mu      sync.Mutex
	samples []time.Duration
	cap     int
	next    int
	filled  bool
}

// NewMetrics creates a Metrics collector retaining up to window recent latencies.
func NewMetrics(window int) *Metrics {
	if window <= 0 {
		window = 2048
	}
	return &Metrics{
		samples: make([]time.Duration, window),
		cap:     window,
	}
}

// ObserveLatency records a single request duration in the bounded ring buffer.
func (m *Metrics) ObserveLatency(d time.Duration) {
	m.mu.Lock()
	m.samples[m.next] = d
	m.next++
	if m.next >= m.cap {
		m.next = 0
		m.filled = true
	}
	m.mu.Unlock()
}

// Snapshot is a point-in-time read of receiver telemetry.
type Snapshot struct {
	Received        int64   `json:"received"`
	Verified        int64   `json:"verified"`
	Persisted       int64   `json:"persisted"`
	Deduped         int64   `json:"deduped"`
	RejectedSig     int64   `json:"rejected_sig"`
	RejectedPayload int64   `json:"rejected_payload"`
	StoreErrors     int64   `json:"store_errors"`
	P50Ms           float64 `json:"p50_ms"`
	P99Ms           float64 `json:"p99_ms"`
}

// Snapshot returns current counters and recent p50/p99 latencies in milliseconds.
func (m *Metrics) Snapshot() Snapshot {
	snap := Snapshot{
		Received:        m.Received.Load(),
		Verified:        m.Verified.Load(),
		Persisted:       m.Persisted.Load(),
		Deduped:         m.Deduped.Load(),
		RejectedSig:     m.RejectedSig.Load(),
		RejectedPayload: m.RejectedPayload.Load(),
		StoreErrors:     m.StoreErrors.Load(),
	}

	m.mu.Lock()
	n := m.next
	if m.filled {
		n = m.cap
	}
	copied := make([]time.Duration, n)
	copy(copied, m.samples[:n])
	m.mu.Unlock()

	if len(copied) > 0 {
		slices.Sort(copied)
		snap.P50Ms = float64(percentile(copied, 50).Microseconds()) / 1000.0
		snap.P99Ms = float64(percentile(copied, 99).Microseconds()) / 1000.0
	}
	return snap
}

func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := (len(sorted)*p + 99) / 100
	if idx <= 0 {
		idx = 1
	}
	if idx > len(sorted) {
		idx = len(sorted)
	}
	return sorted[idx-1]
}
