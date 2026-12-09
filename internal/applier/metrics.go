package applier

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Metrics tracks applier outcomes and end-to-end receipt-to-ledger lag.
type Metrics struct {
	Applied    atomic.Int64
	Superseded atomic.Int64
	Parked     atomic.Int64
	Unparked   atomic.Int64
	Ignored    atomic.Int64
	Failed     atomic.Int64

	mu      sync.Mutex
	lags    []time.Duration
	cap     int
	next    int
	filled  bool
}

// NewMetrics constructs an applier Metrics collector.
func NewMetrics(window int) *Metrics {
	if window <= 0 {
		window = 2048
	}
	return &Metrics{
		lags: make([]time.Duration, window),
		cap:  window,
	}
}

// ObserveLag records duration between raw webhook receipt and ledger commit.
func (m *Metrics) ObserveLag(d time.Duration) {
	if d < 0 {
		d = 0
	}
	m.mu.Lock()
	m.lags[m.next] = d
	m.next++
	if m.next >= m.cap {
		m.next = 0
		m.filled = true
	}
	m.mu.Unlock()
}

// Snapshot is a point-in-time read of applier telemetry.
type Snapshot struct {
	Applied    int64   `json:"applied"`
	Superseded int64   `json:"superseded"`
	Parked     int64   `json:"parked"`
	Unparked   int64   `json:"unparked"`
	Ignored    int64   `json:"ignored"`
	Failed     int64   `json:"failed"`
	LagP50Ms   float64 `json:"lag_p50_ms"`
	LagP99Ms   float64 `json:"lag_p99_ms"`
}

// Snapshot returns current counters and recent p50/p99 commit lag in milliseconds.
func (m *Metrics) Snapshot() Snapshot {
	snap := Snapshot{
		Applied:    m.Applied.Load(),
		Superseded: m.Superseded.Load(),
		Parked:     m.Parked.Load(),
		Unparked:   m.Unparked.Load(),
		Ignored:    m.Ignored.Load(),
		Failed:     m.Failed.Load(),
	}

	m.mu.Lock()
	n := m.next
	if m.filled {
		n = m.cap
	}
	copied := make([]time.Duration, n)
	copy(copied, m.lags[:n])
	m.mu.Unlock()

	if len(copied) > 0 {
		slices.Sort(copied)
		snap.LagP50Ms = float64(pct(copied, 50).Microseconds()) / 1000.0
		snap.LagP99Ms = float64(pct(copied, 99).Microseconds()) / 1000.0
	}
	return snap
}

func pct(sorted []time.Duration, p int) time.Duration {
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
