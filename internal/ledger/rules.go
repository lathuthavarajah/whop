package ledger

import (
	"fmt"
	"time"

	"github.com/lathuthavarajah/whop/internal/money"
)

// PaymentSucceededParams describes a settled Whop payment.
type PaymentSucceededParams struct {
	PaymentID  string
	Gross      money.Amount
	Fee        money.Amount // optional; must be >= 0 and <= Gross
	Source     Source
	WebhookID  string
	OccurredAt time.Time
	Metadata   map[string]any
}

// PaymentSucceededEntry builds the balanced journal entry for payment.succeeded:
//
//	DR whop_balance (gross - fee)
//	DR fees         (fee, omitted if zero)
//	CR gross_sales  (-gross)
func PaymentSucceededEntry(p PaymentSucceededParams) (EntryRequest, error) {
	if p.PaymentID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: payment id is required")
	}
	if p.Gross.Minor <= 0 {
		return EntryRequest{}, fmt.Errorf("ledger: payment gross must be positive (got %d)", p.Gross.Minor)
	}
	curr, err := money.NormalizeCurrency(p.Gross.Currency)
	if err != nil {
		return EntryRequest{}, err
	}
	gross := money.Amount{Minor: p.Gross.Minor, Currency: curr}

	fee := money.Amount{Minor: 0, Currency: curr}
	if p.Fee.Minor != 0 {
		if p.Fee.Minor < 0 {
			return EntryRequest{}, fmt.Errorf("ledger: payment fee cannot be negative (got %d)", p.Fee.Minor)
		}
		feeCurr, err := money.NormalizeCurrency(p.Fee.Currency)
		if err != nil {
			return EntryRequest{}, err
		}
		if feeCurr != curr {
			return EntryRequest{}, money.ErrCurrencyMismatch
		}
		if p.Fee.Minor > gross.Minor {
			return EntryRequest{}, fmt.Errorf("ledger: payment fee %d exceeds gross %d", p.Fee.Minor, gross.Minor)
		}
		fee = money.Amount{Minor: p.Fee.Minor, Currency: curr}
	}

	net, err := gross.Sub(fee)
	if err != nil {
		return EntryRequest{}, err
	}
	grossCredit, err := gross.Neg()
	if err != nil {
		return EntryRequest{}, err
	}

	postings := make([]PostingInput, 0, 3)
	if net.Minor > 0 {
		postings = append(postings, PostingInput{Account: AccountWhopBalance, Amount: net})
	}
	if fee.Minor > 0 {
		postings = append(postings, PostingInput{Account: AccountFees, Amount: fee})
	}
	postings = append(postings, PostingInput{Account: AccountGrossSales, Amount: grossCredit})

	req := EntryRequest{
		IdempotencyKey: fmt.Sprintf("payment:%s:succeeded", p.PaymentID),
		EventType:      "payment.succeeded",
		EntityType:     "payment",
		EntityID:       p.PaymentID,
		PaymentID:      p.PaymentID,
		Source:         p.Source,
		WebhookID:      p.WebhookID,
		OccurredAt:     p.OccurredAt,
		Metadata:       p.Metadata,
		Postings:       postings,
	}
	if err := req.Validate(); err != nil {
		return EntryRequest{}, err
	}
	return req, nil
}

// RefundCreatedParams describes a full or partial refund against a payment.
type RefundCreatedParams struct {
	RefundID   string
	PaymentID  string
	Amount     money.Amount
	Source     Source
	WebhookID  string
	OccurredAt time.Time
	Metadata   map[string]any
}

// RefundCreatedEntry builds the balanced journal entry for refund.created:
//
//	DR refunds      (+amount)
//	CR whop_balance (-amount)
func RefundCreatedEntry(p RefundCreatedParams) (EntryRequest, error) {
	if p.RefundID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: refund id is required")
	}
	if p.PaymentID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: refund payment id is required")
	}
	if p.Amount.Minor <= 0 {
		return EntryRequest{}, fmt.Errorf("ledger: refund amount must be positive (got %d)", p.Amount.Minor)
	}
	curr, err := money.NormalizeCurrency(p.Amount.Currency)
	if err != nil {
		return EntryRequest{}, err
	}
	debit := money.Amount{Minor: p.Amount.Minor, Currency: curr}
	credit, err := debit.Neg()
	if err != nil {
		return EntryRequest{}, err
	}

	req := EntryRequest{
		IdempotencyKey: fmt.Sprintf("refund:%s:created", p.RefundID),
		EventType:      "refund.created",
		EntityType:     "refund",
		EntityID:       p.RefundID,
		PaymentID:      p.PaymentID,
		Source:         p.Source,
		WebhookID:      p.WebhookID,
		OccurredAt:     p.OccurredAt,
		Metadata:       p.Metadata,
		Postings: []PostingInput{
			{Account: AccountRefunds, Amount: debit},
			{Account: AccountWhopBalance, Amount: credit},
		},
	}
	if err := req.Validate(); err != nil {
		return EntryRequest{}, err
	}
	return req, nil
}
