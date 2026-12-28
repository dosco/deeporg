package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var auth = []ddl.TableBuilder{
	ddl.Table("auth_sessions").
		Column("kind", ddl.Text().NotNull().MySQLVarchar(32)).
		Column("id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("lookup_key", emptyText191).
		Column("state_key", emptyText191).
		Column("data", ddl.Text().NotNull().MySQLLongText()).
		Column("version", ddl.Bigint().NotNull().Default(0)).
		Column("expires_at", ddl.Bigint().NotNull().Default(0)).
		Column("created_at", ddl.Bigint().NotNull().Default(0)).
		Column("updated_at", ddl.Bigint().NotNull().Default(0)).
		PrimaryKey("kind", "id").
		Index("idx_graphjin_auth_sessions_lookup", "kind", "lookup_key").
		Index("idx_graphjin_auth_sessions_state", "kind", "state_key").
		Index("idx_graphjin_auth_sessions_expires", "expires_at"),
}
