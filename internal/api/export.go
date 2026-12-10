package api

import (
	"encoding/csv"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/lathuthavarajah/whop/internal/ledger"
)

func (s *Server) handleDrift(w http.ResponseWriter, r *http.Request) {
	rep, err := queryDriftReport(r.Context(), s.ledger.Pool())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleReconcileTrigger(w http.ResponseWriter, r *http.Request) {
	if s.reconciler == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "reconciler not configured")
		return
	}
	sum, err := s.reconciler.ReconcileOnce(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.applier != nil {
		_, _ = s.applier.Drain(r.Context(), 500)
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleExportCSV(w http.ResponseWriter, r *http.Request) {
	entries, err := s.ledger.ListEntries(r.Context(), "", 500)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="whop-ledger-entries.csv"`)
	w.WriteHeader(http.StatusOK)
	_ = WriteLedgerCSV(w, entries)
}

// WriteLedgerCSV writes balanced double-entry ledger postings in a flat
// accountant-ready CSV format (one row per posting leg).
func WriteLedgerCSV(w io.Writer, entries []ledger.JournalEntryView) error {
	cw := csv.NewWriter(w)
	header := []string{
		"entry_id", "occurred_at", "posted_at", "event_type", "source",
		"payment_id", "entity_type", "entity_id", "idempotency_key",
		"account", "kind", "currency", "amount_minor", "amount_decimal",
	}
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, e := range entries {
		for _, p := range e.Postings {
			row := []string{
				strconv.FormatInt(e.ID, 10),
				e.OccurredAt.UTC().Format(time.RFC3339),
				e.PostedAt.UTC().Format(time.RFC3339),
				e.EventType,
				string(e.Source),
				e.PaymentID,
				e.EntityType,
				e.EntityID,
				e.IdempotencyKey,
				string(p.Account),
				p.Kind,
				p.Currency,
				strconv.FormatInt(p.Minor, 10),
				p.Decimal,
			}
			if err := cw.Write(row); err != nil {
				return err
			}
		}
	}
	cw.Flush()
	return cw.Error()
}
