# whop-ledger

Double entry ledger and webhook reconciler for Whop payments.

Webhooks get dropped, retried, duplicated, or delivered out of order (`refund.created` showing up before `payment.succeeded`). `whop-ledger` ingests Whop webhooks into Postgres 16 as balanced double-entry journal entries and runs a periodic sweep against the Whop REST API to catch and repair anything missed.

![whop-ledger architecture](docs/assets/architecture.svg)

## How it stays accurate

Every event can reach the ledger through either the webhook stream or the reconciler, so losing a webhook causes at most one reconciliation cycle of lag instead of permanent drift.

To keep delayed webhooks from double-counting after a repair, deduplication runs at two layers in Postgres: `raw_events` enforces `UNIQUE (webhook_id)` for transport retries, and `journal_entries` enforces `UNIQUE (idempotency_key)` per domain transition (`payment:{id}:succeeded`, `refund:{id}:created`, etc.). If a delayed webhook shows up after the reconciler already repaired it, the applier marks it `superseded_by_reconciler` and posts nothing.

A deferred Postgres constraint trigger checks that every journal entry's postings sum to zero at commit time, and updates/deletes on posted entries are blocked. Amounts are parsed from Whop's JSON major-unit numbers via `json.Number` directly into `int64` minor units—no `float64` in the money path.

See [docs/design.md](docs/design.md) for the full design and trade-offs (including why Redis is left out and how amount mismatches are quarantined instead of auto-repaired).

## Status

v0.1.0. Everything in [docs/design.md](docs/design.md) is implemented and verified against PostgreSQL 16 and Whop's sandbox API (`sandbox-api.whop.com/api/v1`). See [docs/roadmap.md](docs/roadmap.md) for how it was built.

Download a binary from the [latest release](https://github.com/lathuthavarajah/whop/releases/latest) or install with Go:

```sh
go install github.com/lathuthavarajah/whop/cmd/whop-ledger@latest
```

Included packages:

- `internal/money` — exact decimal parsing (`json.Number` to `int64` minor units), ISO currency exponents, checked arithmetic, roundtrip fuzz tests, and AST static check blocking `float32`/`float64` across the money write path.
- `pkg/whopwebhook` — standalone zero-dependency Whop Standard Webhooks verifier (`ws_` raw-byte HMAC-SHA256 and `whsec_` fallback), key rotation, replay window, and `net/http` middleware.
- `internal/ledger` — Postgres 16 double-entry schema, deferred zero-sum and append-only triggers, idempotent `PostEntry` writer, derived balances, payment timelines, and posting rules for payments, partial refunds, disputes, payouts, and transfers.
- `internal/receiver` — `POST /webhooks/whop` intake handler with signature verification, `raw_events` persistence, `webhook_id` deduplication, and atomic latency/ingest counters.
- `internal/applier` — `FOR UPDATE SKIP LOCKED` worker, per-entity state machine, out-of-order `parked_events` with automatic parent-triggered unparking, `superseded_by_reconciler` detection, and idempotent `ReplaySince`.
- `internal/whopclient` — Whop v1 REST client pinned to `Api-Version-Date: 2026-12-08-4` (with cursor pagination, backoff retries, and live sandbox smoke test) plus a deterministic in-memory simulator.
- `internal/reconciler` — periodic/on-demand API sweep, missing-event auto-repair, stale-orphan rescue, immutable amount-mismatch quarantine, and property-based chaos convergence tests.
- `internal/api` & `web/` — REST Read API (`/balances`, `/entries`, `/timeline/{id}`, `/drift`, `/invariants`, `/export.csv`, `/metrics`, OpenAPI spec) and embedded seller dashboard with an interactive Chaos Sandbox Lab.
- `internal/chaos` & `cmd/whop-ledger` — signed fault scenarios, HTTP chaos proxy, concurrent load benchmark, and single-binary CLI (`serve`, `reconcile`, `replay`, `backfill`, `export`, `chaos`, `bench`, `mcp`).
- `internal/mcpserver` — read-only stdio MCP server exposing `explain_balance`, `inspect_payment`, `drift_report`, and `check_invariants` to coding agents.

## Using `pkg/whopwebhook` standalone

Whop signing secrets start with `ws_` and use the literal UTF-8 bytes as the HMAC-SHA256 key rather than base64-decoding like generic `whsec_` Standard Webhooks libraries expect. You can import the verifier on its own without pulling in the rest of the service:

```go
verifier, err := whopwebhook.New(os.Getenv("WHOP_WEBHOOK_SECRET"))
if err != nil {
	log.Fatal(err)
}

// pass the raw unread request body bytes:
if err := verifier.Verify(rawBody, r.Header); err != nil {
	http.Error(w, "invalid signature", http.StatusUnauthorized)
	return
}
```

## Quickstart

Run with Docker Compose (Postgres 16 + `whop-ledger` with the embedded dashboard and Chaos Sandbox Lab on `http://localhost:8080`):

```sh
docker compose up --build
```

Or run directly against a local PostgreSQL 16 database:

```sh
createdb whop_ledger
createdb whop_ledger_test
export DATABASE_URL="postgres://localhost:5432/whop_ledger?sslmode=disable"
make build
./bin/whop-ledger serve --seed-demo
```

Open `http://localhost:8080` to inspect derived balances, run the five signed Chaos Lab scenarios (`duplicate_storm`, `dropped_refund`, `out_of_order`, `late_after_reconcile`, `dispute_after_payout`), click through payment timelines, export balanced CSVs, or view `/metrics`.

To connect to a live Whop Sandbox account instead of the simulator, copy `.env.example` to `.env`, set `WHOP_API_KEY`, `WHOP_ACCOUNT_ID`, `WHOP_WEBHOOK_SECRET`, and `ENABLE_CHAOS_LAB=false`.

### MCP server

`whop-ledger mcp` exposes four read-only tools (`explain_balance`, `inspect_payment`, `drift_report`, `check_invariants`) over stdio for coding agents:

```json
{
  "mcpServers": {
    "whop-ledger": {
      "command": "whop-ledger",
      "args": ["mcp"],
      "env": {
        "DATABASE_URL": "postgres://localhost:5432/whop_ledger?sslmode=disable"
      }
    }
  }
}
```

### Deploy on Render + Neon

`render.yaml` deploys the single Dockerized Go binary on Render's free web tier. Point `DATABASE_URL` at a free Neon Postgres 16 database (or Render Postgres) with `SEED_DEMO=true` and `ENABLE_CHAOS_LAB=true`.

### Tests

```sh
make vet race
```

## Benchmarks

Measured locally with `whop-ledger bench` against PostgreSQL 16.16 on Apple Silicon (in-process HTTP handler with real `ws_` HMAC-SHA256 verification and Postgres `ON CONFLICT (webhook_id)` persistence, no Redis):

| Workload | Concurrency | Throughput | Ingest p50 / p99 | Ledger drain | Double-counted | Balanced |
| --- | :---: | :---: | :---: | :---: | :---: | :---: |
| 200 payments x 10x duplicates (2,000 reqs) | 16 | 45,445 req/s | 0.26 ms / 0.92 ms | 115 ms (200 entries) | 0 | true |
| 500 payments x 5x duplicates (2,500 reqs) | 20 | 43,776 req/s | 0.33 ms / 1.44 ms | 305 ms (500 entries) | 0 | true |

Reproduce locally:

```sh
DATABASE_URL="postgres://localhost:5432/whop_ledger_test?sslmode=disable" \
  whop-ledger bench -payments 200 -duplicates 10 -concurrency 16 2>/dev/null
```

## License

MIT
