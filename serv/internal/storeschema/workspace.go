package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var workspace = []ddl.TableBuilder{
	ddl.Table("workspace_users").
		Column("id", ddl.Bigint().PrimaryKey().Generated()).
		Column("credential_key", ddl.Varchar(64).NotNull().Unique()).
		Column("local_id", ddl.Varchar(191).NotNull()),

	ddl.Table("workspace_accounts").
		Column("id", ddl.Bigint().PrimaryKey().Generated()).
		Column("account_key", ddl.Varchar(64).NotNull().Unique()).
		Column("name", ddl.Varchar(120).NotNull()).
		Column("description", ddl.Text().NotNull()),

	ddl.Table("workspace_members").
		Column("id", ddl.Bigint().PrimaryKey().Generated()).
		Column("user_id", ddl.Bigint().NotNull()).
		Column("account_id", ddl.Bigint().NotNull()).
		Column("role", ddl.Varchar(16).NotNull()).
		Column("active", ddl.Integer()).
		ForeignKey([]string{"user_id"}, "workspace_users", []string{"id"}, "").
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		Unique("user_id", "account_id", "active").
		UniqueIndex("idx_workspace_members_account_id", "account_id", "id"),

	ddl.Table("workspace_access").
		Column("account_id", ddl.Bigint().PrimaryKey()).
		Column("version", ddl.Varchar(40).NotNull()).
		Column("restricted", ddl.Integer().NotNull()).
		Column("capped", ddl.Integer().NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, ""),

	ddl.Table("workspace_account_sources").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("source_name", ddl.Varchar(191).NotNull()).
		Column("can_write", ddl.Integer().NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		PrimaryKey("account_id", "source_name"),

	ddl.Table("workspace_label_roles").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("role_name", ddl.Varchar(191).NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		PrimaryKey("account_id", "role_name"),

	ddl.Table("workspace_labels").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("label_id", ddl.Varchar(48).NotNull()).
		Column("name", ddl.Varchar(120).NotNull()).
		Column("description", ddl.Text().NotNull()).
		Column("role_name", ddl.Varchar(191).NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		PrimaryKey("account_id", "label_id"),

	ddl.Table("workspace_default_labels").
		Column("account_id", ddl.Bigint().PrimaryKey()).
		Column("label_id", ddl.Varchar(48).NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		ForeignKey([]string{"account_id", "label_id"}, "workspace_labels", []string{"account_id", "label_id"}, "cascade"),

	ddl.Table("workspace_label_sources").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("label_id", ddl.Varchar(48).NotNull()).
		Column("source_name", ddl.Varchar(191).NotNull()).
		Column("can_write", ddl.Integer().NotNull()).
		PrimaryKey("account_id", "label_id", "source_name").
		ForeignKey([]string{"account_id", "label_id"}, "workspace_labels", []string{"account_id", "label_id"}, "cascade"),

	ddl.Table("workspace_label_assignments").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("membership_id", ddl.Bigint().NotNull()).
		Column("label_id", ddl.Varchar(48).NotNull()).
		PrimaryKey("account_id", "membership_id").
		ForeignKey([]string{"account_id", "membership_id"}, "workspace_members", []string{"account_id", "id"}, "").
		ForeignKey([]string{"account_id", "label_id"}, "workspace_labels", []string{"account_id", "label_id"}, "cascade"),

	ddl.Table("workspace_skill_audiences").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("label_id", ddl.Varchar(48).NotNull()).
		Column("skill_id", ddl.Varchar(191).NotNull()).
		Column("revision", ddl.Bigint().NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		PrimaryKey("account_id", "label_id", "skill_id").
		Index("idx_workspace_skill_audiences_skill", "skill_id"),

	ddl.Table("workspace_teams").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("team_id", ddl.Varchar(48).NotNull()).
		Column("name", ddl.Varchar(120).NotNull()).
		Column("description", ddl.Text().NotNull()).
		Column("archived", ddl.Integer().NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		PrimaryKey("account_id", "team_id"),

	ddl.Table("workspace_team_topics").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("team_id", ddl.Varchar(48).NotNull()).
		Column("position", ddl.Integer().NotNull()).
		Column("topic", ddl.Varchar(160).NotNull()).
		PrimaryKey("account_id", "team_id", "position").
		ForeignKey([]string{"account_id", "team_id"}, "workspace_teams", []string{"account_id", "team_id"}, ""),

	ddl.Table("workspace_team_grants").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("team_id", ddl.Varchar(48).NotNull()).
		Column("membership_id", ddl.Bigint().NotNull()).
		Column("can_review", ddl.Integer().NotNull()).
		Column("can_publish", ddl.Integer().NotNull()).
		PrimaryKey("account_id", "team_id", "membership_id").
		ForeignKey([]string{"account_id", "team_id"}, "workspace_teams", []string{"account_id", "team_id"}, "").
		ForeignKey([]string{"account_id", "membership_id"}, "workspace_members", []string{"account_id", "id"}, ""),

	// One independently revocable permission. The definition is immutable,
	// renewals advance the authority revision without resetting usage.
	ddl.Table("workspace_permissions").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("permission_id", ddl.Varchar(64).NotNull()).
		Column("kind", ddl.Varchar(24).NotNull()).
		Column("issuer_id", ddl.Bigint().NotNull()).
		Column("recipient_id", ddl.Bigint().NotNull()).
		Column("revision", ddl.Bigint().NotNull()).
		Column("data", ddl.Text().NotNull().MySQLLongText()).
		PrimaryKey("account_id", "permission_id").
		Index("idx_permission_recipient", "account_id", "recipient_id", "permission_id").
		Index("idx_permission_issuer", "account_id", "issuer_id", "permission_id").
		Index("idx_permission_kind", "account_id", "kind", "permission_id"),

	ddl.Table("workspace_permission_events").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("operation_id", ddl.Varchar(64).NotNull()).
		Column("permission_id", ddl.Varchar(64).NotNull()).
		Column("actor_id", ddl.Bigint().NotNull()).
		Column("action", ddl.Varchar(24).NotNull()).
		Column("occurred_at", ddl.Bigint().NotNull()).
		Column("fingerprint", ddl.Varchar(64).NotNull()).
		Column("data", ddl.Text().NotNull().MySQLLongText()).
		PrimaryKey("account_id", "operation_id").
		Index("idx_permission_event", "account_id", "permission_id", "action", "occurred_at"),

	ddl.Table("workspace_access_usage").
		Column("account_id", ddl.Bigint().NotNull()).
		Column("membership_id", ddl.Bigint().NotNull()).
		Column("source_name", ddl.Varchar(191).NotNull()).
		Column("scope_id", ddl.Varchar(64).NotNull()).
		Column("action", ddl.Varchar(24).NotNull()).
		Column("observed_day", ddl.Bigint().NotNull()).
		PrimaryKey("account_id", "membership_id", "scope_id", "source_name", "action", "observed_day").
		Index("idx_access_usage_age", "account_id", "observed_day"),

	ddl.Table("workspace_invites").
		Column("id", ddl.Varchar(32).PrimaryKey()).
		Column("account_id", ddl.Bigint().NotNull()).
		Column("email", ddl.Varchar(254).NotNull()).
		Column("token_hash", ddl.Varchar(64).NotNull().Unique()).
		Column("issuer_membership_id", ddl.Bigint().NotNull()).
		Column("expires_at", ddl.Bigint().NotNull()).
		Column("data", ddl.Text().NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		Unique("account_id", "email").
		Index("idx_workspace_invites_email", "email", "expires_at"),

	ddl.Table("workspace_access_events").
		Column("id", ddl.Bigint().PrimaryKey().Generated()).
		Column("account_id", ddl.Bigint().NotNull()).
		Column("version", ddl.Varchar(40).NotNull()).
		Column("user_id", ddl.Bigint()).
		Column("membership_id", ddl.Bigint()).
		Column("action", ddl.Varchar(48).NotNull()).
		Column("comment", ddl.Text().NotNull()).
		Column("change_count", ddl.Integer().NotNull()).
		Column("created_at", ddl.Varchar(40).NotNull()).
		ForeignKey([]string{"account_id"}, "workspace_accounts", []string{"id"}, "").
		Index("idx_workspace_events_account", "account_id", "id"),

	ddl.Table("workspace_access_event_changes").
		Column("event_id", ddl.Bigint().NotNull()).
		Column("position", ddl.Integer().NotNull()).
		Column("resource", ddl.Varchar(48).NotNull()).
		Column("resource_key", ddl.Varchar(384).NotNull()).
		Column("before_value", ddl.Text().NotNull()).
		Column("after_value", ddl.Text().NotNull()).
		ForeignKey([]string{"event_id"}, "workspace_access_events", []string{"id"}, "").
		PrimaryKey("event_id", "position"),
}
