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

-- Ensure every posting matches its account's currency.
CREATE OR REPLACE FUNCTION check_posting_account_currency()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    acct_currency CHAR(3);
BEGIN
    SELECT currency INTO acct_currency FROM accounts WHERE id = NEW.account_id;
    IF acct_currency IS NULL THEN
        RAISE EXCEPTION 'account % does not exist', NEW.account_id;
    END IF;
    IF acct_currency <> NEW.currency THEN
        RAISE EXCEPTION 'posting currency % does not match account % currency %',
            NEW.currency, NEW.account_id, acct_currency;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_postings_currency_match ON postings;
CREATE TRIGGER trg_postings_currency_match
    BEFORE INSERT ON postings
    FOR EACH ROW
    EXECUTE FUNCTION check_posting_account_currency();

-- Deferred constraint trigger enforcing double-entry balance at commit time:
-- every (journal_entry_id, currency) group must sum to 0 with at least 2 postings.
CREATE OR REPLACE FUNCTION check_journal_entry_balanced()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    target_entry_id BIGINT;
    posting_count   BIGINT;
    imbalance       BIGINT;
BEGIN
    target_entry_id := COALESCE(NEW.journal_entry_id, OLD.journal_entry_id);

    SELECT COUNT(*) INTO posting_count
    FROM postings
    WHERE journal_entry_id = target_entry_id;

    IF posting_count < 2 THEN
        RAISE EXCEPTION 'journal_entry % must have at least 2 postings (got %)',
            target_entry_id, posting_count;
    END IF;

    SELECT SUM(amount_minor) INTO imbalance
    FROM postings
    WHERE journal_entry_id = target_entry_id
    GROUP BY currency
    HAVING SUM(amount_minor) <> 0
    LIMIT 1;

    IF FOUND THEN
        RAISE EXCEPTION 'journal_entry % is unbalanced (non-zero currency sum: %)',
            target_entry_id, imbalance;
    END IF;

    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS trg_postings_zero_sum ON postings;
CREATE CONSTRAINT TRIGGER trg_postings_zero_sum
    AFTER INSERT OR UPDATE OR DELETE ON postings
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
    EXECUTE FUNCTION check_journal_entry_balanced();

-- Append-only guard: posted journal entries and postings cannot be updated or deleted.
CREATE OR REPLACE FUNCTION reject_ledger_mutation()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION '% is append-only; use a reversing journal entry instead', TG_TABLE_NAME;
END;
$$;

DROP TRIGGER IF EXISTS trg_journal_entries_append_only ON journal_entries;
CREATE TRIGGER trg_journal_entries_append_only
    BEFORE UPDATE OR DELETE ON journal_entries
    FOR EACH ROW
    EXECUTE FUNCTION reject_ledger_mutation();

DROP TRIGGER IF EXISTS trg_postings_append_only ON postings;
CREATE TRIGGER trg_postings_append_only
    BEFORE UPDATE OR DELETE ON postings
    FOR EACH ROW
    EXECUTE FUNCTION reject_ledger_mutation();
