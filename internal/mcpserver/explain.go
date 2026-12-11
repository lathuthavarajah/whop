package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
)

// BalanceDriver summarizes one recent ledger entry that moved whop_balance.
type BalanceDriver struct {
	EntryID        int64  `json:"entry_id"`
	EventType      string `json:"event_type"`
	PaymentID      string `json:"payment_id,omitempty"`
	EntityID       string `json:"entity_id"`
	Source         string `json:"source"`
	DeltaMinor     int64  `json:"delta_minor"`
	DeltaFormatted string `json:"delta_formatted"`
}

// BalanceExplanation walks derived account balances and recent movements to
// answer "why is my balance X?" directly from the immutable double-entry ledger.
type BalanceExplanation struct {
	Currency      string                  `json:"currency"`
	Summary       string                  `json:"summary"`
	Available     string                  `json:"available_balance"`
	GrossSales    string                  `json:"gross_sales"`
	Fees          string                  `json:"fees"`
	Refunds       string                  `json:"refunds"`
	DisputesHeld  string                  `json:"disputes_held"`
	DisputeLosses string                  `json:"dispute_losses"`
	PaidOut       string                  `json:"paid_out"`
	Balanced      bool                    `json:"ledger_balanced"`
	RecentDrivers []BalanceDriver         `json:"recent_drivers"`
	Accounts      []ledger.AccountBalance `json:"accounts"`
}

// ExplainBalance computes a structured balance walkthrough for currency (default USD).
func ExplainBalance(ctx context.Context, store *ledger.Store, currency string, limit int) (BalanceExplanation, error) {
	if strings.TrimSpace(currency) == "" {
		currency = "USD"
	}
	normCurr, err := money.NormalizeCurrency(currency)
	if err != nil {
		return BalanceExplanation{}, err
	}
	if limit <= 0 || limit > 50 {
		limit = 15
	}

	bals, err := store.Balances(ctx, normCurr)
	if err != nil {
		return BalanceExplanation{}, err
	}
	inv, err := store.CheckInvariants(ctx)
	if err != nil {
		return BalanceExplanation{}, err
	}
	entries, err := store.ListEntries(ctx, "", limit)
	if err != nil {
		return BalanceExplanation{}, err
	}

	byCode := make(map[ledger.AccountCode]int64, len(bals))
	for _, b := range bals {
		byCode[b.Code] = b.Minor
	}
	fmtAmt := func(minor int64) string {
		return (money.Amount{Minor: minor, Currency: normCurr}).String()
	}

	gross := -byCode[ledger.AccountGrossSales] // revenue is credit-normal
	fees := byCode[ledger.AccountFees]
	refunds := byCode[ledger.AccountRefunds]
	held := byCode[ledger.AccountDisputesHeld]
	losses := byCode[ledger.AccountDisputeLosses]
	paidOut := byCode[ledger.AccountPaidOut]
	avail := byCode[ledger.AccountWhopBalance]

	var drivers []BalanceDriver
	for _, e := range entries {
		for _, p := range e.Postings {
			if p.Account == ledger.AccountWhopBalance && p.Currency == normCurr {
				sign := ""
				if p.Minor > 0 {
					sign = "+"
				}
				drivers = append(drivers, BalanceDriver{
					EntryID:        e.ID,
					EventType:      e.EventType,
					PaymentID:      e.PaymentID,
					EntityID:       e.EntityID,
					Source:         string(e.Source),
					DeltaMinor:     p.Minor,
					DeltaFormatted: fmt.Sprintf("%s%s %s", sign, p.Decimal, p.Currency),
				})
			}
		}
	}

	summary := fmt.Sprintf(
		"Available %s balance is %s (gross sales %s minus fees %s, refunds %s, disputes held %s, dispute losses %s, and payouts %s).",
		normCurr, fmtAmt(avail), fmtAmt(gross), fmtAmt(fees), fmtAmt(refunds), fmtAmt(held), fmtAmt(losses), fmtAmt(paidOut),
	)

	return BalanceExplanation{
		Currency:      normCurr,
		Summary:       summary,
		Available:     fmtAmt(avail),
		GrossSales:    fmtAmt(gross),
		Fees:          fmtAmt(fees),
		Refunds:       fmtAmt(refunds),
		DisputesHeld:  fmtAmt(held),
		DisputeLosses: fmtAmt(losses),
		PaidOut:       fmtAmt(paidOut),
		Balanced:      inv.Balanced,
		RecentDrivers: drivers,
		Accounts:      bals,
	}, nil
}
