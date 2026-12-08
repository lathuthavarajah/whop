-- Core double-entry accounting tables for whop-ledger.
-- Amounts are signed integer minor units (debits > 0, credits < 0).

CREATE TABLE IF NOT EXISTS accounts (
    id          BIGSERIAL PRIMARY KEY,
    code        TEXT NOT NULL,
    currency    CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    kind        TEXT NOT NULL CHECK (kind IN ('asset', 'liability', 'revenue', 'expense', 'contra_revenue')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (code, currency)
);

CREATE TABLE IF NOT EXISTS journal_entries (
    id              BIGSERIAL PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    event_type      TEXT NOT NULL,
    entity_type     TEXT NOT NULL,
    entity_id       TEXT NOT NULL,
    payment_id      TEXT NOT NULL DEFAULT '',
    source          TEXT NOT NULL CHECK (source IN ('webhook', 'reconciler', 'replay', 'backfill', 'manual')),
    webhook_id      TEXT,
    occurred_at     TIMESTAMPTZ NOT NULL,
    posted_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE INDEX IF NOT EXISTS idx_journal_entries_payment_id ON journal_entries (payment_id) WHERE payment_id <> '';
CREATE INDEX IF NOT EXISTS idx_journal_entries_entity ON journal_entries (entity_type, entity_id);
CREATE INDEX IF NOT EXISTS idx_journal_entries_occurred_at ON journal_entries (occurred_at DESC);

CREATE TABLE IF NOT EXISTS postings (
    id               BIGSERIAL PRIMARY KEY,
    journal_entry_id BIGINT NOT NULL REFERENCES journal_entries (id) ON DELETE RESTRICT,
    account_id       BIGINT NOT NULL REFERENCES accounts (id) ON DELETE RESTRICT,
    currency         CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    amount_minor     BIGINT NOT NULL CHECK (amount_minor <> 0),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_postings_journal_entry_id ON postings (journal_entry_id);
CREATE INDEX IF NOT EXISTS idx_postings_account_currency ON postings (account_id, currency);
