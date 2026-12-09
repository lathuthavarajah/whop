package reconciler

import (
	"sync/atomic"
	"time"
)

// Metrics tracks cumulative reconciliation sweeps, repairs, and drift incidents.
type Metrics struct {
	RunsTotal       atomic.Int64
	RunsFailed      atomic.Int64
	EntitiesChecked atomic.Int64
	RepairsPosted   atomic.Int64
	IncidentsOpened atomic.Int64
	OrphansFetched  atomic.Int64
	LastRunUnix     atomic.Int64
	LastDurationMs  atomic.Int64
}

// NewMetrics constructs a reconciler Metrics collector.
func NewMetrics() *Metrics {
	return &Metrics{}
}

// RecordRun updates atomic counters after a reconciliation pass.
func (m *Metrics) RecordRun(sum RunSummary, dur time.Duration, failed bool) {
	m.RunsTotal.Add(1)
	if failed {
		m.RunsFailed.Add(1)
	}
	m.EntitiesChecked.Add(int64(sum.EntitiesChecked))
	m.RepairsPosted.Add(int64(sum.RepairsPosted))
	m.IncidentsOpened.Add(int64(sum.IncidentsOpened))
	m.OrphansFetched.Add(int64(sum.OrphansFetched))
	m.LastRunUnix.Store(time.Now().UTC().Unix())
	m.LastDurationMs.Store(dur.Milliseconds())
}

// Snapshot is a JSON-ready view of reconciler telemetry.
type Snapshot struct {
	RunsTotal       int64 `json:"runs_total"`
	RunsFailed      int64 `json:"runs_failed"`
	EntitiesChecked int64 `json:"entities_checked"`
	RepairsPosted   int64 `json:"repairs_posted"`
	IncidentsOpened int64 `json:"incidents_opened"`
	OrphansFetched  int64 `json:"orphans_fetched"`
	LastRunUnix     int64 `json:"last_run_unix"`
	LastDurationMs  int64 `json:"last_duration_ms"`
}

// Snapshot returns a consistent point-in-time read of metrics.
func (m *Metrics) Snapshot() Snapshot {
	return Snapshot{
		RunsTotal:       m.RunsTotal.Load(),
		RunsFailed:      m.RunsFailed.Load(),
		EntitiesChecked: m.EntitiesChecked.Load(),
		RepairsPosted:   m.RepairsPosted.Load(),
		IncidentsOpened: m.IncidentsOpened.Load(),
		OrphansFetched:  m.OrphansFetched.Load(),
		LastRunUnix:     m.LastRunUnix.Load(),
		LastDurationMs:  m.LastDurationMs.Load(),
	}
}
