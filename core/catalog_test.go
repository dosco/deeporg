package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/featurecap"
)

func TestCatalogIncludesCoreDataOperationsGuide(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(nil, nil)
	details := snapshot.CardDetails("help:data_operations")
	if len(details) != 1 || details[0].Content != dataOperationsGuide {
		t.Fatal("catalog did not expose the embedded Core guide")
	}
	if snapshot.SourceRevisions["guide:data_operations"] == "" {
		t.Fatal("guide changes must invalidate cached catalog snapshots")
	}
}

func TestCatalogReadViewScopedToBuild(t *testing.T) {
	t.Parallel()
	view := CatalogReadView{Name: "gj_example", Summary: "Look up recent decisions.", Guide: "Only your own decisions.", Example: "query { gj_example { id } }"}
	build := func(v CatalogReadView) *CatalogSnapshot {
		return BuildCatalogSnapshotWithOptions(nil, nil, CatalogBuildOptions{ReadViews: []CatalogReadView{v}})
	}
	snap := build(view)
	if card, ok := snap.Card("help:gj_example"); !ok || !strings.Contains(card.ExamplesJSON, view.Example) {
		t.Fatal("missing managed query example")
	}
	if details := snap.CardDetails("help:gj_example"); len(details) != 1 || !strings.Contains(details[0].Content, view.Guide) {
		t.Fatal("missing disclosure limits")
	}
	if other := BuildCatalogSnapshot(nil, nil); len(other.CardDetails("help:gj_example")) != 0 || other.Revision == snap.Revision {
		t.Fatal("authorized help escaped into the default catalog")
	}
	view.Guide = "Last seven days only."
	if build(view).Revision == snap.Revision {
		t.Fatal("updated limits reused a cached guide")
	}
}

func TestCatalogSnapshotIncludesSchemaAndLanguageCards(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{
		Databases: []MetadataDatabase{{ID: "default", Name: "default", Type: "postgres", IsDefault: true}},
		Tables: []MetadataTable{{
			ID:           "default.public.orders",
			DatabaseName: "default",
			SchemaName:   "public",
			TableName:    "orders",
			ColumnCount:  3,
			PrimaryKey:   "id",
		}},
		Columns: []MetadataColumn{
			{ID: "default.public.orders.id", TableID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnName: "id", Type: "integer", PrimaryKey: true},
			{ID: "default.public.orders.total", TableID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnName: "total", Type: "numeric"},
			{ID: "default.public.orders.created_at", TableID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnName: "created_at", Type: "timestamp"},
		},
	}, &Config{})

	if len(snapshot.Query(CatalogQuery{Kind: "table", Table: "orders"})) != 1 {
		t.Fatalf("expected orders table card")
	}
	if len(snapshot.Query(CatalogQuery{Kind: "directive", Search: "@running"})) != 1 {
		t.Fatalf("expected @running directive card")
	}
	if len(snapshot.Query(CatalogQuery{Kind: "deprecated_feature", Search: "@window"})) != 1 {
		t.Fatalf("expected deprecated @window card")
	}
	var hasSampleProfile bool
	for _, detail := range snapshot.CardDetails("table:default.public.orders") {
		if detail.Section == "samples_profile" && strings.Contains(detail.DataJSON, "on_demand") {
			hasSampleProfile = true
		}
	}
	if !hasSampleProfile {
		t.Fatalf("expected table card to describe on-demand sample/profile availability")
	}
}

func TestCatalogSnapshotIncludesOpenAPIOperationContract(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{APIOperations: []MetadataAPIOperation{{
		ID:                 "external_api.example.createResource",
		SourceName:         "external_api",
		SpecKey:            "example",
		OperationID:        "createResource",
		RootName:           "external_create_resource",
		Method:             "POST",
		Path:               "/widgets",
		Mode:               "mutation",
		Active:             true,
		Capability:         "api.write",
		AllowedRoles:       []string{"operator"},
		RequestMediaType:   "application/json",
		RequestSchemaJSON:  `{"type":"object"}`,
		ResponseSchemaJSON: `{"type":"object"}`,
		SuccessStatuses:    []int{201},
		RiskLevel:          "high",
	}}}, &Config{})

	card, ok := snapshot.Card("api_operation:external_api.example.createResource")
	if !ok {
		t.Fatal("expected OpenAPI operation catalog card")
	}
	if card.Kind != "api_operation" || card.OwnerSource != "external_api" || card.RiskLevel != "high" {
		t.Fatalf("unexpected API operation card: %#v", card)
	}
	if !strings.Contains(card.GraphQLMutation, "external_create_resource(call: $request)") {
		t.Fatalf("missing stable mutation example: %s", card.GraphQLMutation)
	}
	if !strings.Contains(card.EvidenceJSON, `"capability":"api.write"`) ||
		!strings.Contains(card.SafetyJSON, `"cross_resource_atomicity":false`) {
		t.Fatalf("missing API policy evidence: evidence=%s safety=%s", card.EvidenceJSON, card.SafetyJSON)
	}
}

func TestCatalogSnapshotHidesSourceModeAdminAndBlockedTables(t *testing.T) {
	t.Parallel()
	md := &MetadataSnapshot{
		Databases: []MetadataDatabase{{ID: "app", Name: "app", Type: "postgres", IsDefault: true}},
		Tables: []MetadataTable{
			{ID: "app.public.products", DatabaseName: "app", SchemaName: "public", TableName: "products"},
			{ID: "app.public.audit_logs", DatabaseName: "app", SchemaName: "public", TableName: "audit_logs"},
			{ID: "app.public.internal_events", DatabaseName: "app", SchemaName: "public", TableName: "internal_events"},
		},
		Columns: []MetadataColumn{
			{ID: "app.public.products.id", TableID: "app.public.products", DatabaseName: "app", SchemaName: "public", TableName: "products", ColumnName: "id"},
			{ID: "app.public.audit_logs.id", TableID: "app.public.audit_logs", DatabaseName: "app", SchemaName: "public", TableName: "audit_logs", ColumnName: "id"},
			{ID: "app.public.internal_events.id", TableID: "app.public.internal_events", DatabaseName: "app", SchemaName: "public", TableName: "internal_events", ColumnName: "id"},
		},
	}
	conf := &Config{Sources: []SourceConfig{{
		Name: "app",
		Kind: "database",
		Access: SourceAccessConfig{
			AdminTables:   []string{"audit_logs"},
			BlockedTables: []string{"internal_events"},
		},
	}}}

	snapshot := BuildCatalogSnapshot(md, conf)
	if len(snapshot.Query(CatalogQuery{Kind: "table", Table: "products"})) != 1 {
		t.Fatal("expected ordinary table in catalog")
	}
	if len(snapshot.Query(CatalogQuery{Kind: "table", Table: "audit_logs"})) != 0 {
		t.Fatal("expected admin table to be hidden from catalog")
	}
	if len(snapshot.Query(CatalogQuery{Kind: "table", Table: "internal_events"})) != 0 {
		t.Fatal("expected blocked table to be hidden from catalog")
	}
	if len(snapshot.Query(CatalogQuery{Kind: "column", Table: "audit_logs"})) != 0 {
		t.Fatal("expected admin table columns to be hidden from catalog")
	}
}

// A table hidden from one caller leaves that caller's catalog, but not the
// revision: callers compare revisions across requests, and the catalog has
// not changed.
func TestCatalogSnapshotHidesTablesForOneCallerWithTheSameRevision(t *testing.T) {
	t.Parallel()
	md := &MetadataSnapshot{
		Databases: []MetadataDatabase{{ID: "app", Name: "app", Type: "postgres", IsDefault: true}},
		Tables: []MetadataTable{
			{ID: "app.public.deals", DatabaseName: "app", SchemaName: "public", TableName: "deals"},
			{ID: "app.public.salaries", DatabaseName: "app", SchemaName: "public", TableName: "salaries"},
		},
		Columns: []MetadataColumn{
			{ID: "app.public.deals.id", TableID: "app.public.deals", DatabaseName: "app", SchemaName: "public", TableName: "deals", ColumnName: "id"},
			{ID: "app.public.salaries.id", TableID: "app.public.salaries", DatabaseName: "app", SchemaName: "public", TableName: "salaries", ColumnName: "id"},
		},
	}
	conf := &Config{Sources: []SourceConfig{{Name: "app", Kind: "database"}}}

	everyone := BuildCatalogSnapshot(md, conf)
	caller := BuildCatalogSnapshotWithOptions(md, conf, CatalogBuildOptions{HiddenTables: []string{catalogMetadataTableKey("app", "public", "salaries")}})
	if len(everyone.Query(CatalogQuery{Kind: "table", Table: "salaries"})) != 1 {
		t.Fatal("expected salaries in the catalog of a caller who can read it")
	}
	if len(caller.Query(CatalogQuery{Kind: "table", Table: "salaries"})) != 0 || len(caller.Query(CatalogQuery{Kind: "column", Table: "salaries"})) != 0 {
		t.Fatal("expected salaries and its columns left out for a caller who cannot read it")
	}
	if len(caller.Query(CatalogQuery{Kind: "table", Table: "deals"})) != 1 {
		t.Fatal("expected deals in both catalogs")
	}
	if caller.Revision != everyone.Revision {
		t.Fatalf("revision changed with the caller: %q vs %q", caller.Revision, everyone.Revision)
	}
}

func TestCatalogConfigRedactsSensitiveValues(t *testing.T) {
	t.Parallel()
	conf := &Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
		"default": {
			ConnString:    "postgres://user:pass@localhost/db",
			Password:      "pass",
			PrivateKeyPEM: "-----BEGIN PRIVATE KEY-----",
		},
	}},
		SecretKey: "super-secret",
	}

	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, conf)
	card, ok := snapshot.Card("config:core")
	if !ok {
		t.Fatal("expected config card")
	}
	if !card.Sensitive {
		t.Fatal("expected config card to be marked sensitive")
	}
	for _, detail := range snapshot.CardDetails("config:core") {
		if strings.Contains(detail.DataJSON, "super-secret") ||
			strings.Contains(detail.DataJSON, "postgres://user:pass") ||
			strings.Contains(detail.DataJSON, "-----BEGIN PRIVATE KEY-----") {
			t.Fatalf("sensitive value leaked in catalog detail: %s", detail.DataJSON)
		}
	}
}

func TestLanguageFeaturesIncludeCompilerDirectives(t *testing.T) {
	features := LanguageFeatures()
	have := map[string]bool{}
	for _, f := range features {
		have[f.Name] = true
	}
	for _, want := range []string{"@object", "@through", "@running", "@moving", "@previous", "@next", "@first", "@last", "@rank", "@denseRank", "@rowNumber"} {
		if !have[want] {
			t.Fatalf("language registry missing %s", want)
		}
	}
}

func TestCatalogConfigAutoMode(t *testing.T) {
	conf := &Config{Mode: "dev", Sources: []SourceConfig{{Name: "graphjin", Kind: "database", Type: "sqlite"}}}
	if !conf.CatalogEnabled() {
		t.Fatal("dev source mode should enable catalog by default")
	}

	conf.System.Capabilities = map[string]bool{featurecap.KeyCatalogRead: false}
	if conf.CatalogEnabled() {
		t.Fatal("system catalog.read false should disable catalog")
	}

	conf.System.Capabilities[featurecap.KeyCatalogRead] = true
	if !conf.CatalogEnabled() {
		t.Fatal("system catalog.read true should enable catalog")
	}

}

func TestCatalogSearchRanksAnalyticsCards(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, &Config{})

	result, err := snapshot.QueryResult(CatalogQuery{
		Search:  "running total",
		Where:   map[string]any{"kind": map[string]any{"in": []any{"directive", "query_pattern", "deprecated_feature"}}},
		OrderBy: map[string]string{"score": "desc"},
		Limit:   5,
		Explain: true,
	})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) == 0 {
		t.Fatal("expected analytics search results")
	}
	if result.Cards[0].ID != "language:directive.running" {
		t.Fatalf("expected @running to rank first, got %s", result.Cards[0].ID)
	}
	match := result.Matches[result.Cards[0].ID]
	if match.Score <= 0 || len(match.MatchedFields) == 0 || match.Why == "" {
		t.Fatalf("expected explanation metadata, got %#v", match)
	}
}

func TestCatalogSearchRanksRelationshipsAboveTablesForJoinIntent(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{
		Databases: []MetadataDatabase{{ID: "default", Name: "default", Type: "postgres", IsDefault: true}},
		Tables: []MetadataTable{
			{ID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnCount: 2, PrimaryKey: "id"},
			{ID: "default.public.customers", DatabaseName: "default", SchemaName: "public", TableName: "customers", ColumnCount: 2, PrimaryKey: "id"},
		},
		Columns: []MetadataColumn{
			{ID: "default.public.orders.id", TableID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnName: "id", Type: "integer", PrimaryKey: true},
			{ID: "default.public.orders.customer_id", TableID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnName: "customer_id", Type: "integer", Indexed: true},
			{ID: "default.public.customers.id", TableID: "default.public.customers", DatabaseName: "default", SchemaName: "public", TableName: "customers", ColumnName: "id", Type: "integer", PrimaryKey: true},
			{ID: "default.public.customers.name", TableID: "default.public.customers", DatabaseName: "default", SchemaName: "public", TableName: "customers", ColumnName: "name", Type: "text"},
		},
		Relationships: []MetadataRelationship{{
			ID:               "default.public.orders.customer_id-default.public.customers.id",
			FromDatabaseName: "default", FromSchemaName: "public", FromTableName: "orders", FromColumnName: "customer_id", FromColumnID: "default.public.orders.customer_id",
			ToDatabaseName: "default", ToSchemaName: "public", ToTableName: "customers", ToColumnName: "id", ToColumnID: "default.public.customers.id",
			RelType: "many_to_one", Source: "foreign_key",
		}},
	}, &Config{})

	result, err := snapshot.QueryResult(CatalogQuery{Search: "join orders customers", Limit: 5})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) == 0 {
		t.Fatal("expected relationship search results")
	}
	if result.Cards[0].Kind != "relationship" {
		t.Fatalf("expected relationship to rank first, got %s (%s)", result.Cards[0].Kind, result.Cards[0].ID)
	}
}

func TestCatalogSearchFuzzyTypoRecovery(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, &Config{})

	result, err := snapshot.QueryResult(CatalogQuery{
		Search: "runing total",
		Where:  map[string]any{"kind": map[string]any{"eq": "directive"}},
		Limit:  3,
	})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) == 0 || result.Cards[0].ID != "language:directive.running" {
		t.Fatalf("expected fuzzy search to find @running, got %#v", result.Cards)
	}
}

func TestCatalogWhereOperators(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, &Config{})

	result, err := snapshot.QueryResult(CatalogQuery{
		Where: map[string]any{
			"and": []any{
				map[string]any{"title": map[string]any{"ilike": "%running%"}},
				map[string]any{"kind": map[string]any{"in": []any{"directive", "deprecated_feature"}}},
				map[string]any{"not": map[string]any{"kind": map[string]any{"eq": "deprecated_feature"}}},
			},
		},
	})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) != 1 || result.Cards[0].ID != "language:directive.running" {
		t.Fatalf("expected only @running directive, got %#v", result.Cards)
	}

	result, err = snapshot.QueryResult(CatalogQuery{
		Where: map[string]any{
			"or": []any{
				map[string]any{"title": map[string]any{"regex": "^@dense"}},
				map[string]any{"title": map[string]any{"ilike": "%rownumber%"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) != 2 {
		t.Fatalf("expected regex/or filters to find two directives, got %d", len(result.Cards))
	}
}

func TestCatalogOrderByScoreIsDeterministic(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, &Config{})
	query := CatalogQuery{
		Search:  "rank",
		Where:   map[string]any{"kind": map[string]any{"in": []any{"directive", "query_pattern"}}},
		OrderBy: map[string]string{"score": "desc"},
		Limit:   10,
	}

	first, err := snapshot.QueryResult(query)
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	second, err := snapshot.QueryResult(query)
	if err != nil {
		t.Fatalf("query catalog again: %v", err)
	}
	if len(first.Cards) != len(second.Cards) {
		t.Fatalf("result counts differ: %d vs %d", len(first.Cards), len(second.Cards))
	}
	for i := range first.Cards {
		if first.Cards[i].ID != second.Cards[i].ID {
			t.Fatalf("order differs at %d: %s vs %s", i, first.Cards[i].ID, second.Cards[i].ID)
		}
	}
}

func TestCatalogExplainDoesNotLeakSensitiveValues(t *testing.T) {
	t.Parallel()
	conf := &Config{Resolved: ResolvedSources{Databases: map[string]DatabaseConfig{
		"default": {Password: "database-password"},
	}},
		SecretKey: "super-secret",
	}
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{}, conf)

	result, err := snapshot.QueryResult(CatalogQuery{
		Search:  "secret",
		Where:   map[string]any{"kind": map[string]any{"eq": "config"}},
		Explain: true,
	})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if strings.Contains(string(data), "super-secret") || strings.Contains(string(data), "database-password") {
		t.Fatalf("sensitive value leaked in query result: %s", data)
	}
	if len(result.Matches) == 0 {
		t.Fatal("expected explain metadata")
	}
}

func TestCatalogShorthandArgsStillWork(t *testing.T) {
	t.Parallel()
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{
		Tables: []MetadataTable{{ID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnCount: 1}},
	}, &Config{})

	result, err := snapshot.QueryResult(CatalogQuery{Kind: "table", Table: "orders"})
	if err != nil {
		t.Fatalf("query catalog: %v", err)
	}
	if len(result.Cards) != 1 || result.Cards[0].ID != "table:default.public.orders" {
		t.Fatalf("expected shorthand filters to find orders table, got %#v", result.Cards)
	}
}

func TestCatalogCardLookupMatchesPerCardScans(t *testing.T) {
	t.Parallel()
	col := func(table, name string, pk bool) MetadataColumn {
		return MetadataColumn{ID: "default.public." + table + "." + name, TableID: "default.public." + table, DatabaseName: "default", SchemaName: "public", TableName: table, ColumnName: name, Type: "integer", PrimaryKey: pk}
	}
	snapshot := BuildCatalogSnapshot(&MetadataSnapshot{
		Databases: []MetadataDatabase{{ID: "default", Name: "default", Type: "postgres", IsDefault: true}},
		Tables: []MetadataTable{
			{ID: "default.public.customers", DatabaseName: "default", SchemaName: "public", TableName: "customers", ColumnCount: 1, PrimaryKey: "id"},
			{ID: "default.public.orders", DatabaseName: "default", SchemaName: "public", TableName: "orders", ColumnCount: 2, PrimaryKey: "id"},
		},
		Columns: []MetadataColumn{col("customers", "id", true), col("orders", "id", true), col("orders", "customer_id", false)},
		Relationships: []MetadataRelationship{{
			ID:               "default.public.orders.customer_id->default.public.customers.id",
			FromDatabaseName: "default", FromSchemaName: "public", FromTableName: "orders", FromColumnName: "customer_id", FromColumnID: "default.public.orders.customer_id",
			ToDatabaseName: "default", ToSchemaName: "public", ToTableName: "customers", ToColumnName: "id", ToColumnID: "default.public.customers.id",
			RelType: "one_to_many",
		}},
	}, &Config{})

	lookup := snapshot.CardLookup()
	var withEdges int
	for _, card := range snapshot.Cards {
		if !reflect.DeepEqual(lookup.Details(card.ID), snapshot.CardDetails(card.ID)) {
			t.Fatalf("details for %s differ", card.ID)
		}
		if !reflect.DeepEqual(lookup.Edges(card.ID), snapshot.CardEdges(card.ID)) {
			t.Fatalf("edges for %s differ", card.ID)
		}
		if len(lookup.Edges(card.ID)) != 0 {
			withEdges++
		}
	}
	if withEdges == 0 {
		t.Fatal("expected at least one card with edges")
	}
}

func TestCatalogCardLookupPreservesDetailsAndIncidentEdges(t *testing.T) {
	snapshot := &CatalogSnapshot{
		Details: []CatalogCardDetail{
			{ID: "first", CardID: "a"},
			{ID: "other", CardID: "b"},
			{ID: "second", CardID: "a"},
		},
		Nodes: []CatalogNode{
			{ID: "a1", CardID: "a"},
			{ID: "a2", CardID: "a"},
			{ID: "shared", CardID: "a"},
			{ID: "shared", CardID: "b"},
			{ID: "shared", CardID: "a"},
			{ID: "b", CardID: "b"},
			{ID: "unowned"},
		},
		Edges: []CatalogEdge{
			{ID: "incoming", FromID: "b", ToID: "a1"},
			{ID: "same-card", FromID: "a1", ToID: "a2"},
			{ID: "shared", FromID: "shared", ToID: "b"},
			{ID: "self-loop", FromID: "a2", ToID: "a2"},
			{ID: "missing-from", FromID: "missing", ToID: "a1"},
			{ID: "shared-loop", FromID: "shared", ToID: "shared"},
			{ID: "unowned", FromID: "unowned", ToID: "b"},
			{ID: "unrelated", FromID: "missing", ToID: "unknown"},
		},
	}
	lookup := snapshot.CardLookup()
	for _, id := range []string{"a", "b", "", "unknown"} {
		if got, want := lookup.Details(id), snapshot.CardDetails(id); !reflect.DeepEqual(got, want) {
			t.Errorf("details for %q: got %v, want %v", id, got, want)
		}
		if got, want := lookup.Edges(id), snapshot.CardEdges(id); !reflect.DeepEqual(got, want) {
			t.Errorf("edges for %q: got %v, want %v", id, got, want)
		}
	}

	var nilSnapshot *CatalogSnapshot
	if lookup := nilSnapshot.CardLookup(); lookup.Details("a") != nil || lookup.Edges("a") != nil {
		t.Fatal("nil snapshot should return nil details and edges")
	}
}
