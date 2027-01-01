package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

// Body and evidence are immutable, bounded snapshots. The head serializes
// edits and grant changes. A report pins one immutable revision.
var documents = []ddl.TableBuilder{
	ddl.Table("documents").
		Column("id", textID).
		Column("archived", ddl.Boolean().NotNull().SQLiteInteger().Default(false)).
		Column("schedule_version", emptyText191).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("scope_key", emptyText191).
		Column("access_version", emptyText191).
		Column("revision", ddl.Bigint().NotNull()).
		Column("created_at", timestampNow).
		Column("updated_at", timestampNow).
		Index("idx_document_owner", "account_id", "owner_id", "scope_key", "updated_at"),
	ddl.Table("document_revisions").
		Column("id", textID).
		Column("document_id", emptyText191).
		Column("revision", ddl.Bigint().NotNull()).
		Column("author_id", emptyText191).
		Column("dependencies", emptyLongText).
		Column("thread_id", emptyText191).
		Column("run_id", emptyText191).
		Column("body", emptyLongText).
		Column("evidence", emptyLongText).
		Column("created_at", timestampNow).
		Index("idx_doc_revision", "document_id", "revision"),
	ddl.Table("document_shares").
		Column("id", textID).
		Column("document_id", emptyText191).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("member_id", emptyText191).
		Column("grant_id", emptyText191).
		Column("access_mode", emptyText191).
		Column("section_access", emptyLongText).
		Column("config_version", emptyText191).
		Column("revision", ddl.Bigint().NotNull()).
		Column("capture_id", emptyText191).
		Column("created_at", timestampNow).
		Index("idx_doc_member", "account_id", "member_id", "created_at").
		Index("idx_doc_audience", "document_id", "owner_id"),
	// Uploaded bytes stay out of the revision, directory and agent projections.
	ddl.Table("document_files").
		Column("id", textID).
		Column("account_id", emptyText191).
		Column("owner_id", emptyText191).
		Column("document_id", emptyText191).
		Column("payload", emptyLongText).
		Column("created_at", timestampNow).
		Index("idx_document_files", "document_id"),
	ddl.Table("document_captures").
		Column("id", textID).
		Column("document_id", emptyText191).
		Column("revision", ddl.Bigint().NotNull()).
		Column("snapshot", emptyLongText).
		Column("created_at", timestampNow).
		Index("idx_doc_capture", "document_id", "created_at"),
}
