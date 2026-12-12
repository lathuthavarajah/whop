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

![double-entry account flows](assets/double-entry.svg)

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

## Out-of-order events and parking

![applier state machine and out-of-order parking](assets/state-machine.svg)

A `refund.created` or `dispute.created` event can arrive before `payment.succeeded`. Applying it naively fails referential checks or creates broken payment timelines.

Instead, events are applied through a per-entity state machine:

1. If a child event references a parent `payment_id` that has not reached `succeeded` in `entity_states`, the applier moves the event to `parked_events` keyed by `parent_id`.
2. When `payment.succeeded` commits, the applier wakes every parked event waiting on that `payment_id` in the same processing cycle so they apply immediately.
3. If an event remains parked for more than 10 minutes without its parent arriving, the reconciler issues a targeted single-entity lookup (`GET /payments/{id}`) rather than waiting for a full watermark sweep.

## Reconciler: auto-repair vs. quarantine

Not all drift should be auto-repaired. The reconciler classifies every discrepancy into one of two categories:

- **Auto-repair (`missing_webhook`, `stale_state`):** Whop's API reports a settled payment, refund, dispute resolution, or payout that does not yet have a corresponding `idempotency_key` in `journal_entries`. The reconciler posts the missing balanced entry tagged `source = 'reconciler'` and increments the drift-repaired counter.
- **Quarantine (`amount_mismatch`):** A journal entry for the same `idempotency_key` already exists, but its minor-unit amount or currency disagrees with the API response. Because journal history is append-only, the reconciler never silently overwrites or reverses it; it writes a `drift_incidents` record with full payloads and surfaces a critical alert for manual review.

## Webhook verification (`ws_` secret handling)

Whop signs webhooks using the Standard Webhooks headers (`webhook-id`, `webhook-timestamp`, `webhook-signature`) with HMAC-SHA256 over `"{webhook-id}.{webhook-timestamp}.{raw-body}"`.

One important Whop-specific detail: generic Standard Webhooks libraries assume signing secrets start with `whsec_` and base64-decode the remainder before computing the HMAC. Whop issues signing secrets prefixed with `ws_` and uses the **raw UTF-8 bytes of the entire `ws_...` string** directly as the HMAC key. Passing a Whop secret into a strict `whsec_` library causes verification to fail.

`pkg/whopwebhook` is a standalone, zero-dependency Go package that handles `ws_` raw-byte keys (while still supporting `whsec_` base64 keys), space-separated `v1,<base64>` signatures for key rotation, constant-time comparison via `hmac.Equal`, and a configurable replay window (default 5 minutes).

## Trade-offs and alternatives rejected

### No Redis for webhook deduplication

An earlier sketch put Redis in front of Postgres as a fast `webhook-id` pre-check. Redis is omitted here on purpose:

- Postgres must remain the source of truth for `UNIQUE (webhook_id)` regardless, because a cache eviction or failover cannot be allowed to cause double-counting.
- At target single-node intake (~2,000 events/s), a direct `INSERT INTO raw_events ... ON CONFLICT (webhook_id) DO NOTHING` on a narrow B-tree index comfortably stays under 20 ms p99 without maintaining an extra networked dependency.
- Dropping Redis removes an entire class of split-brain and operational failure modes while keeping deployment to one binary and one database.

### Single Go binary with embedded dashboard

Rather than splitting the seller dashboard into a separate Next.js service with its own build pipeline, CORS configuration, and deployment target, the UI is bundled with `esbuild` and embedded into `whop-ledger` via `embed.FS`. One binary serves the webhook receiver, Read API, Prometheus `/metrics`, interactive Chaos Sandbox Lab, and seller dashboard—and can run standalone or inside a Whop App iframe.

### Derived balances instead of mutable balance columns

Maintaining a `current_balance` column updated alongside every posting introduces row-level lock contention on hot merchant accounts and allows balance drift if any code path forgets an update. Computing balances from indexed `postings` guarantees that reported balances always equal the immutable journal history.

## Live Whop Sandbox notes

Testing against `https://sandbox-api.whop.com/api/v1` with `Api-Version-Date: 2026-12-08-4` surfaced two contract details built directly into `internal/whopclient`:

- `GET /payouts` returns `400 bad_request` (`account_id or user_id is required`) even when authenticated with a company API key unless `account_id=<biz_...>` is supplied explicitly.
- `page_info.total_count`, `start_cursor`, and `end_cursor` can be JSON `null`, so cursor pagination treats them as nullable pointers.

## Measured performance (validating the no-Redis trade-off)

Running `whop-ledger bench` against local PostgreSQL 16.16 (Apple Silicon, real `ws_` HMAC-SHA256 verification, `INSERT INTO raw_events ... ON CONFLICT (webhook_id) DO NOTHING`):

- 2,000 webhooks (200 payments × 10× duplicates, 16 workers): **45,445 req/s**, **0.26 ms p50 / 0.92 ms p99**, **0 double-counted**.
- 2,500 webhooks (500 payments × 5× duplicates, 20 workers): **43,776 req/s**, **0.33 ms p50 / 1.44 ms p99**, **305 ms** single-worker ACID journal drain (~1,639 balanced entries/s), **0 double-counted**.
