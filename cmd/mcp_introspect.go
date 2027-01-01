package main

import "github.com/spf13/cobra"

// mcpSchemaCmd exposes account-scoped catalog lookups.
func mcpSchemaCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "schema",
		Short: "List tables and look up their catalog details",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	c.AddCommand(mcpSchemaTablesCmd())
	c.AddCommand(mcpSchemaDescribeCmd())
	return c
}

var mcpSchemaDatabase string

func mcpSchemaTablesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "tables",
		Short: "List all database tables",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			emitSchemaTables(cmd, mcpSchemaDatabase)
		},
	}
	c.Flags().StringVar(&mcpSchemaDatabase, "database", "", "Filter by database name (optional)")
	return c
}

var mcpSchemaDescribeDatabase string

func mcpSchemaDescribeCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "describe <table>",
		Short: "Show a table's columns, relationships, and aggregations",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			runToolCmdWithFallback(cmd, "describe_table", map[string]any{
				"table":    args[0],
				"database": mcpSchemaDescribeDatabase,
			}, "query_catalog", map[string]any{
				"search": args[0],
				"where":  map[string]any{"kind": map[string]any{"in": []any{"table", "column"}}},
				"limit":  200,
			})
		},
	}
	c.Flags().StringVar(&mcpSchemaDescribeDatabase, "database", "", "Database name when the table is ambiguous across DBs")
	return c
}
