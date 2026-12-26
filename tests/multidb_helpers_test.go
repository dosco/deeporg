package tests_test

import (
	"github.com/dosco/graphjin/core/v4"
)

// requireMultiDB returns true if running in multi-DB mode (for Example_ skip logic)
func requireMultiDB() bool {
	return multiDBMode
}

// newMultiDBConfig creates a Config for multi-database tests
func newMultiDBConfig(conf *core.Config) *core.Config {
	if !multiDBMode {
		return newConfig(conf)
	}

	conf.DBSchemaPollDuration = -1
	conf.Sources = nil
	for _, name := range []string{"postgres", "sqlite", "mongodb"} {
		conf.Sources = append(conf.Sources, core.SourceConfig{Name: name, Kind: "database", Type: name, Default: name == "postgres", Access: core.SourceAccessConfig{Read: core.AccessModePublic}})
	}
	return conf
}

// multiDBTables returns table-to-database mappings for multi-DB tests
func multiDBTables() []core.Table {
	return []core.Table{
		// PostgreSQL tables (schema: public)
		{Name: "users", Schema: "public", Source: "postgres"},
		{Name: "categories", Schema: "public", Source: "postgres"},
		{Name: "products", Schema: "public", Source: "postgres"},

		// SQLite tables (schema: main)
		{Name: "audit_logs", Schema: "main", Source: "sqlite"},
		{Name: "local_cache", Schema: "main", Source: "sqlite"},

		// MongoDB collections (no schema)
		{
			Name:   "events",
			Source: "mongodb",
			Columns: []core.Column{
				{Name: "user_id", ForeignKey: "users.id"},
			},
		},
	}
}

// newMultiDBGraphJin creates a GraphJin instance configured for multi-database
func newMultiDBGraphJin(conf *core.Config) (*core.GraphJin, error) {
	if !multiDBMode {
		return core.NewGraphJin(newConfig(conf), db)
	}

	mdbConf := newMultiDBConfig(conf)

	// Use the OptionSetDatabases to provide all connections
	return core.NewGraphJin(mdbConf, multiDBs["postgres"],
		core.OptionSetDatabases(multiDBs))
}
