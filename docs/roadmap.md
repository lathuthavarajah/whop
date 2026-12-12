# Roadmap

Goal: everything in [design.md](design.md) working by December 10. Done, released as v0.1.0.

| Day | Scope | Status |
| --- | --- | --- |
| December 6 | Architecture, design doc, exact decimal money package, and `pkg/whopwebhook` (`ws_` verifier) | Done |
| December 7 | Postgres 16 double-entry schema, zero-sum & append-only triggers, posting rules, and HTTP webhook receiver | Done |
| December 8 | `SKIP LOCKED` applier, out-of-order parking, Whop REST client + simulator, reconciler, and property-based chaos tests | Done |
| December 9 | Read API, CSV export, CLI (`replay`, `backfill`, `chaos`, `bench`), and embedded dashboard with Chaos Sandbox Lab | Done |
| December 10 | Stdio MCP server, Postgres 16 CI + chaos gate, GoReleaser binaries, deploy config, and published load-test numbers | Done |

## Ideas for later

- Cross-check derived `whop_balance` against Whop's `/ledger_accounts/{id}` endpoint when `company:balance:read` is granted.
- Multi-tenant company isolation keyed by `account_id` (`biz_...`) with per-company webhook secrets.
- Support for recurring subscription proration credits and multi-party affiliate splits.
