package whopclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

type apiTimestamp struct {
	t time.Time
}

func (ts *apiTimestamp) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		if parsed, err := time.Parse(time.RFC3339Nano, str); err == nil {
			ts.t = parsed.UTC()
		}
		return nil
	}
	var sec int64
	if err := json.Unmarshal(data, &sec); err != nil {
		return err
	}
	ts.t = time.Unix(sec, 0).UTC()
	return nil
}

type rawPayment struct {
	ID        string        `json:"id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Fee       money.Decimal `json:"fee"`
	Currency  string        `json:"currency"`
	CreatedAt apiTimestamp  `json:"created_at"`
}

func (r rawPayment) toDomain() (Payment, error) {
	curr := nonEmptyCurr(r.Currency)
	amt, err := parseOptDecimal(r.Amount, curr)
	if err != nil {
		return Payment{}, fmt.Errorf("whopclient: payment %s amount: %w", r.ID, err)
	}
	fee, err := parseOptDecimal(r.Fee, curr)
	if err != nil {
		return Payment{}, fmt.Errorf("whopclient: payment %s fee: %w", r.ID, err)
	}
	return Payment{
		ID:        r.ID,
		Status:    strings.ToLower(strings.TrimSpace(r.Status)),
		Amount:    amt,
		Fee:       fee,
		CreatedAt: r.CreatedAt.t,
	}, nil
}

// ListPayments returns payments created at or after since.
func (c *HTTPClient) ListPayments(ctx context.Context, since time.Time) ([]Payment, error) {
	var out []Payment
	err := c.listPages(ctx, "/payments", nil, func(raw json.RawMessage) error {
		var items []rawPayment
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("whopclient: decode payments page: %w", err)
		}
		for _, item := range items {
			p, err := item.toDomain()
			if err != nil {
				return err
			}
			if !since.IsZero() && !p.CreatedAt.IsZero() && p.CreatedAt.Before(since) {
				continue
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// GetPayment fetches a single payment by ID (used for orphan parked-event escalation).
func (c *HTTPClient) GetPayment(ctx context.Context, paymentID string) (Payment, error) {
	var raw rawPayment
	if err := c.getJSON(ctx, "/payments/"+url.PathEscape(paymentID), nil, &raw); err != nil {
		return Payment{}, err
	}
	return raw.toDomain()
}

type rawRefund struct {
	ID        string        `json:"id"`
	PaymentID string        `json:"payment_id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Currency  string        `json:"currency"`
	CreatedAt apiTimestamp  `json:"created_at"`
}

// ListRefunds returns refunds created at or after since.
func (c *HTTPClient) ListRefunds(ctx context.Context, since time.Time) ([]Refund, error) {
	var out []Refund
	err := c.listPages(ctx, "/refunds", nil, func(raw json.RawMessage) error {
		var items []rawRefund
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("whopclient: decode refunds page: %w", err)
		}
		for _, item := range items {
			curr := nonEmptyCurr(item.Currency)
			amt, err := parseOptDecimal(item.Amount, curr)
			if err != nil {
				return fmt.Errorf("whopclient: refund %s amount: %w", item.ID, err)
			}
			r := Refund{
				ID:        item.ID,
				PaymentID: item.PaymentID,
				Status:    strings.ToLower(strings.TrimSpace(item.Status)),
				Amount:    amt,
				CreatedAt: item.CreatedAt.t,
			}
			if !since.IsZero() && !r.CreatedAt.IsZero() && r.CreatedAt.Before(since) {
				continue
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

type rawDispute struct {
	ID        string        `json:"id"`
	PaymentID string        `json:"payment_id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Fee       money.Decimal `json:"fee"`
	Currency  string        `json:"currency"`
	CreatedAt apiTimestamp  `json:"created_at"`
}

// ListDisputes returns disputes created at or after since.
func (c *HTTPClient) ListDisputes(ctx context.Context, since time.Time) ([]Dispute, error) {
	var out []Dispute
	err := c.listPages(ctx, "/disputes", nil, func(raw json.RawMessage) error {
		var items []rawDispute
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("whopclient: decode disputes page: %w", err)
		}
		for _, item := range items {
			curr := nonEmptyCurr(item.Currency)
			amt, err := parseOptDecimal(item.Amount, curr)
			if err != nil {
				return fmt.Errorf("whopclient: dispute %s amount: %w", item.ID, err)
			}
			fee, err := parseOptDecimal(item.Fee, curr)
			if err != nil {
				return fmt.Errorf("whopclient: dispute %s fee: %w", item.ID, err)
			}
			d := Dispute{
				ID:        item.ID,
				PaymentID: item.PaymentID,
				Status:    strings.ToLower(strings.TrimSpace(item.Status)),
				Amount:    amt,
				Fee:       fee,
				CreatedAt: item.CreatedAt.t,
			}
			if !since.IsZero() && !d.CreatedAt.IsZero() && d.CreatedAt.Before(since) {
				continue
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

type rawPayout struct {
	ID        string        `json:"id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Currency  string        `json:"currency"`
	CreatedAt apiTimestamp  `json:"created_at"`
}

// ListPayouts returns payouts created at or after since.
// Whop v1 requires account_id or user_id on /payouts; if AccountID is unset,
// ListPayouts returns an empty slice cleanly instead of sending a 400 request.
func (c *HTTPClient) ListPayouts(ctx context.Context, since time.Time) ([]Payout, error) {
	if c.accountID == "" {
		return nil, nil
	}
	extra := url.Values{}
	extra.Set("account_id", c.accountID)

	var out []Payout
	err := c.listPages(ctx, "/payouts", extra, func(raw json.RawMessage) error {
		var items []rawPayout
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("whopclient: decode payouts page: %w", err)
		}
		for _, item := range items {
			curr := nonEmptyCurr(item.Currency)
			amt, err := parseOptDecimal(item.Amount, curr)
			if err != nil {
				return fmt.Errorf("whopclient: payout %s amount: %w", item.ID, err)
			}
			p := Payout{
				ID:        item.ID,
				Status:    strings.ToLower(strings.TrimSpace(item.Status)),
				Amount:    amt,
				CreatedAt: item.CreatedAt.t,
			}
			if !since.IsZero() && !p.CreatedAt.IsZero() && p.CreatedAt.Before(since) {
				continue
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

type rawTransfer struct {
	ID        string        `json:"id"`
	Status    string        `json:"status"`
	Amount    money.Decimal `json:"amount"`
	Currency  string        `json:"currency"`
	Direction string        `json:"direction"`
	CreatedAt apiTimestamp  `json:"created_at"`
}

// ListTransfers returns transfers created at or after since.
func (c *HTTPClient) ListTransfers(ctx context.Context, since time.Time) ([]Transfer, error) {
	var out []Transfer
	err := c.listPages(ctx, "/transfers", nil, func(raw json.RawMessage) error {
		var items []rawTransfer
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("whopclient: decode transfers page: %w", err)
		}
		for _, item := range items {
			curr := nonEmptyCurr(item.Currency)
			amt, err := parseOptDecimal(item.Amount, curr)
			if err != nil {
				return fmt.Errorf("whopclient: transfer %s amount: %w", item.ID, err)
			}
			tr := Transfer{
				ID:        item.ID,
				Status:    strings.ToLower(strings.TrimSpace(item.Status)),
				Amount:    amt,
				Inbound:   strings.EqualFold(item.Direction, "inbound"),
				CreatedAt: item.CreatedAt.t,
			}
			if !since.IsZero() && !tr.CreatedAt.IsZero() && tr.CreatedAt.Before(since) {
				continue
			}
			out = append(out, tr)
		}
		return nil
	})
	return out, err
}

func nonEmptyCurr(c string) string {
	if strings.TrimSpace(c) == "" {
		return "USD"
	}
	return c
}

func parseOptDecimal(d money.Decimal, currency string) (money.Amount, error) {
	norm, err := money.NormalizeCurrency(currency)
	if err != nil {
		return money.Amount{}, err
	}
	if d.IsEmpty() {
		return money.Amount{Minor: 0, Currency: norm}, nil
	}
	return d.ToAmount(norm)
}
