package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dosco/graphjin/codesql"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/ddl"
	"github.com/dosco/graphjin/serv/v4/internal/storeschema"
)

func (s *graphjinService) initMetadataGraphBeforeCore() error {
	if !s.metadataGraphEnabledForCore(&s.conf().Core) {
		s.setMetadataDB("")
		return nil
	}
	return s.initSystemNanoDBBeforeCore()
}

func (s *graphjinService) metadataGraphEnabledForCore(conf *core.Config) bool {
	if conf == nil {
		return false
	}
	if s == nil || s.conf() == nil {
		return conf.CatalogEnabled() || conf.Artifacts.Enabled
	}
	scoped := *s.conf()
	scoped.Core = *conf
	return len(registeredSystemRoots(&scoped)) != 0
}

func (s *graphjinService) ensureSystemHostDBBeforeCore() error {
	if s == nil || s.conf() == nil || len(s.dbs()) != 0 {
		return nil
	}
	if !s.conf().needsSystemHostDB() {
		return nil
	}
	if s.runtimeCore() == nil {
		runtimeCore := cloneCoreConfig(s.conf().Core)
		s.setRuntimeCore(&runtimeCore)
	}

	dsn := fmt.Sprintf("file:graphjin_system_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := migrateStore(context.Background(), db, "sqlite", "", "anchor"); err != nil {
		db.Close() //nolint:errcheck
		return err
	}
	if s.dbs() == nil {
		s.setDBs(make(map[string]*sql.DB))
	}
	s.dbs()[core.DefaultDBName] = db
	if s.runtimeCore().Resolved.Databases == nil {
		s.runtimeCore().Resolved.Databases = make(map[string]core.DatabaseConfig)
	}
	s.runtimeCore().Resolved.Databases[core.DefaultDBName] = core.DatabaseConfig{
		Type:       "sqlite",
		ConnString: dsn,
		Path:       dsn,
		ReadOnly:   true,
	}
	return nil
}

func isMetadataStartupError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "metadata database")
}

func isNonRecoverableStartupError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return isMetadataStartupError(err) ||
		strings.Contains(msg, "reserved GraphJin system table prefix gj_") ||
		strings.Contains(msg, "reserved GraphJin system table")
}

func ensureMetadataCatalogCardColumns(ctx context.Context, db *sql.DB) error {
	return ddl.Migrate(db, "sqlite").Tables(storeschema.CatalogCards()).AdditiveOnly().Apply(ctx)
}

func (s *graphjinService) ensureRuntimeDatabaseEntries() {
	if s.runtimeCore().Resolved.Databases == nil {
		s.runtimeCore().Resolved.Databases = make(map[string]core.DatabaseConfig)
	}
	for name := range s.dbs() {
		if _, ok := s.runtimeCore().Resolved.Databases[name]; ok {
			continue
		}
		if conf, ok := s.conf().Core.Resolved.Databases[name]; ok {
			s.runtimeCore().Resolved.Databases[name] = conf
			continue
		}
		if name == core.DefaultDBName {
			dbType := s.conf().Resolved.DBType
			if dbType == "" {
				dbType = s.conf().DB.Type
			}
			if dbType == "" {
				dbType = "postgres"
			}
			s.runtimeCore().Resolved.Databases[name] = core.DatabaseConfig{
				Type:            dbType,
				ConnString:      s.conf().DB.ConnString,
				Host:            s.conf().DB.Host,
				Port:            int(s.conf().DB.Port),
				DBName:          s.conf().DB.DBName,
				User:            s.conf().DB.User,
				Password:        s.conf().DB.Password,
				Schema:          s.conf().DB.Schema,
				Path:            s.conf().DB.Path,
				PingTimeout:     s.conf().DB.PingTimeout,
				PoolSize:        s.conf().DB.PoolSize,
				MaxConnections:  s.conf().DB.MaxConnections,
				MaxConnIdleTime: s.conf().DB.MaxConnIdleTime,
				MaxConnLifeTime: s.conf().DB.MaxConnLifeTime,
			}
		}
	}
}

func (s *graphjinService) refreshMetadataGraph() error {
	return s.refreshMetadataGraphForRuntime(s.gj(), &s.conf().Core, s.metadataDB(), s.dbs(), s.managedDBs())
}

func (s *graphjinService) refreshMetadataGraphForRuntime(gj *core.GraphJin, conf *core.Config, metadataDB string, dbs map[string]*sql.DB, managedDBs map[string]managedDB) error {
	if s.systemNanoDB() != nil {
		return s.refreshMetadataGraphForRuntimeNano(context.Background(), gj, conf, metadataDB)
	}
	if gj == nil || conf == nil || !conf.CatalogEnabled() || metadataDB == "" {
		return nil
	}
	db := dbs[metadataDB]
	if db == nil {
		return nil
	}
	excludes := s.metadataSnapshotExcludesFor(metadataDB, conf, managedDBs)
	snapshot, err := gj.MetadataSnapshot(excludes...)
	if err != nil {
		return err
	}
	catalogSnapshot := core.BuildCatalogSnapshotWithOptions(snapshot, conf, s.catalogBuildOptions())
	if err := populateMetadataDB(context.Background(), db, snapshot, catalogSnapshot); err != nil {
		return err
	}

	codeDBs := s.selectedCodeSQLDatabasesFor(conf, managedDBs)
	if len(codeDBs) != 1 {
		return nil
	}
	targets := codeSQLTargetsFromMetadata(snapshot, nil)
	if managed, ok := managedDBs[codeDBs[0]]; ok && managed.handle != nil {
		if err := managed.handle.SetDBRefTargets(context.Background(), targets); err != nil {
			return err
		}
	}
	return nil
}

type metadataExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

var metadataCatalogTables = []string{
	"gj_capabilities",
	"gj_entrypoints",
	"gj_edges",
	"gj_nodes",
	"gj_catalog_card_details",
	"gj_catalog_meta",
	"gj_catalog_cards",
}

func (s *graphjinService) refreshMetadataCatalogMirror() error {
	if s == nil || s.gj() == nil || s.conf() == nil || !s.conf().Core.CatalogEnabled() || s.metadataDB() == "" {
		return nil
	}
	db := s.dbs()[s.metadataDB()]
	if db == nil {
		return nil
	}
	snapshot, err := s.gj().MetadataSnapshot(s.metadataSnapshotExcludesFor(s.metadataDB(), &s.conf().Core, s.managedDBs())...)
	if err != nil {
		return err
	}
	catalogSnapshot := core.BuildCatalogSnapshotWithOptions(snapshot, &s.conf().Core, s.catalogBuildOptions())
	return populateMetadataCatalogDB(context.Background(), db, catalogSnapshot)
}

func populateMetadataDB(ctx context.Context, db *sql.DB, snapshot *core.MetadataSnapshot, catalogSnapshots ...*core.CatalogSnapshot) error {
	if snapshot == nil {
		snapshot = &core.MetadataSnapshot{}
	}
	if err := ensureMetadataCatalogCardColumns(ctx, db); err != nil {
		return err
	}
	dedupeMetadataSnapshotForInsert(snapshot)
	var catalogSnapshot *core.CatalogSnapshot
	if len(catalogSnapshots) != 0 {
		catalogSnapshot = catalogSnapshots[0]
	}
	if catalogSnapshot == nil {
		catalogSnapshot = core.BuildCatalogSnapshot(snapshot, nil)
	}

	return storeTransaction(ctx, db, "sqlite", func(tx *sql.Tx) error {
		for _, table := range []string{"gj_indexes", "gj_functions", "gj_relationships", "gj_columns", "gj_tables", "gj_databases"} {
			if _, err := storeGraphQL("sqlite", "", `mutation { `+table+`(all:true, delete:true) { affected_rows } }`).Exec(ctx, tx); err != nil {
				return err
			}
		}
		for _, d := range snapshot.Databases {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_databases(insert: {id: $v1, name: $v2, type: $v3, is_default: $v4, read_only: $v5}) { affected_rows } }`).Exec(ctx, tx, d.ID, d.Name, d.Type, d.IsDefault, d.ReadOnly); err != nil {
				return err
			}
		}
		for _, t := range snapshot.Tables {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_tables(
    insert: {id: $v1, database_name: $v2, schema_name: $v3, table_name: $v4, type: $v5, comment: $v6, primary_key: $v7, column_count: $v8, table_key: $v9, code_db_refs_id: $v10}
  ) { affected_rows } }`).Exec(ctx, tx,
				t.ID, t.DatabaseName, t.SchemaName, t.TableName, t.Type, t.Comment, t.PrimaryKey, t.ColumnCount, t.TableKey, t.TableKey); err != nil {
				return err
			}
		}
		for _, c := range snapshot.Columns {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_columns(
    insert: {id: $v1, table_id: $v2, database_name: $v3, schema_name: $v4, table_name: $v5, column_name: $v6, type: $v7, array: $v8, not_null: $v9, primary_key: $v10, unique_key: $v11, indexed: $v12, index_name: $v13, default_value: $v14, comment: $v15, ordinal: $v16, table_key: $v17, column_key: $v18, code_db_refs_id: $v19}
  ) { affected_rows } }`).Exec(ctx, tx,
				c.ID, c.TableID, c.DatabaseName, c.SchemaName, c.TableName, c.ColumnName, c.Type, c.Array, c.NotNull,
				c.PrimaryKey, c.UniqueKey, c.Indexed, c.IndexName, c.DefaultValue, c.Comment, c.Ordinal, c.TableKey, c.ColumnKey, c.ColumnKey); err != nil {
				return err
			}
		}
		for _, r := range snapshot.Relationships {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_relationships(
    insert: {id: $v1, from_database_name: $v2, from_schema_name: $v3, from_table_name: $v4, from_column_name: $v5, from_column_id: $v6, to_database_name: $v7, to_schema_name: $v8, to_table_name: $v9, to_column_name: $v10, to_column_id: $v11, rel_type: $v12, is_cross_database: $v13, source: $v14}
  ) { affected_rows } }`).Exec(ctx, tx,
				r.ID, r.FromDatabaseName, r.FromSchemaName, r.FromTableName, r.FromColumnName, r.FromColumnID,
				r.ToDatabaseName, r.ToSchemaName, r.ToTableName, r.ToColumnName, r.ToColumnID, r.RelType, r.IsCrossDatabase, r.Source); err != nil {
				return err
			}
		}
		for _, f := range snapshot.Functions {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_functions(
    insert: {id: $v1, database_name: $v2, schema_name: $v3, name: $v4, return_type: $v5, aggregate: $v6, comment: $v7}
  ) { affected_rows } }`).Exec(ctx, tx, f.ID, f.DatabaseName, f.SchemaName, f.Name, f.ReturnType, f.Aggregate, f.Comment); err != nil {
				return err
			}
		}
		for _, idx := range snapshot.Indexes {
			if _, err := storeGraphQL("sqlite", "", `mutation { gj_indexes(
    insert: {id: $v1, database_name: $v2, schema_name: $v3, table_name: $v4, column_name: $v5, name: $v6, unique_index: $v7}
  ) { affected_rows } }`).Exec(ctx, tx, idx.ID, idx.DatabaseName, idx.SchemaName, idx.TableName, idx.ColumnName, idx.Name, idx.Unique); err != nil {
				return err
			}
		}
		return replaceMetadataCatalogTables(ctx, tx, catalogSnapshot)
	})
}

func populateMetadataCatalogDB(ctx context.Context, db *sql.DB, catalogSnapshot *core.CatalogSnapshot) error {
	if catalogSnapshot == nil {
		catalogSnapshot = core.BuildCatalogSnapshot(&core.MetadataSnapshot{}, nil)
	}
	if err := ensureMetadataCatalogCardColumns(ctx, db); err != nil {
		return err
	}
	return storeTransaction(ctx, db, "sqlite", func(tx *sql.Tx) error {
		return replaceMetadataCatalogTables(ctx, tx, catalogSnapshot)
	})
}

func replaceMetadataCatalogTables(ctx context.Context, exec metadataExecer, catalogSnapshot *core.CatalogSnapshot) error {
	for _, table := range metadataCatalogTables {
		if _, err := storeGraphQL("sqlite", "", `mutation { `+table+`(all:true, delete:true) { affected_rows } }`).Exec(ctx, exec); err != nil {
			return err
		}
	}
	for _, card := range catalogSnapshot.Cards {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_catalog_cards(
    insert: {id: $v1, kind: $v2, title: $v3, summary: $v4, database_name: $v5, schema_name: $v6, table_name: $v7, column_name: $v8, source: $v9, owner_source: $v10, owner_sources_json: $v11, risk_level: $v12, confidence: $v13, sensitive: $v14, sensitivity: $v15, evidence_json: $v16, examples_json: $v17, suggested_next_json: $v18, detail_ref: $v19, created_at: $v20, updated_at: $v21}
  ) { affected_rows } }`).Exec(ctx, exec,
			card.ID, card.Kind, card.Title, card.Summary, card.DatabaseName, card.SchemaName, card.TableName, card.ColumnName,
			card.Source, card.OwnerSource, card.OwnerSourcesJSON, card.RiskLevel, card.Confidence, card.Sensitive, card.Sensitivity, card.EvidenceJSON, card.ExamplesJSON, card.SuggestedNext, card.DetailRef,
			card.CreatedAt, card.UpdatedAt); err != nil {
			return err
		}
	}
	if _, err := storeGraphQL("sqlite", "", `mutation { gj_catalog_meta(insert: {key: $v1, value: $v2}) { affected_rows } }`).Exec(ctx, exec, "revision", catalogSnapshot.Revision); err != nil {
		return err
	}
	if _, err := storeGraphQL("sqlite", "", `mutation { gj_catalog_meta(insert: {key: $v1, value: $v2}) { affected_rows } }`).Exec(ctx, exec, "source_revisions", mustMarshalString(catalogSnapshot.SourceRevisions)); err != nil {
		return err
	}
	for _, detail := range catalogSnapshot.Details {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_catalog_card_details(insert: {id: $v1, card_id: $v2, section: $v3, content: $v4, data_json: $v5}) { affected_rows } }`).Exec(ctx, exec, detail.ID, detail.CardID, detail.Section, detail.Content, detail.DataJSON); err != nil {
			return err
		}
	}
	for _, node := range catalogSnapshot.Nodes {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_nodes(insert: {id: $v1, kind: $v2, name: $v3, summary: $v4, card_id: $v5}) { affected_rows } }`).Exec(ctx, exec, node.ID, node.Kind, node.Name, node.Summary, node.CardID); err != nil {
			return err
		}
	}
	for _, edge := range catalogSnapshot.Edges {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_edges(insert: {id: $v1, from_id: $v2, to_id: $v3, kind: $v4, summary: $v5}) { affected_rows } }`).Exec(ctx, exec, edge.ID, edge.FromID, edge.ToID, edge.Kind, edge.Summary); err != nil {
			return err
		}
	}
	for _, ep := range catalogSnapshot.EntryPoints {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_entrypoints(insert: {id: $v1, name: $v2, summary: $v3, query_json: $v4, suggested_next_json: $v5}) { affected_rows } }`).Exec(ctx, exec, ep.ID, ep.Name, ep.Summary, ep.QueryJSON, ep.SuggestedNext); err != nil {
			return err
		}
	}
	for _, cap := range catalogSnapshot.Capabilities {
		if _, err := storeGraphQL("sqlite", "", `mutation { gj_capabilities(
    insert: {id: $v1, name: $v2, kind: $v3, summary: $v4, input_schema_json: $v5, output_schema_json: $v6, safety_json: $v7}
  ) { affected_rows } }`).Exec(ctx, exec, cap.ID, cap.Name, cap.Kind, cap.Summary, cap.InputSchemaJSON, cap.OutputSchemaJSON, cap.SafetyJSON); err != nil {
			return err
		}
	}
	return nil
}

func dedupeMetadataSnapshotForInsert(snapshot *core.MetadataSnapshot) {
	if snapshot == nil {
		return
	}
	snapshot.Databases = uniqueMetadataRows(snapshot.Databases, func(v core.MetadataDatabase) string { return v.ID })
	snapshot.Tables = uniqueMetadataRows(snapshot.Tables, func(v core.MetadataTable) string { return v.ID })
	snapshot.Columns = uniqueMetadataRows(snapshot.Columns, func(v core.MetadataColumn) string { return v.ID })
	snapshot.Relationships = uniqueMetadataRows(snapshot.Relationships, func(v core.MetadataRelationship) string { return v.ID })
	snapshot.Functions = uniqueMetadataRows(snapshot.Functions, func(v core.MetadataFunction) string { return v.ID })
	snapshot.Indexes = uniqueMetadataRows(snapshot.Indexes, func(v core.MetadataIndex) string { return v.ID })
}

func uniqueMetadataRows[T any](items []T, id func(T) string) []T {
	if len(items) < 2 {
		return items
	}
	seen := make(map[string]struct{}, len(items))
	out := items[:0]
	for _, item := range items {
		key := id(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}

func mustMarshalString(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func injectMetadataCodeRelationships(runtimeCore *core.Config, metadataDB, codeDB string) {
	if runtimeCore == nil {
		return
	}
	add := func(database, table, column, target string) {
		for i := range runtimeCore.Tables {
			t := &runtimeCore.Tables[i]
			if t.Database == database && t.Schema == "main" && t.Name == table {
				if t.Source == "" {
					t.Source = database
				}
				for _, c := range t.Columns {
					if c.Name == column && c.ForeignKey == target {
						return
					}
				}
				t.Columns = append(t.Columns, core.Column{Name: column, ForeignKey: target})
				return
			}
		}
		runtimeCore.Tables = append(runtimeCore.Tables, core.Table{
			Database: database,
			Source:   database,
			Schema:   "main",
			Name:     table,
			Columns:  []core.Column{{Name: column, ForeignKey: target}},
		})
	}
	add(metadataDB, "gj_catalog", "code_refs_id", codeDB+":gj_code.db_object_id")
	add(codeDB, "gj_code", "catalog_item_id", metadataDB+":gj_catalog.id")
	add(codeDB, "gj_code", "table_catalog_item_id", metadataDB+":gj_catalog.id")
	add(codeDB, "gj_code", "column_catalog_item_id", metadataDB+":gj_catalog.id")
}

func (s *graphjinService) metadataSnapshotExcludes() []string {
	return s.metadataSnapshotExcludesFor(s.metadataDB(), &s.conf().Core, s.managedDBs())
}

func (s *graphjinService) metadataSnapshotExcludesFor(metadataDB string, conf *core.Config, managedDBs map[string]managedDB) []string {
	seen := make(map[string]struct{})
	if metadataDB != "" {
		seen[metadataDB] = struct{}{}
	}
	for _, name := range s.allCodeSQLDatabasesFor(conf, managedDBs) {
		seen[name] = struct{}{}
	}
	if s != nil && s.managedArtifactDB() != "" {
		seen[s.managedArtifactDB()] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (s *graphjinService) selectedCodeSQLDatabasesFor(conf *core.Config, managedDBs map[string]managedDB) []string {
	if conf == nil {
		return nil
	}
	return s.allCodeSQLDatabasesFor(conf, managedDBs)
}

func (s *graphjinService) allCodeSQLDatabasesFor(conf *core.Config, managedDBs map[string]managedDB) []string {
	seen := make(map[string]struct{})
	for name := range managedDBs {
		seen[name] = struct{}{}
	}
	if conf != nil {
		for name, dbConf := range conf.Resolved.Databases {
			if isCodeSQLType(dbConf.Type) {
				seen[name] = struct{}{}
			}
		}
		if isCodeSQLType(conf.Resolved.DBType) {
			seen[core.DefaultDBName] = struct{}{}
		}
	}
	if conf == nil {
		return nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (s *graphjinService) isConfiguredCodeSQLDatabaseFor(name string, conf *core.Config, managedDBs map[string]managedDB) bool {
	if _, ok := managedDBs[name]; ok {
		return true
	}
	if conf == nil {
		return false
	}
	if dbConf, ok := conf.Resolved.Databases[name]; ok {
		if isCodeSQLType(dbConf.Type) {
			return true
		}
	}
	if name == core.DefaultDBName {
		return isCodeSQLType(conf.Resolved.DBType)
	}
	return false
}

func codeSQLTargetsFromMetadata(snapshot *core.MetadataSnapshot, exclude map[string]struct{}) []codesql.DBRefTarget {
	if snapshot == nil {
		return nil
	}
	tableColumns := make(map[string][]string)
	tableSeen := make(map[string]core.MetadataTable)
	for _, t := range snapshot.Tables {
		if _, ok := exclude[t.DatabaseName]; ok {
			continue
		}
		tableSeen[t.ID] = t
	}
	for _, c := range snapshot.Columns {
		if _, ok := tableSeen[c.TableID]; !ok {
			continue
		}
		tableColumns[c.TableID] = append(tableColumns[c.TableID], c.ColumnName)
	}
	targets := make([]codesql.DBRefTarget, 0, len(tableSeen))
	for id, t := range tableSeen {
		targets = append(targets, codesql.DBRefTarget{
			DatabaseName: t.DatabaseName,
			SchemaName:   t.SchemaName,
			TableName:    t.TableName,
			Columns:      tableColumns[id],
		})
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].DatabaseName != targets[j].DatabaseName {
			return targets[i].DatabaseName < targets[j].DatabaseName
		}
		if targets[i].SchemaName != targets[j].SchemaName {
			return targets[i].SchemaName < targets[j].SchemaName
		}
		return targets[i].TableName < targets[j].TableName
	})
	return targets
}
