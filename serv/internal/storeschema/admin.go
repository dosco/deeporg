package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var admin = []ddl.TableBuilder{
	ddl.Table("params").
		Column("key", ddl.Text().NotNull().Unique().MySQLVarchar(191)).
		Column("value", emptyText),

	ddl.Table("configs").
		Column("id", ddl.Bigint().PrimaryKey().Generated()).
		Column("previous_id", ddl.Bigint().NotNull().Default(-1)).
		Column("name", ddl.Text().NotNull().Unique().MySQLVarchar(191)).
		Column("hash", ddl.Text().NotNull().Unique().MySQLVarchar(191)).
		Column("active", ddl.Boolean().NotNull().Default(false)).
		Column("bundle", ddl.Text().NotNull().MySQLLongText()).
		Index("config_active", "active"),
}
