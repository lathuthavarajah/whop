package receiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EnvelopeMeta captures the top-level fields extracted from a raw Whop webhook JSON body.
type EnvelopeMeta struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	APIVersion     string `json:"api_version"`
	APIVersionDate string `json:"api_version_date"`
	AccountID      string `json:"account_id"`
	Data           struct {
		ID string `json:"id"`
	} `json:"data"`
}

// RawEventRecord is the row persisted into raw_events before returning 200 OK.
type RawEventRecord struct {
	WebhookID        string
	EventType        string
	APIVersionDate   string
	AccountID        string
	EntityID         string
	WebhookTimestamp time.Time
	Payload          []byte
}

// InsertResult reports whether the raw webhook was newly persisted or deduplicated.
type InsertResult struct {
	ID        int64
	Duplicate bool
}

// Store persists incoming raw webhook payloads into Postgres with Layer 1
// transport deduplication on UNIQUE (webhook_id).
type Store struct {
	pool *pgxpool.Pool
}

// NewStore creates a receiver Store backed by pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// ParseEnvelopeMeta extracts the routing metadata from a raw Whop webhook payload.
func ParseEnvelopeMeta(rawBody []byte) (EnvelopeMeta, error) {
	var meta EnvelopeMeta
	if err := json.Unmarshal(rawBody, &meta); err != nil {
		return EnvelopeMeta{}, fmt.Errorf("receiver: invalid json payload: %w", err)
	}
	if meta.Type == "" {
		return EnvelopeMeta{}, fmt.Errorf("receiver: missing webhook event type")
	}
	return meta, nil
}

// InsertRaw persists rec into raw_events. If webhook_id already exists,
// InsertRaw succeeds with Duplicate=true and leaves the existing row untouched.
func (s *Store) InsertRaw(ctx context.Context, rec RawEventRecord) (InsertResult, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO raw_events (
			webhook_id, event_type, api_version_date, account_id,
			entity_id, webhook_timestamp, payload
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (webhook_id) DO NOTHING
		RETURNING id`,
		rec.WebhookID,
		rec.EventType,
		rec.APIVersionDate,
		rec.AccountID,
		rec.EntityID,
		rec.WebhookTimestamp.UTC(),
		string(rec.Payload),
	).Scan(&id)

	if errors.Is(err, pgx.ErrNoRows) {
		return InsertResult{Duplicate: true}, nil
	}
	if err != nil {
		return InsertResult{}, fmt.Errorf("receiver: insert raw_event %s: %w", rec.WebhookID, err)
	}
	return InsertResult{ID: id, Duplicate: false}, nil
}
