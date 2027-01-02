package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var approvals = []ddl.TableBuilder{
	ddl.Table("approvals").
		Column("id", textID).
		Column("thread_id", emptyText191).
		Column("run_id", emptyText191).
		Column("query", ddl.Text().NotNull().MySQLLongText()).
		Column("variables_json", emptyLongText).
		Column("namespace", emptyText191).
		Column("actions", emptyText).
		Column("summary_json", emptyLongText).
		Column("preview_json", emptyLongText).
		Column("hash", ddl.Text().NotNull().MySQLVarchar(64)).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("pending")).
		Column("result_json", emptyLongText).
		Column("error", emptyText).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("owner_role", emptyText191).
		Column("created_at", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("expires_at", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("continuation_pending", ddl.Integer().NotNull().Default(0)).
		Column("decided_at", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("origin", emptyText191).
		Column("origin_bot_id", emptyText191).
		Column("origin_blueprint", emptyText191).
		Column("origin_revision", emptyText191).
		Column("wait_from_us", ddl.Bigint().NotNull().Default(0)).
		Column("wait_until_us", ddl.Bigint().NotNull().Default(0)).
		Column("wait_end", ddl.Text().NotNull().MySQLVarchar(32).Default("")).
		Column("watch_id", emptyText191).
		Column("event_id", emptyText191).
		Column("profile", emptyText191).
		Column("decided_by", emptyText191).
		Column("delegated_by", emptyText191).
		Column("run_as_id", emptyText191).
		Column("run_as_role", emptyText191).
		Column("expect_json", emptyText191).
		Column("outcome_status", emptyText191).
		Column("outcome_value", emptyText191).
		Column("outcome_due_at", emptyText191).
		Column("outcome_checked_at", emptyText191).
		Index("idx_graphjin_approvals_continuation", "continuation_pending").
		Index("idx_graphjin_approvals_wait", "account_id", "owner_id", "namespace", "wait_until_us").
		Index("idx_graphjin_approvals_owner", "owner_id", "status"),
}
