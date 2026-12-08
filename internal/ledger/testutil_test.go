package ledger

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultTestDatabaseURL = "postgres://localhost:5432/whop_ledger_test?sslmode=disable"

// openTestPool connects to TEST_DATABASE_URL (or local whop_ledger_test),
// runs migrations, and truncates all tables so each test starts clean.
func openTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = defaultTestDatabaseURL
	}

	ctx := context.Background()
	pool, err := OpenPool(ctx, dsn)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("failed to connect to test postgres in CI: %v", err)
		}
		t.Skipf("skipping postgres integration test (%v)", err)
	}
	t.Cleanup(pool.Close)

	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}

	resetTestTables(t, pool)
	return pool
}

func resetTestTables(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	const stmt = `
TRUNCATE TABLE
	postings,
	journal_entries,
	parked_events,
	raw_events,
	entity_states,
	reconcile_runs,
	drift_incidents,
	accounts
RESTART IDENTITY CASCADE;`
	if _, err := pool.Exec(context.Background(), stmt); err != nil {
		t.Fatalf("truncate test tables: %v", err)
	}
}
