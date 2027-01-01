package main

import "github.com/spf13/cobra"

func mcpCmd() *cobra.Command {
	c := &cobra.Command{
		Use:    "mcp",
		Short:  "Legacy MCP client setup",
		Long:   "Use Connect in the DeepORG console to configure an HTTP MCP client. The add command remains available for existing scripts.",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	c.AddCommand(mcpAddCmd())
	return c
}
