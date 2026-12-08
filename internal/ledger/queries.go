package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

// AccountBalance represents the derived sum of postings for one (account, currency).
type AccountBalance struct {
	Code     AccountCode  `json:"code"`
	Kind     string       `json:"kind"`
	Currency string       `json:"currency"`
	Amount   money.Amount `json:"-"`
	Minor    int64        `json:"minor"`
	Decimal  string       `json:"decimal"`
}

// Balances returns derived account balances computed directly from postings.
// If currency is non-empty, results are restricted to that normalized currency.
func (s *Store) Balances(ctx context.Context, currency string) ([]AccountBalance, error) {
	var normCurr string
	if currency != "" {
		var err error
		normCurr, err = money.NormalizeCurrency(currency)
		if err != nil {
			return nil, err
		}
	}

	const q = `
SELECT a.code, a.kind, a.currency, COALESCE(SUM(p.amount_minor), 0) AS total_minor
FROM accounts a
LEFT JOIN postings p ON p.account_id = a.id
WHERE ($1 = '' OR a.currency = $1)
GROUP BY a.code, a.kind, a.currency
ORDER BY a.currency, a.code`

	rows, err := s.pool.Query(ctx, q, normCurr)
	if err != nil {
		return nil, fmt.Errorf("ledger: query balances: %w", err)
	}
	defer rows.Close()

	var out []AccountBalance
	for rows.Next() {
		var code, kind, curr string
		var minor int64
		if err := rows.Scan(&code, &kind, &curr, &minor); err != nil {
			return nil, fmt.Errorf("ledger: scan balance: %w", err)
		}
		amt := money.Amount{Minor: minor, Currency: curr}
		out = append(out, AccountBalance{
			Code:     AccountCode(code),
			Kind:     kind,
			Currency: curr,
			Amount:   amt,
			Minor:    minor,
			Decimal:  amt.DecimalString(),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate balances: %w", err)
	}
	return out, nil
}

// BalanceByCode returns the derived minor-unit balance for a single account and currency.
func (s *Store) BalanceByCode(ctx context.Context, code AccountCode, currency string) (money.Amount, error) {
	norm, err := money.NormalizeCurrency(currency)
	if err != nil {
		return money.Amount{}, err
	}
	var minor int64
	err = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(p.amount_minor), 0)
		FROM accounts a
		LEFT JOIN postings p ON p.account_id = a.id
		WHERE a.code = $1 AND a.currency = $2`,
		string(code), norm,
	).Scan(&minor)
	if err != nil {
		return money.Amount{}, fmt.Errorf("ledger: balance by code %s/%s: %w", code, norm, err)
	}
	return money.Amount{Minor: minor, Currency: norm}, nil
}

// JournalPosting is a single posting row joined with its account metadata.
type JournalPosting struct {
	Account  AccountCode `json:"account"`
	Kind     string      `json:"kind"`
	Currency string      `json:"currency"`
	Minor    int64       `json:"minor"`
	Decimal  string      `json:"decimal"`
}

// JournalEntryView is a persisted journal entry together with its postings.
type JournalEntryView struct {
	ID             int64            `json:"id"`
	IdempotencyKey string           `json:"idempotency_key"`
	EventType      string           `json:"event_type"`
	EntityType     string           `json:"entity_type"`
	EntityID       string           `json:"entity_id"`
	PaymentID      string           `json:"payment_id"`
	Source         Source           `json:"source"`
	WebhookID      string           `json:"webhook_id,omitempty"`
	OccurredAt     time.Time        `json:"occurred_at"`
	PostedAt       time.Time        `json:"posted_at"`
	Postings       []JournalPosting `json:"postings"`
}
