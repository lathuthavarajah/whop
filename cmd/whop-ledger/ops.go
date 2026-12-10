package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/lathuthavarajah/whop/internal/whopclient"
)

func runReconcile(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.EnableChaosLab = false
	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, cfg.WhopAPIKey == "")
	if err != nil {
		return err
	}
	defer stack.closeFn()

	sum, err := stack.reconciler.ReconcileOnce(ctx)
	if err != nil {
		return err
	}
	return printJSON(sum)
}

func runReplay(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("replay", flag.ContinueOnError)
	sinceRaw := fs.String("since", "", "RFC3339 timestamp or YYYY-MM-DD start date (defaults to 24h ago)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	since, err := parseSinceFlag(*sinceRaw, 24*time.Hour)
	if err != nil {
		return err
	}

	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	stats, err := stack.applier.ReplaySince(ctx, since)
	if err != nil {
		return err
	}
	return printJSON(stats)
}

func runBackfill(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("backfill", flag.ContinueOnError)
	sinceRaw := fs.String("since", "", "optional RFC3339 or YYYY-MM-DD start date (blank = full history)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var since time.Time
	if *sinceRaw != "" {
		var err error
		since, err = parseSinceFlag(*sinceRaw, 0)
		if err != nil {
			return err
		}
	}

	if cfg.WhopAPIKey == "" {
		return fmt.Errorf("WHOP_API_KEY is required for backfill (set in environment or .env)")
	}
	cfg.EnableChaosLab = false
	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, false)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	if _, ok := stack.client.(*whopclient.HTTPClient); !ok {
		return fmt.Errorf("backfill requires live HTTP WhopClient")
	}
	sum, err := stack.reconciler.Backfill(ctx, since)
	if err != nil {
		return err
	}
	return printJSON(sum)
}

func parseSinceFlag(raw string, defaultLookback time.Duration) (time.Time, error) {
	if raw == "" {
		if defaultLookback == 0 {
			return time.Time{}, nil
		}
		return time.Now().UTC().Add(-defaultLookback), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q (expected RFC3339 or YYYY-MM-DD)", raw)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
