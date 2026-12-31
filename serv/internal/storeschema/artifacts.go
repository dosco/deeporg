package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var artifacts = []ddl.TableBuilder{
	ddl.Table("query_dependencies").
		Column("id", textID).
		Column("kind", ddl.Varchar(32).NotNull()).
		Column("work_id", emptyText191).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("owner_role", ddl.Varchar(64).NotNull()).
		Column("definition", ddl.Varchar(128).NotNull()).
		Column("scope_revision", emptyText191).
		Column("catalog_revision", emptyText191).
		Column("plan_json", emptyLongText).
		Column("last_probe_at", ddl.Varchar(64).NotNull().Default("")).
		Column("last_probe_crossed", ddl.Boolean().NotNull().SQLiteInteger().Default(false)).
		Index("idx_query_dependencies_account", "account_id", "id"),

	// Append-only scopes. The composite key makes each edit a compare-and-swap.
	ddl.Table("operating_context").
		Column("scope", ddl.Varchar(80).NotNull()).
		Column("revision", ddl.Bigint().NotNull()).
		Column("document", ddl.Text().NotNull().MySQLLongText()).
		Column("actor", ddl.Varchar(191).NotNull()).
		Column("created_at", timestampNow).
		PrimaryKey("scope", "revision"),

	ddl.Table("artifacts").
		Column("label_scope", ddl.Varchar(64).NotNull().Default("")).
		Column("id", textID).
		Column("name", ddl.Text().NotNull().MySQLVarchar(255)).
		Column("kind", ddl.Text().NotNull().MySQLVarchar(64)).
		Column("path", ddl.Text().NotNull().MySQLVarchar(1024).Default("")).
		Column("source", ddl.Text().NotNull().MySQLVarchar(64).Default("database")).
		Column("visibility", ddl.Text().NotNull().MySQLVarchar(32).Default("user")).
		Column("read_only", ddl.Boolean().NotNull().Default(false)).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("content", emptyLongText).
		Column("content_json", ddl.JSONB()).
		Column("metadata_json", ddl.JSONB()).
		Column("content_hash", ddl.Text().NotNull().MySQLVarchar(128).Default("")).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("approved")).
		Column("target_ref", ddl.Text().NotNull().MySQLVarchar(1024).Default("")).
		Column("tier", ddl.Text().NotNull().MySQLVarchar(32).Default("")).
		Column("catalog_revision", emptyText191).
		Column("task_id", emptyText191).
		Column("approved_by", emptyText191).
		Column("approved_at", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("revision", ddl.Bigint().NotNull().Default(1)).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		IndexWithMySQLPrefix("idx_graphjin_artifacts_annotation_target", "target_ref", "kind", "target_ref", "tier").
		Index("idx_graphjin_artifacts_annotation_owner", "owner_id", "kind", "tier"),

	ddl.Table("revisions").
		Column("domain", ddl.Text().PrimaryKey().MySQLVarchar(64)).
		Column("revision", ddl.Bigint().NotNull().Default(0)).
		Column("updated_at", timestampNow),

	ddl.Table("metric_contributions").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("team_scope", ddl.Varchar(64).NotNull()).
		Column("book_id", ddl.Varchar(64).NotNull()).
		Column("term", ddl.Varchar(64).NotNull()).
		Column("initials", ddl.Varchar(64).NotNull()).
		Column("calculation", ddl.Text().NotNull()).
		Index("idx_metric_term", "team_scope", "term").
		Index("idx_metric_initials", "team_scope", "initials").
		Index("idx_metric_book", "book_id"),

	ddl.Table("human_reviews").
		Column("id", ddl.Varchar(80).PrimaryKey()).
		Column("thread_id", ddl.Varchar(128).NotNull()).
		Column("audience", ddl.Varchar(64).NotNull()).
		Column("requester", ddl.Varchar(64).NotNull()).
		Column("state", ddl.Varchar(32).NotNull()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("document", ddl.Text().NotNull()).
		Index("idx_review_owner", "requester").
		Index("idx_review_team", "audience", "state").
		Index("idx_review_thread", "thread_id").
		Index("idx_review_state", "state"),

	ddl.Table("work_metrics").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("owner_scope", ddl.Varchar(64).NotNull()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("document", ddl.Text().NotNull()).
		Index("idx_work_metric_owner", "owner_scope"),

	ddl.Table("metric_publications").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("team_scope", ddl.Varchar(64).NotNull()).
		Column("term", ddl.Varchar(64).NotNull()).
		Column("initials", ddl.Varchar(64).NotNull()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("document", ddl.Text().NotNull()).
		Index("idx_publication_term", "team_scope", "term").
		Index("idx_publication_initials", "team_scope", "initials"),

	ddl.Table("lead_extensions").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("scope", ddl.Varchar(80).NotNull()).
		Column("definition", ddl.Text().NotNull()).
		Column("name_key", ddl.Varchar(64).NotNull().Unique()).
		Column("author", emptyText191).
		Column("approved_by", emptyText191).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("status", ddl.Varchar(32).NotNull()).
		Column("review_account", emptyText191).
		Index("idx_lead_extension_review", "review_account", "status").
		Index("idx_lead_extension_scope", "scope"),

	ddl.Table("capability_rules").
		Column("scope", ddl.Varchar(80).NotNull()).
		Column("capability_id", ddl.Varchar(64).NotNull()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("settings", ddl.Text().NotNull()).
		PrimaryKey("scope", "capability_id").
		Index("idx_capability_rule", "capability_id"),

	ddl.Table("capability_activity").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("account_id", emptyText191).
		Column("actor", emptyText191).
		Column("capability_id", ddl.Varchar(64).NotNull()).
		Column("scope", ddl.Varchar(24).NotNull()).
		Column("connection", ddl.Varchar(64).NotNull()).
		Column("event", ddl.Text().NotNull()).
		Index("idx_capability_account", "account_id", "id").
		Index("idx_capability_actor", "actor", "id").
		Index("idx_capability_setup", "scope", "id").
		Index("idx_capability_health", "connection", "id"),

	ddl.Table("mcp_connector_grants").
		Column("connector_id", ddl.Varchar(64).NotNull()).
		Column("owner", ddl.Varchar(64).NotNull()).
		Column("revision", ddl.Varchar(64).NotNull()).
		Column("sealed", ddl.Text().NotNull().MySQLLongText()).
		Column("account_id", emptyText191).
		Column("member_id", emptyText191).
		PrimaryKey("connector_id", "owner"),

	ddl.Table("bot_memories").
		Column("label_scope", ddl.Varchar(64).NotNull().Default("")).
		Column("account_id", ddl.Varchar(191).NotNull()).
		Column("owner_id", ddl.Varchar(191).NotNull()).
		Column("bot_id", ddl.Varchar(128).NotNull()).
		Column("id", ddl.Varchar(64).NotNull()).
		Column("content", ddl.Text().NotNull()).
		Column("updated_at", ddl.Varchar(40).NotNull()).
		PrimaryKey("account_id", "owner_id", "bot_id", "id"),

	ddl.Table("personal_metrics").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("document", ddl.Text().NotNull()),

	ddl.Table("workflow_receipts").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("fingerprint", ddl.Varchar(64).NotNull()).
		Column("state", ddl.Varchar(16).NotNull()).
		Column("started_at", ddl.Varchar(40).NotNull()).
		Column("finished_at", ddl.Varchar(40)).
		Column("result_hash", ddl.Varchar(64)),

	ddl.Table("review_rules").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("team_scope", ddl.Varchar(64).NotNull()).
		Column("version", ddl.Varchar(64).NotNull()).
		Column("document", ddl.Text().NotNull()),
}
