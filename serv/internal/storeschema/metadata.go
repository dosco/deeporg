package storeschema

import "github.com/dosco/graphjin/core/v4/ddl"

var catalogCards = ddl.Table("gj_catalog_cards").
	Column("id", ddl.Text().PrimaryKey()).
	Column("kind", ddl.Text().NotNull()).
	Column("title", ddl.Text().NotNull()).
	Column("summary", emptyText).
	Column("database_name", emptyText).
	Column("schema_name", emptyText).
	Column("table_name", emptyText).
	Column("column_name", emptyText).
	Column("source", emptyText).
	Column("owner_source", emptyText).
	Column("owner_sources_json", emptyText).
	Column("risk_level", emptyText).
	Column("confidence", emptyText).
	Column("sensitive", ddl.Boolean().NotNull().Default(0)).
	Column("sensitivity", emptyText).
	Column("evidence_json", emptyText).
	Column("examples_json", emptyText).
	Column("suggested_next_json", emptyText).
	Column("detail_ref", emptyText).
	Column("created_at", emptyText).
	Column("updated_at", emptyText).
	Index("idx_gj_catalog_cards_kind", "kind").
	Index("idx_gj_catalog_cards_target", "database_name", "schema_name", "table_name", "column_name")

func CatalogCards() ddl.TableBuilder { return catalogCards }

var metadata = []ddl.TableBuilder{
	ddl.Table("gj_databases").
		Column("id", ddl.Text().PrimaryKey()).
		Column("name", ddl.Text().NotNull().Unique()).
		Column("type", ddl.Text().NotNull()).
		Column("is_default", ddl.Boolean().NotNull().Default(0)).
		Column("read_only", ddl.Boolean().NotNull().Default(0)),

	ddl.Table("gj_tables").
		Column("id", ddl.Text().PrimaryKey()).
		Column("database_name", ddl.Text().NotNull()).
		Column("schema_name", ddl.Text().NotNull()).
		Column("table_name", ddl.Text().NotNull()).
		Column("type", emptyText).
		Column("comment", emptyText).
		Column("primary_key", emptyText).
		Column("column_count", ddl.Integer().NotNull().Default(0)).
		Column("table_key", ddl.Text().NotNull()).
		Column("code_db_refs_id", ddl.Text().NotNull()).
		ForeignKey([]string{"database_name"}, "gj_databases", []string{"name"}, "cascade").
		Index("idx_gj_tables_name", "database_name", "schema_name", "table_name").
		Index("idx_gj_tables_code_refs", "code_db_refs_id"),

	ddl.Table("gj_columns").
		Column("id", ddl.Text().PrimaryKey()).
		Column("table_id", ddl.Text().NotNull()).
		Column("database_name", ddl.Text().NotNull()).
		Column("schema_name", ddl.Text().NotNull()).
		Column("table_name", ddl.Text().NotNull()).
		Column("column_name", ddl.Text().NotNull()).
		Column("type", emptyText).
		Column("array", ddl.Boolean().NotNull().Default(0)).
		Column("not_null", ddl.Boolean().NotNull().Default(0)).
		Column("primary_key", ddl.Boolean().NotNull().Default(0)).
		Column("unique_key", ddl.Boolean().NotNull().Default(0)).
		Column("indexed", ddl.Boolean().NotNull().Default(0)).
		Column("index_name", emptyText).
		Column("default_value", emptyText).
		Column("comment", emptyText).
		Column("ordinal", ddl.Integer().NotNull().Default(0)).
		Column("table_key", ddl.Text().NotNull()).
		Column("column_key", ddl.Text().NotNull()).
		Column("code_db_refs_id", ddl.Text().NotNull()).
		ForeignKey([]string{"table_id"}, "gj_tables", []string{"id"}, "cascade").
		Index("idx_gj_columns_name", "database_name", "schema_name", "table_name", "column_name").
		Index("idx_gj_columns_code_refs", "code_db_refs_id"),

	ddl.Table("gj_relationships").
		Column("id", ddl.Text().PrimaryKey()).
		Column("from_database_name", ddl.Text().NotNull()).
		Column("from_schema_name", ddl.Text().NotNull()).
		Column("from_table_name", ddl.Text().NotNull()).
		Column("from_column_name", ddl.Text().NotNull()).
		Column("from_column_id", ddl.Text().NotNull()).
		Column("to_database_name", ddl.Text().NotNull()).
		Column("to_schema_name", ddl.Text().NotNull()).
		Column("to_table_name", ddl.Text().NotNull()).
		Column("to_column_name", ddl.Text().NotNull()).
		Column("to_column_id", ddl.Text().NotNull()).
		Column("rel_type", ddl.Text().NotNull()).
		Column("is_cross_database", ddl.Boolean().NotNull().Default(0)).
		Column("source", emptyText),

	ddl.Table("gj_functions").
		Column("id", ddl.Text().PrimaryKey()).
		Column("database_name", ddl.Text().NotNull()).
		Column("schema_name", ddl.Text().NotNull()).
		Column("name", ddl.Text().NotNull()).
		Column("return_type", emptyText).
		Column("aggregate", ddl.Boolean().NotNull().Default(0)).
		Column("comment", emptyText),

	ddl.Table("gj_indexes").
		Column("id", ddl.Text().PrimaryKey()).
		Column("database_name", ddl.Text().NotNull()).
		Column("schema_name", ddl.Text().NotNull()).
		Column("table_name", ddl.Text().NotNull()).
		Column("column_name", ddl.Text().NotNull()).
		Column("name", ddl.Text().NotNull()).
		Column("unique_index", ddl.Boolean().NotNull().Default(0)),

	catalogCards,

	ddl.Table("gj_catalog_meta").
		Column("key", ddl.Text().PrimaryKey()).
		Column("value", emptyText),

	ddl.Table("gj_catalog_card_details").
		Column("id", ddl.Text().PrimaryKey()).
		Column("card_id", ddl.Text().NotNull()).
		Column("section", ddl.Text().NotNull()).
		Column("content", emptyText).
		Column("data_json", emptyText).
		ForeignKey([]string{"card_id"}, "gj_catalog_cards", []string{"id"}, "cascade"),

	ddl.Table("gj_nodes").
		Column("id", ddl.Text().PrimaryKey()).
		Column("kind", ddl.Text().NotNull()).
		Column("name", ddl.Text().NotNull()).
		Column("summary", emptyText).
		Column("card_id", emptyText),

	ddl.Table("gj_edges").
		Column("id", ddl.Text().PrimaryKey()).
		Column("from_id", ddl.Text().NotNull()).
		Column("to_id", ddl.Text().NotNull()).
		Column("kind", ddl.Text().NotNull()).
		Column("summary", emptyText),

	ddl.Table("gj_entrypoints").
		Column("id", ddl.Text().PrimaryKey()).
		Column("name", ddl.Text().NotNull()).
		Column("summary", emptyText).
		Column("query_json", emptyText).
		Column("suggested_next_json", emptyText),

	ddl.Table("gj_capabilities").
		Column("id", ddl.Text().PrimaryKey()).
		Column("name", ddl.Text().NotNull()).
		Column("kind", ddl.Text().NotNull()).
		Column("summary", emptyText).
		Column("input_schema_json", emptyText).
		Column("output_schema_json", emptyText).
		Column("safety_json", emptyText),
}
