package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func mcpResourcesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "resources",
		Short: "List and read MCP resources",
		Long: `Inspect the resources the server currently exposes. When watches are enabled,
use resources read graphjin://watch-events/unseen for the caller's unseen events.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	c.AddCommand(mcpResourcesListCmd())
	c.AddCommand(mcpResourcesReadCmd())
	return c
}

func mcpResourcesListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List MCP resources exposed by the server",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			mcpClientRedirectLog()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			payload, err := callMCPMethod(ctx, cmd, "resources/list", nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %s\n", err)
				os.Exit(1)
			}
			if err := emitResult(payload); err != nil {
				fmt.Fprintf(os.Stderr, "error: %s\n", err)
				os.Exit(1)
			}
		},
	}
}

func mcpResourcesReadCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "read <uri>",
		Short: "Read an MCP resource by URI",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			mcpClientRedirectLog()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			payload, err := readMCPResource(ctx, cmd, args[0])
			if err != nil {
				fmt.Fprintf(os.Stderr, "error: %s\n", err)
				os.Exit(1)
			}
			if err := emitResult(payload); err != nil {
				fmt.Fprintf(os.Stderr, "error: %s\n", err)
				os.Exit(1)
			}
		},
	}
}
