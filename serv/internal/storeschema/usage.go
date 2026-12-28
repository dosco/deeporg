package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var usage = []ddl.TableBuilder{
	ddl.Table("agent_usage").
		Column("id", textID).
		Column("owner_id", emptyText191).
		Column("account_id", emptyText191).
		Column("delegated_by", emptyText191).
		Column("run_as_id", emptyText191).
		Column("kind", emptyText191).
		Column("ref", emptyText191).
		Column("tokens_in", ddl.Bigint().NotNull().Default(0)).
		Column("tokens_out", ddl.Bigint().NotNull().Default(0)).
		Column("llm_calls", ddl.Bigint().NotNull().Default(0)).
		Column("created_at", emptyText191).
		Index("idx_graphjin_agent_usage_owner", "owner_id", "created_at").
		Index("idx_graphjin_agent_usage_delegated", "delegated_by", "created_at").
		Index("idx_graphjin_agent_usage_ref", "ref", "created_at"),
}
