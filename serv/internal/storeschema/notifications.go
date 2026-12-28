package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var notifications = []ddl.TableBuilder{
	ddl.Table("notifications").
		Column("id", textID).
		Column("owner_id", emptyText191).
		Column("account_id", emptyText191).
		Column("delegated_by", emptyText191).
		Column("kind", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("severity", ddl.Text().NotNull().MySQLVarchar(16).Default("info")).
		Column("title", ddl.Text().NotNull().MySQLVarchar(255).Default("")).
		Column("body", emptyText).
		Column("ref_kind", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("ref_id", emptyText191).
		Column("link", ddl.Text().NotNull().MySQLVarchar(512).Default("")).
		Column("dedupe_key", ddl.Text().NotNull().MySQLVarchar(512).Default("")).
		Column("seen", ddl.Boolean().NotNull().SQLiteInteger().Default(false)).
		Column("seen_at", ddl.Text().MySQLVarchar(64)).
		Column("created_at", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Index("idx_graphjin_notifications_owner", "owner_id", "seen", "created_at"),
}
