package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var config = []ddl.TableBuilder{
	ddl.Table("compiler_permission_rules").
		Column("source_name", ddl.Varchar(191).NotNull()).
		Column("role_position", ddl.Integer().NotNull()).
		Column("table_position", ddl.Integer().NotNull()).
		Column("digest", ddl.Varchar(128).NotNull()).
		Column("sealed_rule", ddl.Text().NotNull()).
		PrimaryKey("source_name", "role_position", "table_position"),

	ddl.Table("installation_sources").
		Column("source_name", ddl.Varchar(191).PrimaryKey()).
		Column("position", ddl.Integer().NotNull()).
		Column("digest", ddl.Varchar(128).NotNull()).
		Column("sealed_source", ddl.Text().NotNull()),

	ddl.Table("installation_config_revisions").
		Column("revision", ddl.Bigint().PrimaryKey()).
		Column("previous_revision", ddl.Bigint()).
		Column("restored_from", ddl.Bigint()).
		Column("operation", ddl.Varchar(16).NotNull()).
		Column("actor", emptyText).
		Column("changed_at", ddl.Bigint().NotNull()).
		Column("sealed_snapshot", ddl.Text().NotNull().MySQLLongText()),
}
