package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
)

// TelemetrySnapshot combines live receiver, applier, and reconciler metrics.
type TelemetrySnapshot struct {
	Receiver   receiver.Snapshot   `json:"receiver"`
	Applier    applier.Snapshot    `json:"applier"`
	Reconciler reconciler.Snapshot `json:"reconciler"`
}

func (s *Server) telemetrySnapshot() TelemetrySnapshot {
	var snap TelemetrySnapshot
	if s.receiver != nil {
		snap.Receiver = s.receiver.Metrics().Snapshot()
	}
	if s.applier != nil {
		snap.Applier = s.applier.Metrics().Snapshot()
	}
	if s.reconciler != nil {
		snap.Reconciler = s.reconciler.Metrics().Snapshot()
	}
	return snap
}

func (s *Server) handleTelemetry(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.telemetrySnapshot())
}

// handlePrometheusMetrics exposes receiver, applier, and reconciler counters
// in standard Prometheus text exposition format (0.0.4) with zero dependencies.
func (s *Server) handlePrometheusMetrics(w http.ResponseWriter, _ *http.Request) {
	snap := s.telemetrySnapshot()
	var b strings.Builder

	writeCounter := func(name, help string, val int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, val)
	}
	writeGauge := func(name, help string, val float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n%s %.3f\n", name, help, name, name, val)
	}

	writeCounter("whop_ledger_webhooks_received_total", "Total HTTP requests received at /webhooks/whop", snap.Receiver.Received)
	writeCounter("whop_ledger_webhooks_verified_total", "Webhooks passing Standard Webhooks signature verification", snap.Receiver.Verified)
	writeCounter("whop_ledger_webhooks_persisted_total", "Unique raw webhooks persisted to Postgres", snap.Receiver.Persisted)
	writeCounter("whop_ledger_webhooks_deduped_total", "Duplicate webhooks dropped at transport layer", snap.Receiver.Deduped)
	writeCounter("whop_ledger_webhooks_rejected_sig_total", "Webhooks rejected for invalid signature or stale timestamp", snap.Receiver.RejectedSig)
	writeGauge("whop_ledger_ingest_p50_ms", "Recent webhook HTTP intake p50 latency in milliseconds", snap.Receiver.P50Ms)
	writeGauge("whop_ledger_ingest_p99_ms", "Recent webhook HTTP intake p99 latency in milliseconds", snap.Receiver.P99Ms)

	writeCounter("whop_ledger_applier_applied_total", "Raw events applied to the ledger by the worker", snap.Applier.Applied)
	writeCounter("whop_ledger_applier_superseded_total", "Delayed webhooks superseded by prior reconciliation", snap.Applier.Superseded)
	writeCounter("whop_ledger_applier_parked_total", "Out-of-order child events parked awaiting parent payment", snap.Applier.Parked)
	writeCounter("whop_ledger_applier_unparked_total", "Parked child events woken when parent payment committed", snap.Applier.Unparked)
	writeGauge("whop_ledger_commit_lag_p50_ms", "Receipt-to-ledger commit p50 lag in milliseconds", snap.Applier.LagP50Ms)
	writeGauge("whop_ledger_commit_lag_p99_ms", "Receipt-to-ledger commit p99 lag in milliseconds", snap.Applier.LagP99Ms)

	writeCounter("whop_ledger_reconcile_runs_total", "Total reconciliation sweeps executed", snap.Reconciler.RunsTotal)
	writeCounter("whop_ledger_reconcile_repairs_total", "Missing journal entries repaired by reconciler", snap.Reconciler.RepairsPosted)
	writeCounter("whop_ledger_reconcile_incidents_total", "Quarantined drift incidents opened", snap.Reconciler.IncidentsOpened)
	writeCounter("whop_ledger_reconcile_orphans_fetched_total", "Stale parked parent payments fetched via targeted API lookup", snap.Reconciler.OrphansFetched)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}
