package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var threads = []ddl.TableBuilder{
	ddl.Table("threads").
		Column("id", textID).
		Column("title", ddl.Text().NotNull().MySQLVarchar(255).Default("")).
		Column("profile", emptyText191).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("open")).
		Column("channel", ddl.Text().NotNull().MySQLVarchar(32).Default("web")).
		Column("channel_ref", emptyText191).
		Column("active_run_id", emptyText191).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("owner_role", ddl.Text().NotNull().MySQLVarchar(64).Default("user")).
		Column("last_message_at", ddl.Timestamptz()).
		Column("last_seen_at", ddl.Timestamptz()).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Index("idx_graphjin_threads_owner", "owner_id", "status").
		Index("idx_graphjin_threads_channel", "channel", "channel_ref"),

	ddl.Table("messages").
		Column("id", textID).
		Column("thread_id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("label_scope", ddl.Varchar(64).NotNull().Default("")).
		Column("seq", ddl.Bigint().NotNull()).
		Column("speaker_id", emptyText191).
		Column("role", ddl.Text().NotNull().MySQLVarchar(32)).
		Column("content", emptyLongText).
		Column("status", ddl.Text().NotNull().MySQLVarchar(64).Default("")).
		Column("run_id", emptyText191).
		Column("catalog_ids", emptyLongText).
		Column("response_json", emptyLongText).
		// Private what-if inputs. Never part of thread history, model context or sharing.
		Column("plan_checks", ddl.Text().MySQLLongText()).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("created_at", timestampNow).
		Index("idx_graphjin_messages_thread_seq", "thread_id", "seq"),

	ddl.Table("runs").
		Column("id", textID).
		Column("thread_id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("label_scope", ddl.Varchar(64).NotNull().Default("")).
		Column("status", ddl.Text().NotNull().MySQLVarchar(32).Default("running")).
		Column("lease_until_ms", ddl.Bigint().NotNull().Default(0)).
		Column("replica", emptyText191).
		Column("tokens_in", ddl.Bigint().NotNull().Default(0)).
		Column("tokens_out", ddl.Bigint().NotNull().Default(0)).
		Column("llm_calls", ddl.Bigint().NotNull().Default(0)).
		Column("used_skills", ddl.Text()).
		Column("used_memories", ddl.Text()).
		Column("unverified_figures", ddl.Text()).
		Column("execution_audit", ddl.Text()).
		Column("error", emptyLongText).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Column("finished_at", ddl.Timestamptz()).
		Column("delegated_by", ddl.Text()).
		Column("run_as_id", ddl.Text()).
		Index("idx_graphjin_runs_thread", "thread_id").
		Index("idx_graphjin_runs_status_lease", "status", "lease_until_ms"),

	ddl.Table("run_events").
		Column("id", textID).
		Column("run_id", ddl.Text().NotNull().MySQLVarchar(191)).
		Column("seq", ddl.Bigint().NotNull()).
		Column("kind", ddl.Text().NotNull().MySQLVarchar(32)).
		Column("payload", emptyLongText).
		Column("created_at", timestampNow).
		Index("idx_graphjin_run_events_run_seq", "run_id", "seq"),

	// A row becomes eligible only in the transaction that settles its run.
	ddl.Table("chat_receipt_cleanup").
		Column("id", ddl.Varchar(64).PrimaryKey()).
		Column("run_id", ddl.Varchar(191).NotNull()).
		Column("namespace_key", ddl.Varchar(64).NotNull()).
		Column("source_name", ddl.Varchar(191).NotNull()).
		Column("source_kind", ddl.Varchar(32).NotNull()).
		Column("proof", ddl.Varchar(64).NotNull()).
		Column("ready", ddl.Integer().NotNull().Default(0)).
		Column("retry_at", ddl.Bigint().NotNull().Default(0)).
		Index("idx_chat_receipt_run", "run_id").
		Index("idx_chat_receipt_due", "namespace_key", "ready", "retry_at"),
	// Live conversations have several writers. The head serializes posts
	// and audience changes independently of the private thread run lease.
	ddl.Table("conversations").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("scope_key", emptyText191).
		Column("title", emptyText191).
		Column("access_version", emptyText191).
		Column("bot_roster", ddl.Text()).
		Column("head", ddl.Bigint().NotNull()).
		Column("revision", ddl.Bigint().NotNull().Default(0)).
		Column("updated_at", timestampNow),
	ddl.Table("conversation_members").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("conversation_id", emptyText191).
		Column("member_id", emptyText191).
		Column("generation", emptyText191).
		Column("joined_seq", ddl.Bigint().NotNull()).
		Column("seen_seq", ddl.Bigint().NotNull()).
		Index("idx_conversation_member", "account_id", "member_id").
		Index("idx_conversation_audience", "conversation_id"),
	ddl.Table("conversation_posts").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("conversation_id", emptyText191).
		Column("seq", ddl.Bigint().NotNull()).
		Column("author_id", emptyText191).
		Column("bot_id", emptyText191).
		Column("client_id", emptyText191).
		Column("send_digest", emptyText191).
		Column("reply_to", emptyText191).
		Column("request_id", emptyText191).
		Column("mentions", emptyLongText).
		Column("content", emptyLongText).
		Column("evidence", emptyLongText).
		Column("created_at", timestampNow).
		UniqueIndex("idx_conversation_post", "conversation_id", "seq"),

	ddl.Table("conversation_requests").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("scope_key", emptyText191).
		Column("owner_id", emptyText191).
		Column("conversation_id", emptyText191).
		Column("message_id", emptyText191).
		Column("bot_id", emptyText191).
		Column("audience", emptyText191).
		Column("generation", emptyText191).
		Column("input", emptyLongText).
		Column("state", emptyText191).
		Column("version", ddl.Bigint().NotNull().Default(1)).
		Column("changed_at", ddl.Bigint().NotNull().Default(0)).
		Column("due_at", ddl.Bigint().NotNull().Default(0)).
		Column("deadline", ddl.Bigint().NotNull().Default(0)).
		Column("attempts", ddl.Integer().NotNull().Default(0)).
		Index("idx_conversation_requests_message", "conversation_id", "message_id").
		Index("idx_conversation_requests_change", "conversation_id", "changed_at").
		Index("idx_conversation_requests_due", "state", "due_at"),

	// Requester-owned. Never assign private text a shared post sequence,
	// expose it in request state or join it into a room read.
	ddl.Table("conversation_private_replies").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("scope_key", emptyText191).
		Column("owner_id", emptyText191).
		Column("conversation_id", emptyText191).
		Column("generation", emptyText191).
		Column("bot_id", emptyText191).
		Column("revision", ddl.Bigint().NotNull().Default(1)).
		Column("history", emptyLongText).
		Column("content", emptyLongText).
		Column("evidence", emptyLongText).
		Column("created_at", timestampNow),
}
