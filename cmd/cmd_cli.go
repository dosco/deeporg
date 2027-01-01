package main

import (
	"github.com/dosco/graphjin/serv/v4"
	"github.com/spf13/cobra"
)

func cliCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "cli",
		Short: "Run scripts against a signed-in DeepORG account",
		Long: `Sign in with deeporg cli setup <server-url>. The CLI uses the saved
server and account token. Data commands use the account API.
ask_graphjin_agent uses the server's HTTP MCP endpoint.

Examples:
  deeporg cli setup http://localhost:8080
  deeporg cli setup show
  deeporg cli query run weekly_orders
  deeporg cli schema tables
  deeporg cli artifacts export ./artifacts`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}

	// Shared client flags: --header, --timeout, --format. There is intentionally
	// no --server / --token — those live in client.json (see cli setup).
	addMCPClientFlags(c)

	c.AddCommand(setupCmd())
	c.AddCommand(mcpQueryCmd())
	c.AddCommand(mcpArtifactsCmd())
	c.AddCommand(mcpSchemaCmd())

	// Preserve the script-facing command names for the lead and account API.
	for _, cmd := range mcpParityToolCmds() {
		c.AddCommand(cmd)
	}
	for _, name := range serv.CLIDataCommands() {
		c.AddCommand(mcpExactToolCmd(name))
	}
	c.AddCommand(mcpResourcesCmd())

	return c
}
