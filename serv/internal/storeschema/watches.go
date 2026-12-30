package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var watches = []ddl.TableBuilder{
	ddl.Table("watches").
		Column("id", textID).
		Column("name", ddl.Text().NotNull().MySQLVarchar(255)).
		Column("task_id", emptyText191).
		Column("description", emptyLongText).
		Column("query", emptyLongText).
		Column("saved_query_name", ddl.Text().NotNull().MySQLVarchar(255).Default("")).
		Column("variables_json", ddl.JSONB()).
		Column("condition_js", emptyLongText).
		Column("delivery_json", ddl.JSONB()).
		Column("enrich_json", ddl.JSONB()).
		Column("absence_json", ddl.JSONB()).
		Column("schedule_cron", ddl.Text().NotNull().MySQLVarchar(255).Default("")).
		Column("schedule_tz", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("next_fire_at", ddl.Timestamptz()).
		Column("metric_json", ddl.JSONB()).
		Column("metric_state_json", ddl.JSONB()).
		Column("evidence_json", ddl.JSONB()).
		Column("lifecycle", ddl.Text().NotNull().MySQLVarchar(32).Default("durable")).
		Column("lease_expires_at", ddl.Timestamptz()).
		Column("lease_owner_id", emptyText191).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("active")).
		Column("approval", ddl.Text().NotNull().MySQLVarchar(32).Default("approved")).
		Column("enabled", ddl.Boolean().NotNull().SQLiteInteger().Default(true)).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("owner_role", ddl.Text().NotNull().MySQLVarchar(64).Default("user")).
		Column("last_data_hash", ddl.Text().NotNull().MySQLVarchar(128).Default("")).
		Column("last_cursor_json", ddl.JSONB()).
		Column("last_fired_at", ddl.Timestamptz()).
		Column("last_error", emptyLongText).
		Column("failure_count", ddl.Bigint().NotNull().Default(0)).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Column("edit_revision", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Index("idx_graphjin_watches_owner", "owner_id").
		Index("idx_graphjin_watches_enabled", "enabled", "status"),

	ddl.Table("watch_events").
		Column("id", textID).
		Column("watch_id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("data_hash", ddl.Text().NotNull().MySQLVarchar(128).Default("")).
		Column("data_json", ddl.JSONB()).
		Column("data_truncated", ddl.Boolean().NotNull().SQLiteInteger().Default(false)).
		Column("evidence_json", ddl.JSONB()).
		Column("delivery_status", ddl.Text().NotNull().MySQLVarchar(32).Default("pending")).
		Column("delivery_attempts", ddl.Bigint().NotNull().Default(0)).
		Column("delivery_json", ddl.JSONB()).
		Column("receipt_json", ddl.JSONB()).
		Column("enrichment_json", ddl.JSONB()).
		Column("seen", ddl.Boolean().NotNull().SQLiteInteger().Default(false)).
		Column("seen_at", ddl.Timestamptz()).
		Column("snoozed_until", ddl.Timestamptz()).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Index("idx_graphjin_watch_events_dedup", "watch_id", "data_hash").
		Index("idx_graphjin_watch_events_owner_seen", "owner_id", "seen", "created_at").
		Index("idx_graphjin_watch_events_delivery", "delivery_status", "created_at"),
}
