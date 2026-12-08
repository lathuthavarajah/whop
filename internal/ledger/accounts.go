package ledger

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/lathuthavarajah/whop/internal/money"
)

// AccountCode identifies a named account in the chart of accounts.
type AccountCode string

const (
	AccountWhopBalance   AccountCode = "whop_balance"
	AccountGrossSales    AccountCode = "gross_sales"
	AccountFees          AccountCode = "fees"
	AccountRefunds       AccountCode = "refunds"
	AccountDisputesHeld  AccountCode = "disputes_held"
	AccountDisputeLosses AccountCode = "dispute_losses"
	AccountPaidOut       AccountCode = "paid_out"
	AccountTransfersOut  AccountCode = "transfers_out"
	AccountTransfersIn   AccountCode = "transfers_in"
)

type accountDef struct {
	Code AccountCode
	Kind string
}

var chartOfAccounts = []accountDef{
	{Code: AccountWhopBalance, Kind: "asset"},
	{Code: AccountGrossSales, Kind: "revenue"},
	{Code: AccountFees, Kind: "expense"},
	{Code: AccountRefunds, Kind: "contra_revenue"},
	{Code: AccountDisputesHeld, Kind: "asset"},
	{Code: AccountDisputeLosses, Kind: "expense"},
	{Code: AccountPaidOut, Kind: "asset"},
	{Code: AccountTransfersOut, Kind: "asset"},
	{Code: AccountTransfersIn, Kind: "liability"},
}

// AccountKind returns the accounting classification for a known AccountCode.
func AccountKind(code AccountCode) (string, bool) {
	for _, a := range chartOfAccounts {
		if a.Code == code {
			return a.Kind, true
		}
	}
	return "", false
}

// ensureAccountTx upserts a single (code, currency) account inside tx and returns its id.
func ensureAccountTx(ctx context.Context, tx pgx.Tx, code AccountCode, currency string) (int64, error) {
	norm, err := money.NormalizeCurrency(currency)
	if err != nil {
		return 0, err
	}
	kind, ok := AccountKind(code)
	if !ok {
		return 0, fmt.Errorf("ledger: unknown account code %q", code)
	}

	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts (code, currency, kind)
		VALUES ($1, $2, $3)
		ON CONFLICT (code, currency) DO UPDATE SET kind = EXCLUDED.kind
		RETURNING id`, string(code), norm, kind).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("ledger: ensure account %s/%s: %w", code, norm, err)
	}
	return id, nil
}
