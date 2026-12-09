package whopclient

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveSandboxSmoke verifies all five read endpoints against Whop's live
// sandbox API when WHOP_API_KEY is explicitly set in the environment.
func TestLiveSandboxSmoke(t *testing.T) {
	apiKey := os.Getenv("WHOP_API_KEY")
	if apiKey == "" {
		t.Skip("set WHOP_API_KEY to run live Whop sandbox smoke test")
	}

	client, err := NewHTTPClient(Config{
		APIKey:         apiKey,
		AccountID:      os.Getenv("WHOP_ACCOUNT_ID"),
		BaseURL:        os.Getenv("WHOP_API_BASE_URL"),
		APIVersionDate: os.Getenv("WHOP_API_VERSION_DATE"),
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if _, err := client.ListPayments(ctx, time.Time{}); err != nil {
		t.Fatalf("live ListPayments: %v", err)
	}
	if _, err := client.ListRefunds(ctx, time.Time{}); err != nil {
		t.Fatalf("live ListRefunds: %v", err)
	}
	if _, err := client.ListDisputes(ctx, time.Time{}); err != nil {
		t.Fatalf("live ListDisputes: %v", err)
	}
	if _, err := client.ListPayouts(ctx, time.Time{}); err != nil {
		t.Fatalf("live ListPayouts: %v", err)
	}
	if _, err := client.ListTransfers(ctx, time.Time{}); err != nil {
		t.Fatalf("live ListTransfers: %v", err)
	}
}
