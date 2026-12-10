package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/lathuthavarajah/whop/internal/applier"
	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/reconciler"
)

// Server exposes the webhook intake endpoint, Read API, CSV export, metrics,
// and optional interactive Chaos Lab / embedded dashboard.
type Server struct {
	ledger     *ledger.Store
	receiver   *receiver.Handler
	applier    *applier.Worker
	reconciler *reconciler.Reconciler
	logger     *slog.Logger
	mux        *http.ServeMux
	extraHooks []func(*http.ServeMux)
}

// Config configures an HTTP API Server.
type Config struct {
	Ledger     *ledger.Store
	Receiver   *receiver.Handler
	Applier    *applier.Worker
	Reconciler *reconciler.Reconciler
	Logger     *slog.Logger
	StaticFS   http.Handler // optional embedded web dashboard mounted at /
}

// NewServer constructs and wires all HTTP routes for whop-ledger.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Ledger == nil {
		return nil, errors.New("api: ledger store is required")
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}

	s := &Server{
		ledger:     cfg.Ledger,
		receiver:   cfg.Receiver,
		applier:    cfg.Applier,
		reconciler: cfg.Reconciler,
		logger:     l,
		mux:        http.NewServeMux(),
	}

	s.registerRoutes(cfg.StaticFS)
	return s, nil
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// RegisterRoute allows sibling packages (e.g. Chaos Lab) to attach additional routes cleanly.
func (s *Server) RegisterRoute(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
}

func (s *Server) registerRoutes(staticFS http.Handler) {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	if s.receiver != nil {
		s.mux.Handle("POST /webhooks/whop", s.receiver)
	}

	s.mux.HandleFunc("GET /api/v1/balances", s.handleBalances)
	s.mux.HandleFunc("GET /api/v1/entries", s.handleEntries)
	s.mux.HandleFunc("GET /api/v1/timeline/{payment_id}", s.handleTimeline)
	s.mux.HandleFunc("GET /api/v1/invariants", s.handleInvariants)
	s.mux.HandleFunc("GET /api/v1/drift", s.handleDrift)
	s.mux.HandleFunc("POST /api/v1/reconcile", s.handleReconcileTrigger)
	s.mux.HandleFunc("GET /api/v1/export.csv", s.handleExportCSV)
	s.mux.HandleFunc("GET /api/v1/telemetry", s.handleTelemetry)
	s.mux.HandleFunc("GET /metrics", s.handlePrometheusMetrics)

	for _, fn := range s.extraHooks {
		fn(s.mux)
	}

	if staticFS != nil {
		s.mux.Handle("/", staticFS)
	}
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.ledger.Pool().Ping(r.Context()); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleBalances(w http.ResponseWriter, r *http.Request) {
	curr := strings.TrimSpace(r.URL.Query().Get("currency"))
	bals, err := s.ledger.Balances(r.Context(), curr)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if bals == nil {
		bals = []ledger.AccountBalance{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"balances": bals})
}

func (s *Server) handleEntries(w http.ResponseWriter, r *http.Request) {
	paymentID := strings.TrimSpace(r.URL.Query().Get("payment_id"))
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := s.ledger.ListEntries(r.Context(), paymentID, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []ledger.JournalEntryView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	paymentID := strings.TrimSpace(r.PathValue("payment_id"))
	if paymentID == "" {
		writeJSONError(w, http.StatusBadRequest, "payment_id is required")
		return
	}
	entries, err := s.ledger.PaymentTimeline(r.Context(), paymentID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []ledger.JournalEntryView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"payment_id": paymentID,
		"entries":    entries,
	})
}

func (s *Server) handleInvariants(w http.ResponseWriter, r *http.Request) {
	inv, err := s.ledger.CheckInvariants(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
