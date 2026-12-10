package main

import (
	"fmt"
	"os"
)

// mcpCommandHook is registered when the stdio MCP package is wired on Day 5.
var mcpCommandHook func(args []string) error

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "whop-ledger: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "serve":
		return runServe(rest)
	case "reconcile":
		return runReconcile(rest)
	case "replay":
		return runReplay(rest)
	case "backfill":
		return runBackfill(rest)
	case "export":
		return runExport(rest)
	case "chaos":
		return runChaos(rest)
	case "bench":
		return runBench(rest)
	case "mcp":
		if mcpCommandHook == nil {
			return fmt.Errorf("mcp server not built into this binary")
		}
		return mcpCommandHook(rest)
	case "version", "-v", "--version":
		return runVersion()
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func printUsage() {
	fmt.Print(`whop-ledger - double-entry ledger and webhook reconciler for Whop payments

usage:
  whop-ledger <command> [flags]

commands:
  serve       run webhook receiver, applier worker, reconciler, read api, and dashboard
  reconcile   run a single reconciliation pass against the whop api
  replay      reprocess persisted raw_events since a timestamp (--since)
  backfill    import historical payments, refunds, disputes, and payouts
  export      export balanced ledger postings (--format csv|json)
  chaos       run a signed fault scenario against the local stack
  bench       benchmark concurrent webhook intake and ledger commit latency
  mcp         serve read-only ledger inspection tools over stdio
  version     print build version
`)
}
