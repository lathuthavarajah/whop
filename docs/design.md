# Design

## Problem

Businesses integrating Whop payments usually maintain their own revenue, refund, dispute, and payout records by listening to webhooks. Over time those records drift from Whop's actual balances:

- Webhooks get dropped, retried, or delivered more than once.
- Events arrive out of order (for example, `refund.created` landing before `payment.succeeded`).
- Partial refunds, disputes resolved as won or lost, and payout reversals mutate balances in ways that are easy to double-count or miss when stored as mutable totals.
- Whop's REST API returns monetary values as JSON numbers in major units (for example, `50.0`), which silently lose precision if unmarshaled into `float64`.

`whop-ledger` solves this by pairing a real-time webhook pipeline with a periodic API reconciler, both writing into a single Postgres 16 double-entry ledger enforced by database constraints.

## Architecture

![whop-ledger architecture](assets/architecture.svg)

Every financial event reaches the ledger through two independent paths:

1. **Fast path (webhooks):** `POST /webhooks/whop` verifies the Standard Webhooks signature over the raw request body, persists the raw event to `raw_events`, and immediately returns `200 OK`. A background worker claims unapplied events via `SELECT ... FOR UPDATE SKIP LOCKED`, runs the per-entity state machine, posts balanced journal entries, and marks the event applied in one database transaction.
2. **Slow path (reconciler):** A scheduled sweep polls the Whop REST API (`/payments`, `/refunds`, `/disputes`, `/payouts`, `/transfers`) with `Api-Version-Date` pinned, compares API state against the ledger, and posts missing repair entries tagged `source = 'reconciler'`.

Either path alone can reconstruct the ledger. Losing a webhook causes temporary lag of at most one reconciliation cycle, never permanent drift.

## Two-layer idempotency

Deduplicating solely on `webhook-id` is insufficient once a reconciler exists. Consider a delayed refund webhook `msg_123` for refund `ref_abc`:

1. `msg_123` is delayed in transit for six minutes.
2. At minute five, the reconciler discovers `ref_abc` from `GET /refunds` and posts a repair journal entry.
3. At minute six, `msg_123` finally arrives. Its `webhook-id` has never been seen before.

If only `webhook-id` were checked, the refund would be posted twice.

`whop-ledger` enforces idempotency at two separate layers in Postgres:

- **Layer 1 — Transport (`raw_events.webhook_id`):** `UNIQUE (webhook_id)` drops exact duplicate webhook deliveries at intake (`INSERT ... ON CONFLICT DO NOTHING`).
- **Layer 2 — Semantic accounting (`journal_entries.idempotency_key`):** Every domain transition maps to one deterministic key (for example, `payment:pay_123:succeeded`, `refund:ref_abc:created`, `dispute:dsp_9:lost`, `payout:po_7:reversed`). Both the webhook applier and the reconciler write against the same unique key.

When `msg_123` arrives late after the reconciler already posted `refund:ref_abc:created`, the applier records the raw webhook, detects the existing journal entry, marks the raw event `superseded_by_reconciler`, and writes zero duplicate postings.

## Double-entry invariants

The ledger is stored in Postgres 16 across `accounts`, `journal_entries`, and `postings`:

- **Zero-sum entries:** A `DEFERRABLE INITIALLY DEFERRED` constraint trigger on `postings` verifies at transaction commit that `SUM(amount_minor) = 0` for every `(journal_entry_id, currency)` pair. Any unbalanced write is rejected by the database.
- **Append-only history:** A trigger blocks `UPDATE` and `DELETE` on `journal_entries` and `postings`. Corrections are always new reversing entries.
- **Derived balances:** Account balances are computed from postings rather than maintained as mutable counters.
- **Integer minor units:** Every amount is stored as a signed `BIGINT` in minor units alongside an explicit ISO-4217 currency code. Incoming JSON major-unit values are parsed via `json.Number` exact decimal string arithmetic without ever touching `float64`.

## Chart of accounts and posting rules

Accounts are scoped per currency (`usd`, `eur`, `gbp`, `jpy`, etc.). Debits are positive (`+`) and credits are negative (`-`), so every balanced entry sums to zero.

| Event / transition | Debit (`+`) | Credit (`-`) | Idempotency key |
| --- | --- | --- | --- |
| `payment.succeeded` | `whop_balance` (net), `fees` | `gross_sales` (gross) | `payment:{id}:succeeded` |
| `refund.created` (full or partial) | `refunds` | `whop_balance` | `refund:{id}:created` |
| `dispute.created` | `disputes_held` | `whop_balance` | `dispute:{id}:created` |
| `dispute.updated` (`won`) | `whop_balance` | `disputes_held` | `dispute:{id}:won` |
| `dispute.updated` (`lost`) | `dispute_losses` (+ `fees` if dispute fee) | `disputes_held` (+ `whop_balance` for fee) | `dispute:{id}:lost` |
| `payout` (`paid`) | `paid_out` | `whop_balance` | `payout:{id}:paid` |
| `payout` (`reversed`) | `whop_balance` | `paid_out` | `payout:{id}:reversed` |
| `transfer.completed` | `transfers_out` | `whop_balance` | `transfer:{id}:completed` |

Non-posting lifecycle states (`payment.pending`, `payment.requires_action`, `payment.failed`, `dispute_alert.created`, `payout.requested`) update `entity_states` and surface alerts without writing journal postings.
