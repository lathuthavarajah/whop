package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
)

const defaultTestDSN = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

func connectTestMCP(t *testing.T) (*mcp.ClientSession, *ledger.Store) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = defaultTestDSN
	}
	ctx := context.Background()
	pool, err := ledger.OpenPool(ctx, dsn)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("connect test postgres: %v", err)
		}
		t.Skipf("skipping postgres integration test (%v)", err)
	}
	t.Cleanup(pool.Close)

	if err := ledger.Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	const trunc = `
TRUNCATE TABLE
	postings, journal_entries, parked_events, raw_events,
	entity_states, reconcile_runs, drift_incidents, accounts
RESTART IDENTITY CASCADE;`
	if _, err := pool.Exec(ctx, trunc); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	store := ledger.NewStore(pool)
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := New(store, "test").Connect(ctx, serverT, nil); err != nil {
		t.Fatalf("mcp server connect: %v", err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("mcp client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, store
}

func TestMCPExplainBalanceAndInspectPayment(t *testing.T) {
	cs, store := connectTestMCP(t)
	ctx := context.Background()
	now := time.Now().UTC()

	usd := func(minor int64) money.Amount {
		a, _ := money.New(minor, "USD")
		return a
	}

	// Post a $100 payment ($3 fee) and a $40 refund repaired by reconciler.
	payEntry, _ := ledger.PaymentSucceededEntry(ledger.PaymentSucceededParams{
		PaymentID: "pay_mcp_1", Gross: usd(10000), Fee: usd(300), Source: ledger.SourceWebhook, WebhookID: "msg_1", OccurredAt: now,
	})
	refEntry, _ := ledger.RefundCreatedEntry(ledger.RefundCreatedParams{
		RefundID: "ref_mcp_1", PaymentID: "pay_mcp_1", Amount: usd(4000), Source: ledger.SourceReconciler, OccurredAt: now.Add(time.Minute),
	})
	if _, err := store.PostEntry(ctx, payEntry); err != nil {
		t.Fatalf("PostEntry payment: %v", err)
	}
	if _, err := store.PostEntry(ctx, refEntry); err != nil {
		t.Fatalf("PostEntry refund: %v", err)
	}

	// 1. explain_balance explains why available USD balance is $57.00.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "explain_balance",
		Arguments: map[string]any{"currency": "usd"},
	})
	if err != nil {
		t.Fatalf("CallTool(explain_balance): %v", err)
	}
	if res.IsError {
		t.Fatalf("explain_balance returned tool error: %+v", res.Content)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var exp BalanceExplanation
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatalf("unmarshal explain_balance: %v", err)
	}
	if exp.Available != "57.00 USD" || exp.Refunds != "40.00 USD" || !exp.Balanced {
		t.Fatalf("unexpected explain_balance: %+v", exp)
	}
	if !strings.Contains(exp.Summary, "57.00 USD") {
		t.Fatalf("summary missing available balance: %q", exp.Summary)
	}

	// 2. inspect_payment returns both entries (webhook + reconciler).
	insRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "inspect_payment",
		Arguments: map[string]any{"payment_id": "pay_mcp_1"},
	})
	if err != nil || insRes.IsError {
		t.Fatalf("inspect_payment failed: err=%v res=%+v", err, insRes)
	}
	insRaw, _ := json.Marshal(insRes.StructuredContent)
	var ins InspectPaymentOutput
	_ = json.Unmarshal(insRaw, &ins)
	if len(ins.Entries) != 2 {
		t.Fatalf("inspect_payment entries = %d, want 2", len(ins.Entries))
	}

	// 3. drift_report reports 1 reconciler repair posted.
	drRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "drift_report", Arguments: map[string]any{}})
	if err != nil || drRes.IsError {
		t.Fatalf("drift_report failed: err=%v res=%+v", err, drRes)
	}
	drRaw, _ := json.Marshal(drRes.StructuredContent)
	var dr DriftOverview
	_ = json.Unmarshal(drRaw, &dr)
	if dr.RepairsPosted != 1 {
		t.Fatalf("drift_report repairs_posted = %d, want 1", dr.RepairsPosted)
	}
}
