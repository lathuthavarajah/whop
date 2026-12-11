package main

import (
	"context"
	"flag"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lathuthavarajah/whop/internal/mcpserver"
)

func init() {
	mcpCommandHook = runMCP
}

func runMCP(args []string) error {
	cfg := loadConfig()
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	stack, err := buildStack(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer stack.closeFn()

	srv := mcpserver.New(stack.ledger, version)
	return srv.Run(ctx, &mcp.StdioTransport{})
}
