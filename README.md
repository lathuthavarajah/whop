# whop-ledger

Turn a Whop business's webhook stream into a Postgres 16 double-entry ledger, then prove it against the Whop REST API every few minutes.

Webhooks get dropped, retried, duplicated, or delivered out of order (`refund.created` arriving before `payment.succeeded`). `whop-ledger` pairs a fast webhook receiver and state-machine applier with a periodic reconciler so any missed event is caught and repaired within one cycle, with zero double-counting even under 10x duplicate delivery or late webhooks arriving after reconciliation.

![whop-ledger architecture](docs/assets/architecture.svg)

## Status

In progress (targeting v0.1.0 by December 10). See [docs/design.md](docs/design.md) for the full architecture and [docs/roadmap.md](docs/roadmap.md) for daily milestones.

## Guarantees

- **Two-layer idempotency:** Transport dedupe on `raw_events.webhook_id` plus semantic accounting dedupe on `journal_entries.idempotency_key` (`payment:{id}:succeeded`, `refund:{id}:created`, etc.). If a delayed webhook arrives after the reconciler already repaired it, the applier marks it `superseded_by_reconciler` with zero double-counting.
- **Database-enforced double entry:** A `DEFERRABLE INITIALLY DEFERRED` Postgres constraint trigger rejects any transaction whose postings do not sum to zero per `(journal_entry_id, currency)`. Journal entries and postings are append-only (`UPDATE`/`DELETE` blocked by trigger).
- **Order independence:** Child events arriving before their parent park in `parked_events`, wake automatically when the parent commits, and trigger a targeted API lookup if orphaned longer than 10 minutes.
- **No floating-point money:** Whop's JSON major-unit amounts (e.g. `50.0`) are parsed via `json.Number` exact decimal arithmetic directly into `int64` minor units with explicit ISO-4217 currency codes.
- **Whop-native webhook verification:** Standalone zero-dependency Go package (`pkg/whopwebhook`) handling Whop's `ws_` raw-byte HMAC-SHA256 secrets, space-separated `v1` key rotation, constant-time comparison, and 5-minute replay window.
