package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/lathuthavarajah/whop/internal/api"
	"github.com/lathuthavarajah/whop/internal/chaos"
)

var version = "dev"

func runExport(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	format := fs.String("format", "csv", "output format (csv or json)")
	limit := fs.Int("limit", 500, "maximum journal entries to export")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	entries, err := stack.ledger.ListEntries(ctx, "", *limit)
	if err != nil {
		return err
	}
	switch *format {
	case "json":
		return printJSON(entries)
	case "csv":
		return api.WriteLedgerCSV(os.Stdout, entries)
	default:
		return fmt.Errorf("unsupported export format %q (use csv or json)", *format)
	}
}

func runChaos(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("chaos", flag.ContinueOnError)
	scenario := fs.String("scenario", "dropped_refund", "scenario: duplicate_storm|dropped_refund|out_of_order|late_after_reconcile|dispute_after_payout")
	reset := fs.Bool("reset", false, "truncate sandbox tables before running")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	if *reset {
		if err := stack.chaos.Reset(ctx); err != nil {
			return err
		}
	}
	rep, err := stack.chaos.RunScenario(ctx, *scenario)
	if err != nil {
		return err
	}
	return printJSON(rep)
}

func runBench(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	payments := fs.Int("payments", 200, "number of unique payments")
	dups := fs.Int("duplicates", 5, "delivery multiplier per payment")
	concurrency := fs.Int("concurrency", 16, "concurrent HTTP workers")
	reset := fs.Bool("reset", true, "reset database tables before benchmarking")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx := context.Background()
	stack, err := buildStack(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	if *reset {
		if err := stack.chaos.Reset(ctx); err != nil {
			return err
		}
	}
	res, err := chaos.RunBenchmark(ctx, stack.verifier, stack.receiver, stack.applier, stack.ledger, chaos.BenchConfig{
		UniquePayments:  *payments,
		DuplicateFactor: *dups,
		Concurrency:     *concurrency,
	})
	if err != nil {
		return err
	}
	return printJSON(res)
}

func runVersion() error {
	v := version
	if v == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
	}
	fmt.Printf("whop-ledger %s\n", v)
	return nil
}
