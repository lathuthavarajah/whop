package receiver

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/lathuthavarajah/whop/pkg/whopwebhook"
)

// Handler handles POST /webhooks/whop requests: verifies Standard Webhooks
// signatures, persists raw events with transport deduplication, and returns
// 200 OK quickly so accounting happens asynchronously in the applier.
type Handler struct {
	verifier     *whopwebhook.Verifier
	store        *Store
	metrics      *Metrics
	logger       *slog.Logger
	maxBodyBytes int64
	onPersist    func()
}

// Config configures a webhook HTTP Handler.
type Config struct {
	Verifier     *whopwebhook.Verifier
	Store        *Store
	Metrics      *Metrics
	Logger       *slog.Logger
	MaxBodyBytes int64
	OnPersist    func() // optional non-blocking nudge to wake the applier worker
}

// NewHandler constructs a webhook intake HTTP handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Verifier == nil {
		return nil, errors.New("receiver: verifier is required")
	}
	if cfg.Store == nil {
		return nil, errors.New("receiver: store is required")
	}
	m := cfg.Metrics
	if m == nil {
		m = NewMetrics(2048)
	}
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = whopwebhook.DefaultMaxBodyBytes
	}
	return &Handler{
		verifier:     cfg.Verifier,
		store:        cfg.Store,
		metrics:      m,
		logger:       l,
		maxBodyBytes: maxBytes,
		onPersist:    cfg.OnPersist,
	}, nil
}

// Metrics returns the handler's live telemetry collector.
func (h *Handler) Metrics() *Metrics {
	return h.metrics
}

// ServeHTTP verifies and persists an incoming Whop webhook request.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	defer func() {
		h.metrics.ObserveLatency(time.Since(start))
	}()

	h.metrics.Received.Add(1)

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawBody, env, err := h.verifier.ReadAndVerifyRequest(r, h.maxBodyBytes)
	if err != nil {
		h.metrics.RejectedSig.Add(1)
		h.logger.Warn("webhook signature rejected", "err", err)
		switch {
		case errors.Is(err, whopwebhook.ErrBodyTooLarge):
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		case errors.Is(err, whopwebhook.ErrMissingHeaders), errors.Is(err, whopwebhook.ErrInvalidTimestamp):
			http.Error(w, "bad webhook headers", http.StatusBadRequest)
		default:
			http.Error(w, "invalid webhook signature", http.StatusUnauthorized)
		}
		return
	}
	h.metrics.Verified.Add(1)

	meta, err := ParseEnvelopeMeta(rawBody)
	if err != nil {
		h.metrics.RejectedPayload.Add(1)
		h.logger.Warn("webhook payload rejected", "webhook_id", env.ID, "err", err)
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	res, err := h.store.InsertRaw(r.Context(), RawEventRecord{
		WebhookID:        env.ID,
		EventType:        meta.Type,
		APIVersionDate:   meta.APIVersionDate,
		AccountID:        meta.AccountID,
		EntityID:         meta.Data.ID,
		WebhookTimestamp: time.Unix(env.Timestamp, 0).UTC(),
		Payload:          rawBody,
	})
	if err != nil {
		h.metrics.StoreErrors.Add(1)
		h.logger.Error("failed to persist raw webhook", "webhook_id", env.ID, "event_type", meta.Type, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	if res.Duplicate {
		h.metrics.Deduped.Add(1)
		h.logger.Info("webhook deduplicated", "webhook_id", env.ID, "event_type", meta.Type, "entity_id", meta.Data.ID)
	} else {
		h.metrics.Persisted.Add(1)
		h.logger.Info("webhook persisted", "webhook_id", env.ID, "raw_event_id", res.ID, "event_type", meta.Type, "entity_id", meta.Data.ID)
		if h.onPersist != nil {
			h.onPersist()
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "accepted",
		"webhook_id": env.ID,
		"duplicate":  res.Duplicate,
	})
}
