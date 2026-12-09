package whopclient

import (
	"context"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

const (
	// DefaultSandboxBaseURL is Whop's isolated sandbox REST API base URL.
	DefaultSandboxBaseURL = "https://sandbox-api.whop.com/api/v1"
	// DefaultAPIVersionDate pins Whop's dated REST response contract.
	DefaultAPIVersionDate = "2026-12-08-4"
)

// Client abstracts read-only Whop financial queries so the reconciler, backfill
// command, tests, and interactive Chaos Lab share one contract.
type Client interface {
	ListPayments(ctx context.Context, since time.Time) ([]Payment, error)
	GetPayment(ctx context.Context, paymentID string) (Payment, error)
	ListRefunds(ctx context.Context, since time.Time) ([]Refund, error)
	ListDisputes(ctx context.Context, since time.Time) ([]Dispute, error)
	ListPayouts(ctx context.Context, since time.Time) ([]Payout, error)
	ListTransfers(ctx context.Context, since time.Time) ([]Transfer, error)
}

// PageInfo mirrors Whop v1 cursor pagination metadata (nullable total_count/cursors).
type PageInfo struct {
	TotalCount       *int    `json:"total_count"`
	TotalCountCapped bool    `json:"total_count_capped"`
	StartCursor      *string `json:"start_cursor"`
	EndCursor        *string `json:"end_cursor"`
	HasNextPage      bool    `json:"has_next_page"`
	HasPreviousPage  bool    `json:"has_previous_page"`
}

// Payment is a normalized, float-free Whop payment record.
type Payment struct {
	ID        string
	Status    string
	Amount    money.Amount
	Fee       money.Amount
	CreatedAt time.Time
}

// Refund is a normalized Whop refund record (full or partial).
type Refund struct {
	ID        string
	PaymentID string
	Status    string
	Amount    money.Amount
	CreatedAt time.Time
}

// Dispute is a normalized Whop dispute/chargeback record.
type Dispute struct {
	ID        string
	PaymentID string
	Status    string
	Amount    money.Amount
	Fee       money.Amount
	CreatedAt time.Time
}

// Payout is a normalized Whop external payout record.
type Payout struct {
	ID        string
	Status    string
	Amount    money.Amount
	CreatedAt time.Time
}

// Transfer is a normalized Whop internal balance transfer record.
type Transfer struct {
	ID        string
	Status    string
	Amount    money.Amount
	Inbound   bool
	CreatedAt time.Time
}
