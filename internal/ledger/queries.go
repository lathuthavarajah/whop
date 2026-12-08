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

// ListEntries returns recent journal entries with their postings, optionally
// filtered by paymentID.
func (s *Store) ListEntries(ctx context.Context, paymentID string, limit int) ([]JournalEntryView, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	const qEntries = `
SELECT id, idempotency_key, event_type, entity_type, entity_id,
       payment_id, source, COALESCE(webhook_id, ''), occurred_at, posted_at
FROM journal_entries
WHERE ($1 = '' OR payment_id = $1)
ORDER BY occurred_at DESC, id DESC
LIMIT $2`

	rows, err := s.pool.Query(ctx, qEntries, paymentID, limit)
	if err != nil {
		return nil, fmt.Errorf("ledger: list journal entries: %w", err)
	}
	defer rows.Close()

	var entries []JournalEntryView
	ids := make([]int64, 0, limit)
	indexByID := make(map[int64]int)

	for rows.Next() {
		var e JournalEntryView
		var src string
		if err := rows.Scan(
			&e.ID, &e.IdempotencyKey, &e.EventType, &e.EntityType, &e.EntityID,
			&e.PaymentID, &src, &e.WebhookID, &e.OccurredAt, &e.PostedAt,
		); err != nil {
			return nil, fmt.Errorf("ledger: scan journal entry: %w", err)
		}
		e.Source = Source(src)
		indexByID[e.ID] = len(entries)
		entries = append(entries, e)
		ids = append(ids, e.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate journal entries: %w", err)
	}
	if len(entries) == 0 {
		return entries, nil
	}

	const qPostings = `
SELECT p.journal_entry_id, a.code, a.kind, p.currency, p.amount_minor
FROM postings p
JOIN accounts a ON a.id = p.account_id
WHERE p.journal_entry_id = ANY($1)
ORDER BY p.journal_entry_id, p.id`

	pRows, err := s.pool.Query(ctx, qPostings, ids)
	if err != nil {
		return nil, fmt.Errorf("ledger: list entry postings: %w", err)
	}
	defer pRows.Close()

	for pRows.Next() {
		var entryID, minor int64
		var code, kind, curr string
		if err := pRows.Scan(&entryID, &code, &kind, &curr, &minor); err != nil {
			return nil, fmt.Errorf("ledger: scan entry posting: %w", err)
		}
		idx, ok := indexByID[entryID]
		if !ok {
			continue
		}
		amt := money.Amount{Minor: minor, Currency: curr}
		entries[idx].Postings = append(entries[idx].Postings, JournalPosting{
			Account:  AccountCode(code),
			Kind:     kind,
			Currency: curr,
			Minor:    minor,
			Decimal:  amt.DecimalString(),
		})
	}
	if err := pRows.Err(); err != nil {
		return nil, fmt.Errorf("ledger: iterate entry postings: %w", err)
	}
	return entries, nil
}

// PaymentTimeline returns all journal entries associated with paymentID ordered
// chronologically for audit inspection.
func (s *Store) PaymentTimeline(ctx context.Context, paymentID string) ([]JournalEntryView, error) {
	entries, err := s.ListEntries(ctx, paymentID, 500)
	if err != nil {
		return nil, err
	}
	// Reverse to chronological order (oldest first).
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries, nil
}

// InvariantReport summarizes a live accounting integrity check across the ledger.
type InvariantReport struct {
	Balanced          bool             `json:"balanced"`
	EntryCount        int64            `json:"entry_count"`
	PostingCount      int64            `json:"posting_count"`
	UnbalancedEntries int64            `json:"unbalanced_entries"`
	CurrencySums      map[string]int64 `json:"currency_sums"`
}

// CheckInvariants verifies that every journal entry and every currency total
// across the entire postings table sums strictly to zero.
func (s *Store) CheckInvariants(ctx context.Context) (InvariantReport, error) {
	rep := InvariantReport{
		Balanced:     true,
		CurrencySums: make(map[string]int64),
	}

	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries`).Scan(&rep.EntryCount); err != nil {
		return rep, fmt.Errorf("ledger: count journal entries: %w", err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM postings`).Scan(&rep.PostingCount); err != nil {
		return rep, fmt.Errorf("ledger: count postings: %w", err)
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT journal_entry_id, currency
			FROM postings
			GROUP BY journal_entry_id, currency
			HAVING SUM(amount_minor) <> 0
		) bad`).Scan(&rep.UnbalancedEntries); err != nil {
		return rep, fmt.Errorf("ledger: count unbalanced entries: %w", err)
	}

	rows, err := s.pool.Query(ctx, `SELECT currency, COALESCE(SUM(amount_minor), 0) FROM postings GROUP BY currency`)
	if err != nil {
		return rep, fmt.Errorf("ledger: sum postings by currency: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var curr string
		var sum int64
		if err := rows.Scan(&curr, &sum); err != nil {
			return rep, fmt.Errorf("ledger: scan currency sum: %w", err)
		}
		rep.CurrencySums[curr] = sum
		if sum != 0 {
			rep.Balanced = false
		}
	}
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("ledger: iterate currency sums: %w", err)
	}
	if rep.UnbalancedEntries > 0 {
		rep.Balanced = false
	}
	return rep, nil
}
