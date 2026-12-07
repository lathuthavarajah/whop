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

## Standalone webhook package

If you only need to verify Whop Standard Webhooks in Go without pulling in an SDK, `pkg/whopwebhook` has zero external dependencies and handles Whop's `ws_` raw-byte HMAC key directly:

```go
verifier, err := whopwebhook.New(os.Getenv("WHOP_WEBHOOK_SECRET"))
if err != nil {
    log.Fatal(err)
}
// inside your net/http handler, pass the raw unread body bytes:
if err := verifier.Verify(rawBody, r.Header); err != nil {
    http.Error(w, "invalid signature", http.StatusUnauthorized)
    return
}
```

## CLI surface

| Command | Description |
| --- | --- |
| `whop-ledger serve` | Run the webhook receiver, applier worker, reconciler, Read API, `/metrics`, and embedded dashboard |
| `whop-ledger reconcile` | Run a single reconciliation pass against the Whop API and print drift summary |
| `whop-ledger replay --since <rfc3339>` | Rebuild ledger state from persisted `raw_events` |
| `whop-ledger backfill` | Import historical payments, refunds, disputes, and payouts from the Whop API |
| `whop-ledger export --format csv` | Export balanced ledger entries for accounting |
| `whop-ledger chaos` | Fire signed fault scenarios (duplicates, drops, out-of-order, late delivery) |
| `whop-ledger bench` | Measure webhook ingest latency, sustained throughput, and end-to-end ledger lag |
| `whop-ledger mcp` | Serve read-only ledger inspection tools over stdio for coding agents |

## Local setup

Requires Go 1.24+ and PostgreSQL 16:

```sh
createdb whop_ledger
createdb whop_ledger_test
export DATABASE_URL="postgres://localhost:5432/whop_ledger?sslmode=disable"
make vet race
```

## Repository layout

```text
cmd/whop-ledger/   CLI and HTTP server entrypoint
pkg/whopwebhook/   Zero-dependency Whop Standard Webhooks verifier (ws_ + whsec_)
internal/money/    Exact decimal-to-minor-unit money types (no float64)
internal/ledger/   Postgres 16 schema, posting rules, and invariant store
internal/receiver/ HTTP webhook intake and raw event persistence
internal/applier/  SKIP LOCKED worker, state machine, and out-of-order parking
internal/whopclient/ Whop REST API client and deterministic sandbox simulator
internal/reconciler/ Periodic API sweep, auto-repair, and drift quarantine
internal/api/      REST Read API, CSV export, OpenAPI spec, and /metrics
internal/chaos/    Signed fault injector and concurrency load benchmark
internal/mcpserver/ Stdio MCP tools (explain_balance, inspect_payment, drift_report)
web/               Embedded seller dashboard and interactive Chaos Sandbox Lab
docs/              Design RFC, roadmap, OpenAPI spec, and SVG diagrams
```

## License

MIT
