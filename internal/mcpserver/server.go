// Package mcpserver exposes read-only whop-ledger inspection tools over MCP
// so coding agents can answer balance, timeline, and drift questions directly.
package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lathuthavarajah/whop/internal/ledger"
)

const serverInstructions = `whop-ledger answers accounting, balance, payment timeline, and reconciliation drift questions directly from an immutable Postgres 16 double-entry ledger.
Use explain_balance to break down why available balance changed (gross sales, fees, refunds, disputes held/lost, payouts).
Use inspect_payment to trace every debit/credit leg and ingestion source (webhook vs reconciler) for a specific payment ID.
Use drift_report and check_invariants to verify whether any webhooks were repaired, superseded, parked, or quarantined.`

type ExplainBalanceInput struct {
	Currency string `json:"currency,omitempty" jsonschema:"3-letter ISO-4217 currency code (default USD)"`
	Limit    int    `json:"limit,omitempty" jsonschema:"maximum recent balance-moving entries to list (default 15)"`
}

type InspectPaymentInput struct {
	PaymentID string `json:"payment_id" jsonschema:"Whop payment identifier, for example pay_01JWHOP000001"`
}

type InspectPaymentOutput struct {
	PaymentID string                    `json:"payment_id"`
	Entries   []ledger.JournalEntryView `json:"entries"`
}

type EmptyInput struct{}

type DriftOverview struct {
	ParkedEvents        int64 `json:"parked_events"`
	SupersededWebhooks  int64 `json:"superseded_webhooks"`
	RepairsPosted       int64 `json:"repairs_posted"`
	OpenIncidents       int64 `json:"open_incidents"`
	DisputeAlerts       int64 `json:"dispute_alerts"`
}

// New constructs a read-only MCP server backed by store.
func New(store *ledger.Store, version string) *mcp.Server {
	s := mcp.NewServer(
		&mcp.Implementation{Name: "whop-ledger", Version: version},
		&mcp.ServerOptions{Instructions: serverInstructions},
	)
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "explain_balance",
		Description: "Explain the current derived Whop balance for a currency by breaking down gross sales, fees, refunds, disputes held/lost, payouts, and the recent ledger entries that moved whop_balance.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ExplainBalanceInput) (*mcp.CallToolResult, BalanceExplanation, error) {
		exp, err := ExplainBalance(ctx, store, in.Currency, in.Limit)
		return nil, exp, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "inspect_payment",
		Description: "Return the chronological double-entry journal timeline (including debit/credit postings and webhook vs reconciler provenance) for a single Whop payment ID.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in InspectPaymentInput) (*mcp.CallToolResult, InspectPaymentOutput, error) {
		pid := strings.TrimSpace(in.PaymentID)
		if pid == "" {
			return nil, InspectPaymentOutput{}, fmt.Errorf("payment_id is required")
		}
		entries, err := store.PaymentTimeline(ctx, pid)
		if err != nil {
			return nil, InspectPaymentOutput{}, err
		}
		if entries == nil {
			entries = []ledger.JournalEntryView{}
		}
		return nil, InspectPaymentOutput{PaymentID: pid, Entries: entries}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "drift_report",
		Description: "Summarize reconciliation drift signals: parked out-of-order events, late webhooks superseded by reconciliation, total repair entries posted, open quarantined incidents, and dispute alerts.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ EmptyInput) (*mcp.CallToolResult, DriftOverview, error) {
		pool := store.Pool()
		var out DriftOverview
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM parked_events WHERE unparked_at IS NULL`).Scan(&out.ParkedEvents)
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM raw_events WHERE status = 'superseded_by_reconciler'`).Scan(&out.SupersededWebhooks)
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM journal_entries WHERE source = 'reconciler'`).Scan(&out.RepairsPosted)
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM drift_incidents WHERE NOT resolved AND kind <> 'dispute_alert'`).Scan(&out.OpenIncidents)
		_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM drift_incidents WHERE NOT resolved AND kind = 'dispute_alert'`).Scan(&out.DisputeAlerts)
		return nil, out, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "check_invariants",
		Description: "Run a live zero-sum accounting integrity check across all journal_entries and postings in Postgres.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ EmptyInput) (*mcp.CallToolResult, ledger.InvariantReport, error) {
		inv, err := store.CheckInvariants(ctx)
		return nil, inv, err
	})

	return s
}
