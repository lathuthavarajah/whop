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

// DisputeParams describes a dispute lifecycle event (created, won, or lost).
type DisputeParams struct {
	DisputeID  string
	PaymentID  string
	Amount     money.Amount
	DisputeFee money.Amount // optional; charged on lost disputes when > 0
	Source     Source
	WebhookID  string
	OccurredAt time.Time
	Metadata   map[string]any
}

// DisputeCreatedEntry holds disputed funds out of available whop_balance:
//
//	DR disputes_held (+amount)
//	CR whop_balance  (-amount)
func DisputeCreatedEntry(p DisputeParams) (EntryRequest, error) {
	return buildSimplePairEntry(
		p.DisputeID, p.PaymentID,
		fmt.Sprintf("dispute:%s:created", p.DisputeID),
		"dispute.created", "dispute",
		AccountDisputesHeld, AccountWhopBalance,
		p.Amount, p.Source, p.WebhookID, p.OccurredAt, p.Metadata,
	)
}

// DisputeWonEntry releases held dispute funds back into whop_balance:
//
//	DR whop_balance  (+amount)
//	CR disputes_held (-amount)
func DisputeWonEntry(p DisputeParams) (EntryRequest, error) {
	return buildSimplePairEntry(
		p.DisputeID, p.PaymentID,
		fmt.Sprintf("dispute:%s:won", p.DisputeID),
		"dispute.updated", "dispute",
		AccountWhopBalance, AccountDisputesHeld,
		p.Amount, p.Source, p.WebhookID, p.OccurredAt, p.Metadata,
	)
}

// DisputeLostEntry recognizes the permanent loss from disputes_held and
// optionally records a processor dispute fee against whop_balance:
//
//	DR dispute_losses (+amount)
//	CR disputes_held  (-amount)
//	DR fees           (+fee, if > 0)
//	CR whop_balance   (-fee, if > 0)
func DisputeLostEntry(p DisputeParams) (EntryRequest, error) {
	if p.DisputeID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: dispute id is required")
	}
	if p.PaymentID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: dispute payment id is required")
	}
	if p.Amount.Minor <= 0 {
		return EntryRequest{}, fmt.Errorf("ledger: dispute amount must be positive (got %d)", p.Amount.Minor)
	}
	curr, err := money.NormalizeCurrency(p.Amount.Currency)
	if err != nil {
		return EntryRequest{}, err
	}
	lossDebit := money.Amount{Minor: p.Amount.Minor, Currency: curr}
	heldCredit, err := lossDebit.Neg()
	if err != nil {
		return EntryRequest{}, err
	}

	postings := []PostingInput{
		{Account: AccountDisputeLosses, Amount: lossDebit},
		{Account: AccountDisputesHeld, Amount: heldCredit},
	}

	if p.DisputeFee.Minor != 0 {
		if p.DisputeFee.Minor < 0 {
			return EntryRequest{}, fmt.Errorf("ledger: dispute fee cannot be negative (got %d)", p.DisputeFee.Minor)
		}
		feeCurr, err := money.NormalizeCurrency(p.DisputeFee.Currency)
		if err != nil {
			return EntryRequest{}, err
		}
		if feeCurr != curr {
			return EntryRequest{}, money.ErrCurrencyMismatch
		}
		feeDebit := money.Amount{Minor: p.DisputeFee.Minor, Currency: curr}
		feeCredit, err := feeDebit.Neg()
		if err != nil {
			return EntryRequest{}, err
		}
		postings = append(postings,
			PostingInput{Account: AccountFees, Amount: feeDebit},
			PostingInput{Account: AccountWhopBalance, Amount: feeCredit},
		)
	}

	req := EntryRequest{
		IdempotencyKey: fmt.Sprintf("dispute:%s:lost", p.DisputeID),
		EventType:      "dispute.updated",
		EntityType:     "dispute",
		EntityID:       p.DisputeID,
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

func buildSimplePairEntry(
	entityID, paymentID, idemKey, eventType, entityType string,
	debitAcct, creditAcct AccountCode,
	amount money.Amount,
	source Source, webhookID string, occurredAt time.Time, metadata map[string]any,
) (EntryRequest, error) {
	if entityID == "" {
		return EntryRequest{}, fmt.Errorf("ledger: %s id is required", entityType)
	}
	if amount.Minor <= 0 {
		return EntryRequest{}, fmt.Errorf("ledger: %s amount must be positive (got %d)", entityType, amount.Minor)
	}
	curr, err := money.NormalizeCurrency(amount.Currency)
	if err != nil {
		return EntryRequest{}, err
	}
	debit := money.Amount{Minor: amount.Minor, Currency: curr}
	credit, err := debit.Neg()
	if err != nil {
		return EntryRequest{}, err
	}
	req := EntryRequest{
		IdempotencyKey: idemKey,
		EventType:      eventType,
		EntityType:     entityType,
		EntityID:       entityID,
		PaymentID:      paymentID,
		Source:         source,
		WebhookID:      webhookID,
		OccurredAt:     occurredAt,
		Metadata:       metadata,
		Postings: []PostingInput{
			{Account: debitAcct, Amount: debit},
			{Account: creditAcct, Amount: credit},
		},
	}
	if err := req.Validate(); err != nil {
		return EntryRequest{}, err
	}
	return req, nil
}

// PayoutParams describes a payout lifecycle settlement or reversal.
type PayoutParams struct {
	PayoutID   string
	Amount     money.Amount
	Source     Source
	WebhookID  string
	OccurredAt time.Time
	Metadata   map[string]any
}

// PayoutPaidEntry moves funds from whop_balance to paid_out:
//
//	DR paid_out     (+amount)
//	CR whop_balance (-amount)
func PayoutPaidEntry(p PayoutParams) (EntryRequest, error) {
	return buildSimplePairEntry(
		p.PayoutID, "",
		fmt.Sprintf("payout:%s:paid", p.PayoutID),
		"payout.paid", "payout",
		AccountPaidOut, AccountWhopBalance,
		p.Amount, p.Source, p.WebhookID, p.OccurredAt, p.Metadata,
	)
}

// PayoutReversedEntry returns a reversed bank payout back to whop_balance:
//
//	DR whop_balance (+amount)
//	CR paid_out     (-amount)
func PayoutReversedEntry(p PayoutParams) (EntryRequest, error) {
	return buildSimplePairEntry(
		p.PayoutID, "",
		fmt.Sprintf("payout:%s:reversed", p.PayoutID),
		"payout.reversed", "payout",
		AccountWhopBalance, AccountPaidOut,
		p.Amount, p.Source, p.WebhookID, p.OccurredAt, p.Metadata,
	)
}

// TransferParams describes an internal Whop balance transfer.
type TransferParams struct {
	TransferID string
	Amount     money.Amount
	Inbound    bool
	Source     Source
	WebhookID  string
	OccurredAt time.Time
	Metadata   map[string]any
}

// TransferCompletedEntry posts an outbound or inbound balance transfer:
//
//	outbound: DR transfers_out (+amount), CR whop_balance (-amount)
//	inbound:  DR whop_balance (+amount),  CR transfers_in (-amount)
func TransferCompletedEntry(p TransferParams) (EntryRequest, error) {
	debitAcct := AccountTransfersOut
	creditAcct := AccountWhopBalance
	if p.Inbound {
		debitAcct = AccountWhopBalance
		creditAcct = AccountTransfersIn
	}
	return buildSimplePairEntry(
		p.TransferID, "",
		fmt.Sprintf("transfer:%s:completed", p.TransferID),
		"transfer.completed", "transfer",
		debitAcct, creditAcct,
		p.Amount, p.Source, p.WebhookID, p.OccurredAt, p.Metadata,
	)
}
