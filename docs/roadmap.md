# Roadmap

Goal: everything in [design.md](design.md) working and deployed by December 10.

| Day | Scope | Status |
| --- | --- | --- |
| December 6 | Architecture, design doc, exact decimal money package, and `pkg/whopwebhook` (`ws_` verifier) | In progress |
| December 7 | Postgres 16 double-entry schema, zero-sum & append-only triggers, posting rules, and HTTP webhook receiver | Planned |
| December 8 | `SKIP LOCKED` applier, out-of-order parking, Whop REST client + simulator, reconciler, and property-based chaos tests | Planned |
| December 9 | Read API, CSV export, CLI (`replay`, `backfill`, `chaos`, `bench`), and embedded dashboard with Chaos Sandbox Lab | Planned |
| December 10 | Stdio MCP server, Postgres 16 CI + chaos gate, GoReleaser binaries, public deployment, and published load-test numbers | Planned |

## Ideas for later

- Cross-check derived `whop_balance` against Whop's `/ledger_accounts/{id}` endpoint when `company:balance:read` is granted.
- Multi-tenant company isolation keyed by `account_id` (`biz_...`) with per-company webhook secrets.
- Support for recurring subscription proration credits and multi-party affiliate splits.
