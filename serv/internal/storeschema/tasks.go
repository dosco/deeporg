package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var tasks = []ddl.TableBuilder{
	ddl.Table("tasks").
		Column("id", textID).
		Column("goal", ddl.Text().NotNull().MySQLLongText()).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("open")).
		Column("outcome", emptyLongText).
		Column("snapshot_json", ddl.JSONB()).
		Column("verify_json", ddl.JSONB()).
		Column("verify_status", emptyText191).
		Column("verify_after", ddl.Timestamptz()).
		Column("verify_attempts", ddl.Bigint().NotNull().Default(0)).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("owner_role", ddl.Text().NotNull().MySQLVarchar(64).Default("user")).
		Column("last_entry_at", ddl.Timestamptz()).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Column("closed_at", ddl.Timestamptz()).
		Index("idx_graphjin_tasks_owner", "owner_id").
		Index("idx_graphjin_tasks_status_updated", "status", "updated_at").
		Index("idx_graphjin_tasks_verify_due", "verify_status", "verify_after"),

	ddl.Table("task_entries").
		Column("id", textID).
		Column("task_id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("origin", ddl.Text().NotNull().MySQLVarchar(32).Default("caller")).
		Column("body", emptyLongText).
		Column("detail_json", ddl.JSONB()).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("")).
		Column("trace_id", emptyText191).
		Column("watch_id", emptyText191).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Index("idx_graphjin_task_entries_task_created", "task_id", "created_at").
		Index("idx_graphjin_task_entries_owner", "owner_id").
		Index("idx_graphjin_task_entries_trace", "task_id", "trace_id"),
}
