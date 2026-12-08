package ledger

import (
	"errors"
	"fmt"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

// Source records which ingestion path created a journal entry.
type Source string

const (
	SourceWebhook    Source = "webhook"
	SourceReconciler Source = "reconciler"
	SourceReplay     Source = "replay"
	SourceBackfill   Source = "backfill"
	SourceManual     Source = "manual"
)

var (
	// ErrUnbalancedEntry is returned when an EntryRequest's postings do not sum to zero per currency.
	ErrUnbalancedEntry = errors.New("ledger: journal entry postings do not sum to zero")
	// ErrTooFewPostings is returned when an EntryRequest has fewer than 2 postings.
	ErrTooFewPostings = errors.New("ledger: journal entry requires at least 2 postings")
	// ErrZeroPosting is returned when an individual posting has a zero minor-unit amount.
	ErrZeroPosting = errors.New("ledger: posting amount cannot be zero")
	// ErrMissingIdempotencyKey is returned when an EntryRequest omits its semantic idempotency key.
	ErrMissingIdempotencyKey = errors.New("ledger: idempotency key is required")
)

// PostingInput represents a single debit (+Minor) or credit (-Minor) leg.
type PostingInput struct {
	Account AccountCode
	Amount  money.Amount
}

// EntryRequest describes one atomic double-entry journal entry to write.
type EntryRequest struct {
	IdempotencyKey string
	EventType      string
	EntityType     string
	EntityID       string
	PaymentID      string
	Source         Source
	WebhookID      string
	OccurredAt     time.Time
	Metadata       map[string]any
	Postings       []PostingInput
}

// PostResult reports the outcome of PostEntry.
type PostResult struct {
	EntryID       int64
	AlreadyPosted bool
	ExistingSrc   Source
}

// Validate checks basic entry structure and verifies that postings balance to
// zero per currency before opening a database transaction. Postgres still
// enforces the same invariant at commit time via its deferred trigger.
func (r EntryRequest) Validate() error {
	if r.IdempotencyKey == "" {
		return ErrMissingIdempotencyKey
	}
	if len(r.Postings) < 2 {
		return ErrTooFewPostings
	}

	sums := make(map[string]int64)
	for i, p := range r.Postings {
		if _, ok := AccountKind(p.Account); !ok {
			return fmt.Errorf("ledger: posting[%d] unknown account %q", i, p.Account)
		}
		if p.Amount.Minor == 0 {
			return ErrZeroPosting
		}
		curr, err := money.NormalizeCurrency(p.Amount.Currency)
		if err != nil {
			return fmt.Errorf("ledger: posting[%d]: %w", i, err)
		}
		sums[curr] += p.Amount.Minor
	}
	for curr, sum := range sums {
		if sum != 0 {
			return fmt.Errorf("%w (%s sum=%d)", ErrUnbalancedEntry, curr, sum)
		}
	}
	return nil
}
