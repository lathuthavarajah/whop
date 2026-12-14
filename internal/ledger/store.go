package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lathuthavarajah/whop/internal/money"
)

// Store manages double-entry writes and derived balance queries on Postgres 16.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore wraps an open pgxpool.Pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Pool exposes the underlying connection pool for sibling internal packages.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// PostEntry writes req as a single atomic double-entry journal entry.
// If an entry with the same IdempotencyKey already exists, PostEntry writes
// nothing and returns PostResult{AlreadyPosted: true, ExistingSrc: ...}.
func (s *Store) PostEntry(ctx context.Context, req EntryRequest) (PostResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PostResult{}, fmt.Errorf("ledger: begin post entry tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, err := s.PostEntryTx(ctx, tx, req)
	if err != nil {
		return PostResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return PostResult{}, fmt.Errorf("ledger: commit post entry: %w", err)
	}
	return res, nil
}

// PostEntryTx writes req inside an existing Postgres transaction so callers
// (such as the applier worker) can commit journal postings and event state
// transitions atomically.
func (s *Store) PostEntryTx(ctx context.Context, tx pgx.Tx, req EntryRequest) (PostResult, error) {
	if err := req.Validate(); err != nil {
		return PostResult{}, err
	}

	occurred := req.OccurredAt.UTC()
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	metaJSON := []byte("{}")
	if len(req.Metadata) > 0 {
		var err error
		metaJSON, err = json.Marshal(req.Metadata)
		if err != nil {
			return PostResult{}, fmt.Errorf("ledger: marshal entry metadata: %w", err)
		}
	}

	var webhookID *string
	if req.WebhookID != "" {
		w := req.WebhookID
		webhookID = &w
	}

	var entryID int64
	err := tx.QueryRow(ctx, `
		INSERT INTO journal_entries (
			idempotency_key, event_type, entity_type, entity_id,
			payment_id, source, webhook_id, occurred_at, metadata
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (idempotency_key) DO NOTHING
		RETURNING id`,
		req.IdempotencyKey,
		req.EventType,
		req.EntityType,
		req.EntityID,
		req.PaymentID,
		string(req.Source),
		webhookID,
		occurred,
		string(metaJSON),
	).Scan(&entryID)

	if errors.Is(err, pgx.ErrNoRows) {
		var existingID int64
		var existingSrc string
		qErr := tx.QueryRow(ctx,
			`SELECT id, source FROM journal_entries WHERE idempotency_key = $1`,
			req.IdempotencyKey,
		).Scan(&existingID, &existingSrc)
		if qErr != nil {
			return PostResult{}, fmt.Errorf("ledger: lookup existing idempotency key %q: %w", req.IdempotencyKey, qErr)
		}
		return PostResult{
			EntryID:       existingID,
			AlreadyPosted: true,
			ExistingSrc:   Source(existingSrc),
		}, nil
	}
	if err != nil {
		return PostResult{}, fmt.Errorf("ledger: insert journal entry: %w", err)
	}

	// Ensure referenced accounts exist and insert all postings in one transaction.
	acctIDs := make(map[string]int64, len(req.Postings))
	for _, p := range req.Postings {
		curr, err := money.NormalizeCurrency(p.Amount.Currency)
		if err != nil {
			return PostResult{}, err
		}
		key := string(p.Account) + ":" + curr
		acctID, ok := acctIDs[key]
		if !ok {
			acctID, err = ensureAccountTx(ctx, tx, p.Account, curr)
			if err != nil {
				return PostResult{}, err
			}
			acctIDs[key] = acctID
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO postings (journal_entry_id, account_id, currency, amount_minor)
			VALUES ($1, $2, $3, $4)`,
			entryID, acctID, curr, p.Amount.Minor,
		); err != nil {
			return PostResult{}, fmt.Errorf("ledger: insert posting (%s %d %s): %w", p.Account, p.Amount.Minor, curr, err)
		}
	}

	return PostResult{
		EntryID:       entryID,
		AlreadyPosted: false,
		ExistingSrc:   req.Source,
	}, nil
}
