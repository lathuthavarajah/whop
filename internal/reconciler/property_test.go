package reconciler

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/lathuthavarajah/whop/internal/ledger"
	"github.com/lathuthavarajah/whop/internal/money"
	"github.com/lathuthavarajah/whop/internal/receiver"
	"github.com/lathuthavarajah/whop/internal/whopclient"
)

type synthWebhook struct {
	webhookID string
	eventType string
	entityID  string
	payload   []byte
}

// TestPropertyChaoticDeliveryConvergesToExactTruth generates randomized multi-currency
// financial histories, applies shuffling, 2-5x duplication, ~30% drops, and ~20% late
// delivery AFTER reconciliation, then proves the final Postgres 16 ledger equals the
// exact clean baseline to the minor unit with zero double-counting.
func TestPropertyChaoticDeliveryConvergesToExactTruth(t *testing.T) {
	pool, lStore, rStore, worker, sim, rec := openTestEnv(t)
	ctx := context.Background()

	rng := rand.New(rand.NewSource(20261208))
	currencies := []string{"USD", "EUR", "JPY"}
	const trials = 25

	for trial := 0; trial < trials; trial++ {
		if trial > 0 {
			const trunc = `
TRUNCATE TABLE
	postings, journal_entries, parked_events, raw_events,
	entity_states, reconcile_runs, drift_incidents, accounts
RESTART IDENTITY CASCADE;`
			if _, err := pool.Exec(ctx, trunc); err != nil {
				t.Fatalf("trial %d truncate: %v", trial, err)
			}
			sim.Reset()
		}

		now := time.Now().UTC().Truncate(time.Second)
		expected := make(map[string]map[ledger.AccountCode]int64)
		addExp := func(curr string, acct ledger.AccountCode, delta int64) {
			if expected[curr] == nil {
				expected[curr] = make(map[ledger.AccountCode]int64)
			}
			expected[curr][acct] += delta
		}

		var cleanWebhooks []synthWebhook
		seq := 0
		nextMsg := func() string {
			seq++
			return fmt.Sprintf("msg_t%d_%d", trial, seq)
		}

		numPayments := 6 + rng.Intn(7)
		for i := 0; i < numPayments; i++ {
			curr := currencies[rng.Intn(len(currencies))]
			grossMinor := int64(1000 + rng.Intn(9000))
			feeMinor := int64(50 + rng.Intn(400))
			netMinor := grossMinor - feeMinor

			grossAmt, _ := money.New(grossMinor, curr)
			feeAmt, _ := money.New(feeMinor, curr)
			payID := fmt.Sprintf("pay_t%d_%d", trial, i)

			sim.UpsertPayment(whopclient.Payment{
				ID: payID, Status: "succeeded", Amount: grossAmt, Fee: feeAmt, CreatedAt: now,
			})
			addExp(curr, ledger.AccountWhopBalance, netMinor)
			addExp(curr, ledger.AccountFees, feeMinor)
			addExp(curr, ledger.AccountGrossSales, -grossMinor)

			cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "payment.succeeded", payID, map[string]any{
				"id": payID, "status": "succeeded", "amount": grossAmt.DecimalString(), "fee": feeAmt.DecimalString(), "currency": curr,
			}))

			// 45% chance of a partial refund.
			if rng.Intn(100) < 45 {
				refMinor := int64(100 + rng.Intn(int(netMinor/2)))
				refAmt, _ := money.New(refMinor, curr)
				refID := fmt.Sprintf("ref_t%d_%d", trial, i)

				sim.UpsertRefund(whopclient.Refund{
					ID: refID, PaymentID: payID, Status: "succeeded", Amount: refAmt, CreatedAt: now,
				})
				addExp(curr, ledger.AccountRefunds, refMinor)
				addExp(curr, ledger.AccountWhopBalance, -refMinor)

				cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "refund.created", refID, map[string]any{
					"id": refID, "payment_id": payID, "status": "succeeded", "amount": refAmt.DecimalString(), "currency": curr,
				}))
			}

			// 35% chance of a dispute (open, won, or lost with fee).
			if rng.Intn(100) < 35 {
				dspMinor := int64(100 + rng.Intn(int(netMinor/2)))
				dspAmt, _ := money.New(dspMinor, curr)
				dspID := fmt.Sprintf("dsp_t%d_%d", trial, i)

				outcome := rng.Intn(3) // 0=open, 1=won, 2=lost
				status := "needs_response"
				var dspFeeAmt money.Amount
				dspFeeAmt, _ = money.New(0, curr)

				addExp(curr, ledger.AccountDisputesHeld, dspMinor)
				addExp(curr, ledger.AccountWhopBalance, -dspMinor)
				cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "dispute.created", dspID, map[string]any{
					"id": dspID, "payment_id": payID, "status": "needs_response", "amount": dspAmt.DecimalString(), "currency": curr,
				}))

				switch outcome {
				case 1:
					status = "won"
					addExp(curr, ledger.AccountWhopBalance, dspMinor)
					addExp(curr, ledger.AccountDisputesHeld, -dspMinor)
					cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "dispute.updated", dspID, map[string]any{
						"id": dspID, "payment_id": payID, "status": "won", "amount": dspAmt.DecimalString(), "currency": curr,
					}))
				case 2:
					status = "lost"
					dspFeeMinor := int64(500)
					dspFeeAmt, _ = money.New(dspFeeMinor, curr)
					addExp(curr, ledger.AccountDisputeLosses, dspMinor)
					addExp(curr, ledger.AccountDisputesHeld, -dspMinor)
					addExp(curr, ledger.AccountFees, dspFeeMinor)
					addExp(curr, ledger.AccountWhopBalance, -dspFeeMinor)
					cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "dispute.updated", dspID, map[string]any{
						"id": dspID, "payment_id": payID, "status": "lost", "amount": dspAmt.DecimalString(), "fee": dspFeeAmt.DecimalString(), "currency": curr,
					}))
				}

				sim.UpsertDispute(whopclient.Dispute{
					ID: dspID, PaymentID: payID, Status: status, Amount: dspAmt, Fee: dspFeeAmt, CreatedAt: now,
				})
			}

			// 30% chance of a payout (paid or reversed).
			if rng.Intn(100) < 30 {
				poMinor := int64(200 + rng.Intn(1500))
				poAmt, _ := money.New(poMinor, curr)
				poID := fmt.Sprintf("po_t%d_%d", trial, i)
				reversed := rng.Intn(100) < 35

				status := "paid"
				addExp(curr, ledger.AccountPaidOut, poMinor)
				addExp(curr, ledger.AccountWhopBalance, -poMinor)
				cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "payout.paid", poID, map[string]any{
					"id": poID, "status": "paid", "amount": poAmt.DecimalString(), "currency": curr,
				}))

				if reversed {
					status = "reversed"
					addExp(curr, ledger.AccountWhopBalance, poMinor)
					addExp(curr, ledger.AccountPaidOut, -poMinor)
					cleanWebhooks = append(cleanWebhooks, makeSynthWebhook(nextMsg(), "payout.reversed", poID, map[string]any{
						"id": poID, "status": "reversed", "amount": poAmt.DecimalString(), "currency": curr,
					}))
				}

				sim.UpsertPayout(whopclient.Payout{
					ID: poID, Status: status, Amount: poAmt, CreatedAt: now,
				})
			}
		}

		// Partition clean webhooks into: immediate chaotic batch (with 2-5x dups),
		// permanently dropped (~30%), and late webhooks delivered AFTER reconciliation (~20%).
		var immediate []synthWebhook
		var late []synthWebhook
		for _, wh := range cleanWebhooks {
			roll := rng.Intn(100)
			switch {
			case roll < 30:
				// Dropped completely; must be recovered by reconciler.
				continue
			case roll < 50:
				// Held back until AFTER reconciler repairs it; must not double-count!
				late = append(late, wh)
			default:
				immediate = append(immediate, wh)
				// Duplicate 1-4 extra times (mix of same webhook-id and brand-new webhook-id).
				extraDups := 1 + rng.Intn(4)
				for d := 0; d < extraDups; d++ {
					dup := wh
					if d%2 == 1 {
						dup.webhookID = wh.webhookID + fmt.Sprintf("_retry_%d", d)
					}
					immediate = append(immediate, dup)
				}
			}
		}

		// Shuffle immediate delivery order aggressively so child events precede parents.
		rng.Shuffle(len(immediate), func(i, j int) {
			immediate[i], immediate[j] = immediate[j], immediate[i]
		})

		// Deliver chaotic immediate stream -> drain applier.
		for _, wh := range immediate {
			if _, err := rStore.InsertRaw(ctx, receiver.RawEventRecord{
				WebhookID:        wh.webhookID,
				EventType:        wh.eventType,
				EntityID:         wh.entityID,
				WebhookTimestamp: now,
				Payload:          wh.payload,
			}); err != nil {
				t.Fatalf("trial %d InsertRaw: %v", trial, err)
			}
		}
		if _, err := worker.Drain(ctx, 5000); err != nil {
			t.Fatalf("trial %d Drain immediate: %v", trial, err)
		}

		// Run one reconciliation pass to repair all drops and rescue any parked orphans.
		if _, err := rec.ReconcileOnce(ctx); err != nil {
			t.Fatalf("trial %d ReconcileOnce: %v", trial, err)
		}
		if _, err := worker.Drain(ctx, 5000); err != nil {
			t.Fatalf("trial %d Drain post-reconcile: %v", trial, err)
		}

		// Now deliver the delayed late webhooks AFTER reconciliation already repaired them!
		rng.Shuffle(len(late), func(i, j int) {
			late[i], late[j] = late[j], late[i]
		})
		for _, wh := range late {
			if _, err := rStore.InsertRaw(ctx, receiver.RawEventRecord{
				WebhookID:        wh.webhookID,
				EventType:        wh.eventType,
				EntityID:         wh.entityID,
				WebhookTimestamp: now,
				Payload:          wh.payload,
			}); err != nil {
				t.Fatalf("trial %d InsertRaw late: %v", trial, err)
			}
		}
		if _, err := worker.Drain(ctx, 5000); err != nil {
			t.Fatalf("trial %d Drain late: %v", trial, err)
		}

		// Assert exact convergence to clean ground-truth balances across all currencies & accounts.
		for curr, accts := range expected {
			for acct, want := range accts {
				got, err := lStore.BalanceByCode(ctx, acct, curr)
				if err != nil {
					t.Fatalf("trial %d BalanceByCode(%s, %s): %v", trial, acct, curr, err)
				}
				if got.Minor != want {
					t.Fatalf("trial %d DRIFT on %s/%s: got %d, want %d", trial, curr, acct, got.Minor, want)
				}
			}
		}

		if parked, _ := worker.CountParked(ctx); parked != 0 {
			t.Fatalf("trial %d left %d parked events", trial, parked)
		}
		inv, err := lStore.CheckInvariants(ctx)
		if err != nil {
			t.Fatalf("trial %d CheckInvariants: %v", trial, err)
		}
		if !inv.Balanced || inv.UnbalancedEntries != 0 {
			t.Fatalf("trial %d unbalanced ledger: %+v", trial, inv)
		}
	}
}

func makeSynthWebhook(msgID, eventType, entityID string, data map[string]any) synthWebhook {
	raw, _ := json.Marshal(map[string]any{
		"id":   msgID,
		"type": eventType,
		"data": data,
	})
	return synthWebhook{
		webhookID: msgID,
		eventType: eventType,
		entityID:  entityID,
		payload:   raw,
	}
}
