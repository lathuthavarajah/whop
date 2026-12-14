# whop-ledger

Double-entry ledger and webhook reconciler for Whop payments, written in Go on PostgreSQL 16.

**Live demo:** https://whop-ledger.onrender.com

Webhooks get dropped, retried, duplicated, or delivered out of order (`refund.created` landing before `payment.succeeded`). `whop-ledger` writes Whop money events into Postgres as balanced double-entry journal entries and sweeps the Whop REST API on a schedule to catch and repair anything missed.

![whop-ledger architecture](docs/assets/architecture.svg)

## How it works

Every event can reach the ledger from either the webhook stream or the API reconciler, so a dropped webhook causes at most one reconciliation cycle of lag instead of permanent drift.

- **Two-layer dedupe:** `raw_events` enforces `UNIQUE (webhook_id)` for transport retries, and `journal_entries` enforces `UNIQUE (idempotency_key)` per domain transition (`payment:{id}:succeeded`, `refund:{id}:created`, etc.). If a delayed webhook arrives after the reconciler already repaired it, the applier marks it `superseded_by_reconciler` and posts nothing.
- **Out-of-order safety:** Child events that arrive before their parent payment are parked in `parked_events` and unparked atomically when the parent commits.
- **Database-enforced invariants:** A deferred Postgres trigger checks that every entry's postings sum to zero at commit time, and updates/deletes on posted entries are blocked. Amounts are parsed via `json.Number` directly into `int64` minor units with no `float64` in the money path.
- **Standalone webhook verifier:** `pkg/whopwebhook` is a zero-dependency Go package for Whop's `ws_` Standard Webhooks signatures (literal UTF-8 HMAC-SHA256 key, plus `whsec_` fallback).

See [docs/design.md](docs/design.md) for trade-offs and schema details.

## Quickstart

Run locally with Docker Compose (Postgres 16 + dashboard on `http://localhost:8080`):

```sh
docker compose up --build
```

Or run against a local Postgres 16 database:

```sh
createdb whop_ledger
createdb whop_ledger_test
export DATABASE_URL="postgres://localhost:5432/whop_ledger?sslmode=disable"
make build
./bin/whop-ledger serve --seed-demo
```

You can also grab a binary from the [latest release](https://github.com/lathuthavarajah/whop/releases/latest) or install with Go:

```sh
go install github.com/lathuthavarajah/whop/cmd/whop-ledger@latest
```

To point at a live Whop Sandbox account instead of the built-in simulator, copy `.env.example` to `.env` and set `WHOP_API_KEY`, `WHOP_ACCOUNT_ID`, `WHOP_WEBHOOK_SECRET`, and `ENABLE_CHAOS_LAB=false`.

## Using `pkg/whopwebhook` standalone

Whop signing secrets start with `ws_` and use the raw UTF-8 bytes as the HMAC-SHA256 key rather than base64-decoding like generic `whsec_` libraries expect:

```go
verifier, err := whopwebhook.New(os.Getenv("WHOP_WEBHOOK_SECRET"))
if err != nil {
	log.Fatal(err)
}

if err := verifier.Verify(rawBody, r.Header); err != nil {
	http.Error(w, "invalid signature", http.StatusUnauthorized)
	return
}
```

## Repo layout

- `pkg/whopwebhook`: standalone Standard Webhooks verifier and HTTP middleware
- `internal/money`: exact decimal parsing (`json.Number` to `int64`), currency exponents, and AST zero-float check
- `internal/ledger`: Postgres 16 schema, triggers, idempotent `PostEntry` store, and posting rules
- `internal/receiver` & `internal/applier`: webhook intake, `FOR UPDATE SKIP LOCKED` worker, and out-of-order parking
- `internal/whopclient` & `internal/reconciler`: Whop v1 REST client (`Api-Version-Date: 2026-12-08-4`), API sweep, repairs, and mismatch quarantine
- `internal/api`, `internal/chaos`, `web/`: REST API, Prometheus `/metrics`, fault simulator, and embedded dashboard
- `internal/mcpserver`: read-only stdio MCP server (`explain_balance`, `inspect_payment`, `drift_report`, `check_invariants`)
- `cmd/whop-ledger`: single binary CLI (`serve`, `reconcile`, `replay`, `backfill`, `export`, `chaos`, `bench`, `mcp`)

## Benchmarks

Measured with `whop-ledger bench` against PostgreSQL 16.16 on Apple Silicon (real `ws_` HMAC-SHA256 verification and Postgres `ON CONFLICT (webhook_id)` persistence):

| Workload | Concurrency | Throughput | Ingest p50 / p99 | Ledger drain | Double-counted | Balanced |
| --- | :---: | :---: | :---: | :---: | :---: | :---: |
| 200 payments x 10x duplicates (2,000 reqs) | 16 | 45,445 req/s | 0.26 ms / 0.92 ms | 115 ms (200 entries) | 0 | true |
| 500 payments x 5x duplicates (2,500 reqs) | 20 | 43,776 req/s | 0.33 ms / 1.44 ms | 305 ms (500 entries) | 0 | true |

Run tests or reproduce the benchmark locally:

```sh
make vet race
DATABASE_URL="postgres://localhost:5432/whop_ledger_test?sslmode=disable" \
  whop-ledger bench -payments 200 -duplicates 10 -concurrency 16 2>/dev/null
```

## License

MIT
