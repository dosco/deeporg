package core

import (
	"context"
	_ "embed"
	"sort"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/catalog"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

//go:embed DATA_OPERATIONS.md
var dataOperationsGuide string

type CatalogSnapshot catalog.Snapshot
type CatalogCard = catalog.Card
type CatalogCardDetail = catalog.CardDetail
type CatalogNode = catalog.Node
type CatalogEdge = catalog.Edge
type CatalogEntryPoint = catalog.EntryPoint
type CatalogCapability = catalog.Capability
type CatalogFeature = catalog.Feature
type CatalogFeatureArg = catalog.FeatureArg
type CatalogQuery = catalog.Query
type CatalogQueryOutput = catalog.QueryResult
type CatalogMatch = catalog.Match
type CatalogCandidateHint = catalog.CandidateHint
type CatalogBuildOptions = catalog.BuildOptions
type CatalogReadView = catalog.ReadView
type CatalogWorkflow = catalog.Workflow
type CatalogWorkflowVariable = catalog.WorkflowVariable
type CatalogFragment = catalog.Fragment
type CatalogSavedQuery = catalog.SavedQuery
type CatalogSource = catalog.Source

// LanguageFeatures returns the structured GraphJin language registry used by
// the AI catalog, MCP guidance, and drift tests.
func LanguageFeatures() []CatalogFeature {
	return catalog.LanguageFeatures()
}

// Guide and GuideSummary document public syntax independently of any engine.
type Guide = catalog.Guide
type GuideSummary = catalog.GuideSummary
type GuideArgument = catalog.GuideArgument
type GuideExample = catalog.GuideExample

// SearchGuides matches a task, syntax or ID. An empty search lists guides.
// A nonpositive limit returns all matches. Results contain no schema evidence.
func SearchGuides(search string, limit int) []GuideSummary {
	return catalog.SearchGuides(search, limit)
}

// LookupGuide resolves a SearchGuides result. Use Guide.Markdown for text
// clients or the structured fields for tool responses.
func LookupGuide(id string) (Guide, bool) { return catalog.LookupGuide(id) }

// GuidePrompt is the shared, fixed-size discovery hint for model clients.
const GuidePrompt = `For syntax and worked examples, use graphql_help({search:"rolling average"}) with your task, then graphql_help({id:"language:directive.moving"}) with a returned ID. Check the caller's catalog for actual fields and actions.`

// CatalogHiddenTablesFor lists the tables the caller in ctx may not read, in
// the form CatalogBuildOptions.HiddenTables takes. Passing them to a catalog
// build leaves those tables out of the caller's catalog, as a query on one
// already reads as a missing table.
func (g *GraphJin) CatalogHiddenTablesFor(ctx context.Context) []string {
	var opts CatalogBuildOptions
	g.ApplyCatalogVisibility(ctx, &opts)
	return opts.HiddenTables
}

// ApplyCatalogVisibility restricts the catalog build to the metadata visible
// under the caller's source and compiler role policy.
func (g *GraphJin) ApplyCatalogVisibility(ctx context.Context, opts *CatalogBuildOptions) {
	gj, err := g.getEngine()
	if err != nil {
		return
	}
	v := gj.metadataVisibility(ctx)
	opts.HideConfig = !v.allowed || HasSourceAccessRestriction(ctx) && requestSourceScope(ctx).managementRole == ""
	hiddenSources := make(map[string]bool)
	for _, source := range gj.conf.Sources {
		if !v.allowed || !SourceAccessAllowed(ctx, source.Name, false) {
			hiddenSources[strings.ToLower(source.Name)] = true
		}
	}
	for _, dbName := range gj.sortedDatabaseNames() {
		dbctx := gj.databases[dbName]
		if dbctx == nil || dbctx.schema == nil || dbctx.qcodeCompiler == nil {
			continue
		}
		if !v.allowed || !SourceAccessAllowed(ctx, dbName, false) {
			hiddenSources[strings.ToLower(dbName)] = true
			continue
		}
		var discovered, readable int
		for _, t := range dbctx.schema.GetTables() {
			if t.Type == "virtual" || t.Type == "managed" || strings.HasPrefix(strings.ToLower(t.Name), "gj_") {
				continue
			}
			discovered++
			key := catalogMetadataTableKey(dbName, t.Schema, t.Name)
			if !v.table(dbName, t) {
				if !t.Blocked {
					opts.HiddenTables = append(opts.HiddenTables, key)
				}
				continue
			}
			readable++
			for _, col := range t.Columns {
				if !v.column(dbName, t, col) {
					opts.HiddenColumns = append(opts.HiddenColumns, catalogMetadataColumnKey(key, col.Name))
				}
			}
		}
		source, declared := gj.conf.SourceByName(dbName)
		if HasSourceAccessRestriction(ctx) && declared && source.CanonicalKind() == sourcecap.KindDatabase && discovered > 0 && readable == 0 {
			hiddenSources[strings.ToLower(dbName)] = true
		}
	}
	for source := range hiddenSources {
		opts.HiddenSources = append(opts.HiddenSources, source)
	}
	sort.Strings(opts.HiddenSources)
	sort.Strings(opts.HiddenTables)
	sort.Strings(opts.HiddenColumns)
}

// CatalogSnapshot returns the AI-first self-catalog for this GraphJin engine.
// It is intentionally read-only and is safe to expose through MCP/admin
// adapters after those adapters apply their own auth and availability rules.
func (g *GraphJin) CatalogSnapshot(exclude ...string) (*CatalogSnapshot, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	skip := make(map[string]struct{}, len(exclude))
	for _, name := range exclude {
		if name != "" {
			skip[name] = struct{}{}
		}
	}
	md := gj.metadataSnapshot(skip)
	catalogConf := gj.catalogConf
	if catalogConf == nil {
		catalogConf = gj.conf
	}
	return BuildCatalogSnapshot(md, catalogConf), nil
}

// BuildCatalogSnapshot builds a catalog from an existing metadata snapshot.
// Service code uses this while refreshing the managed catalog database so schema
// metadata and catalog rows are produced from the same point-in-time snapshot.
func BuildCatalogSnapshot(md *MetadataSnapshot, conf *Config) *CatalogSnapshot {
	return BuildCatalogSnapshotWithOptions(md, conf, CatalogBuildOptions{})
}

func BuildCatalogSnapshotWithOptions(md *MetadataSnapshot, conf *Config, opts CatalogBuildOptions) *CatalogSnapshot {
	opts = catalogBuildOptionsFromConfig(conf, opts)
	snap := catalog.BuildWithOptions(catalogMetadataSnapshot(catalogVisibleMetadataSnapshot(md, conf, opts)), conf, opts)
	if len(opts.HiddenTables) != 0 || len(opts.HiddenColumns) != 0 {
		// Keep the schema revision shared across roles with the same source scope.
		snap.SourceRevisions = CatalogSourceRevisions(md, conf, opts)
		snap.Revision = catalog.RevisionFromSourceRevisions(snap.SourceRevisions)
	}
	out := CatalogSnapshot(*snap)
	return &out
}

// CatalogSourceRevisions hashes the inputs visible in the catalog view.
func CatalogSourceRevisions(md *MetadataSnapshot, conf *Config, opts CatalogBuildOptions) map[string]string {
	opts = catalogBuildOptionsFromConfig(conf, opts)
	opts.HiddenTables = nil
	opts.HiddenColumns = nil
	return catalog.SourceRevisions(catalogMetadataSnapshot(catalogVisibleMetadataSnapshot(md, conf, opts)), conf, opts)
}

func catalogBuildOptionsFromConfig(conf *Config, opts CatalogBuildOptions) CatalogBuildOptions {
	opts.DataOperationsGuide = dataOperationsGuide
	if conf != nil && len(opts.Sources) == 0 {
		opts.Sources = catalogSourcesFromConfig(conf)
	}
	if len(opts.HiddenSources) != 0 {
		visible := make([]CatalogSource, 0, len(opts.Sources))
		hidden := stringSet(opts.HiddenSources)
		for _, source := range opts.Sources {
			if _, hidden := hidden[strings.ToLower(source.Name)]; !hidden {
				visible = append(visible, source)
			}
		}
		opts.Sources = visible
	}
	return opts
}

func catalogSourcesFromConfig(conf *Config) []CatalogSource {
	if conf == nil {
		return nil
	}
	out := make([]CatalogSource, 0, len(conf.Sources))
	for _, source := range conf.Sources {
		kind := source.CanonicalKind()
		if kind == "" {
			continue
		}
		name := strings.TrimSpace(source.Name)
		if name == "" {
			name = kind
		}
		capabilities := make(map[string]bool, len(source.Capabilities))
		for key, value := range source.Capabilities {
			capabilities[key] = value
		}
		if len(capabilities) == 0 {
			capabilities = nil
		}
		out = append(out, CatalogSource{
			Name:         name,
			Kind:         kind,
			Type:         strings.TrimSpace(source.Type),
			Default:      source.Default,
			ReadOnly:     source.ReadOnly,
			Capabilities: capabilities,
		})
	}
	return out
}

func catalogVisibleMetadataSnapshot(md *MetadataSnapshot, conf *Config, opts CatalogBuildOptions) *MetadataSnapshot {
	if md == nil {
		return md
	}
	hiddenTables := stringSet(opts.HiddenTables)
	if conf != nil {
		bySource := make(map[string]SourceAccessConfig)
		for _, source := range conf.Sources {
			if source.CanonicalKind() != sourcecap.KindDatabase {
				continue
			}
			access := conf.EffectiveSourceAccess(source)
			if len(access.AdminTables) != 0 || len(access.BlockedTables) != 0 {
				bySource[strings.ToLower(source.Name)] = access
			}
		}
		for _, table := range md.Tables {
			access, ok := bySource[strings.ToLower(table.DatabaseName)]
			if !ok {
				continue
			}
			if catalogSourceAccessTableListed(access.AdminTables, table) ||
				catalogSourceAccessTableListed(access.BlockedTables, table) {
				hiddenTables[catalogMetadataTableKey(table.DatabaseName, table.SchemaName, table.TableName)] = struct{}{}
			}
		}
	}
	if len(hiddenTables) == 0 && len(opts.HiddenSources) == 0 && len(opts.HiddenColumns) == 0 {
		return md
	}
	hiddenSources := stringSet(opts.HiddenSources)
	hiddenColumns := stringSet(opts.HiddenColumns)
	sourceVisible := func(database string) bool {
		_, hidden := hiddenSources[strings.ToLower(database)]
		return !hidden
	}
	tableVisible := func(database, schema, table string) bool {
		_, hidden := hiddenTables[catalogMetadataTableKey(database, schema, table)]
		return !hidden && sourceVisible(database)
	}
	columnVisible := func(database, schema, table, column string) bool {
		_, hidden := hiddenColumns[catalogMetadataColumnKey(catalogMetadataTableKey(database, schema, table), column)]
		return !hidden && tableVisible(database, schema, table)
	}
	out := &MetadataSnapshot{}
	counts := make(map[string]int)
	for _, col := range md.Columns {
		if columnVisible(col.DatabaseName, col.SchemaName, col.TableName, col.ColumnName) {
			out.Columns = append(out.Columns, col)
		} else {
			counts[catalogMetadataTableKey(col.DatabaseName, col.SchemaName, col.TableName)]++
		}
	}
	for _, db := range md.Databases {
		if sourceVisible(db.Name) {
			out.Databases = append(out.Databases, db)
		}
	}
	for _, table := range md.Tables {
		if !tableVisible(table.DatabaseName, table.SchemaName, table.TableName) {
			continue
		}
		if count := counts[catalogMetadataTableKey(table.DatabaseName, table.SchemaName, table.TableName)]; count > 0 {
			table.ColumnCount = max(0, table.ColumnCount-count)
			var keys []string
			for pk := range strings.SplitSeq(table.PrimaryKey, ",") {
				if columnVisible(table.DatabaseName, table.SchemaName, table.TableName, pk) {
					keys = append(keys, pk)
				}
			}
			table.PrimaryKey = strings.Join(keys, ",")
		}
		out.Tables = append(out.Tables, table)
	}
	for _, rel := range md.Relationships {
		if columnVisible(rel.FromDatabaseName, rel.FromSchemaName, rel.FromTableName, rel.FromColumnName) &&
			columnVisible(rel.ToDatabaseName, rel.ToSchemaName, rel.ToTableName, rel.ToColumnName) {
			out.Relationships = append(out.Relationships, rel)
		}
	}
	for _, fn := range md.Functions {
		if tableVisible(fn.DatabaseName, fn.SchemaName, fn.Name) {
			out.Functions = append(out.Functions, fn)
		}
	}
	for _, idx := range md.Indexes {
		if columnVisible(idx.DatabaseName, idx.SchemaName, idx.TableName, idx.ColumnName) {
			out.Indexes = append(out.Indexes, idx)
		}
	}
	for _, op := range md.APIOperations {
		if sourceVisible(op.SourceName) {
			out.APIOperations = append(out.APIOperations, op)
		}
	}
	return out
}

func catalogMetadataColumnKey(table, column string) string {
	return table + ":" + strings.ToLower(strings.TrimSpace(column))
}

func catalogMetadataTableKey(database, schema, table string) string {
	return strings.ToLower(strings.TrimSpace(database)) + ":" +
		strings.ToLower(strings.TrimSpace(schema)) + ":" +
		strings.ToLower(strings.TrimSpace(table))
}

func catalogSourceAccessTableListed(list []string, table MetadataTable) bool {
	for _, item := range list {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(table.TableName))
		schemaName := strings.ToLower(strings.TrimSpace(table.SchemaName))
		databaseName := strings.ToLower(strings.TrimSpace(table.DatabaseName))
		if item == name ||
			item == schemaName+"."+name ||
			item == databaseName+":"+name ||
			item == databaseName+":"+schemaName+"."+name {
			return true
		}
	}
	return false
}

func CatalogRevisionFromSourceRevisions(source map[string]string) string {
	return catalog.RevisionFromSourceRevisions(source)
}

func (s *CatalogSnapshot) Query(q CatalogQuery) []CatalogCard {
	result, err := s.QueryResult(q)
	if err != nil {
		return nil
	}
	return result.Cards
}

func (s *CatalogSnapshot) QueryResult(q CatalogQuery) (CatalogQueryOutput, error) {
	if s == nil {
		return CatalogQueryOutput{}, nil
	}
	return (*catalog.Snapshot)(s).Query(q)
}

// QueryResultWithHints applies catalog filtering, deterministic ordering, and
// reciprocal-rank fusion to lexical results plus service-provided candidates.
// Existing QueryResult behavior is unchanged when no hints are supplied.
func (s *CatalogSnapshot) QueryResultWithHints(q CatalogQuery, hints []CatalogCandidateHint) (CatalogQueryOutput, error) {
	if s == nil {
		return CatalogQueryOutput{}, nil
	}
	return (*catalog.Snapshot)(s).QueryWithHints(q, hints)
}

// Without returns a copy of the snapshot that leaves out the cards drop
// selects, with their details, graph nodes, edges and capabilities, indexed
// for search. It returns the snapshot itself when drop selects nothing.
// Build the copy once per snapshot and reuse it.
func (s *CatalogSnapshot) Without(drop func(CatalogCard) bool) *CatalogSnapshot {
	if s == nil {
		return nil
	}
	return (*CatalogSnapshot)((*catalog.Snapshot)(s).Without(drop))
}

func (s *CatalogSnapshot) Card(id string) (CatalogCard, bool) {
	if s == nil {
		return CatalogCard{}, false
	}
	for _, card := range s.Cards {
		if card.ID == id {
			return card, true
		}
	}
	return CatalogCard{}, false
}

func (s *CatalogSnapshot) CardDetails(cardID string) []CatalogCardDetail {
	if s == nil {
		return nil
	}
	var out []CatalogCardDetail
	for _, detail := range s.Details {
		if detail.CardID == cardID {
			out = append(out, detail)
		}
	}
	return out
}

func (s *CatalogSnapshot) CardEdges(cardID string) []CatalogEdge {
	if s == nil {
		return nil
	}
	nodeIDs := map[string]struct{}{}
	for _, node := range s.Nodes {
		if node.CardID == cardID {
			nodeIDs[node.ID] = struct{}{}
		}
	}
	var out []CatalogEdge
	for _, edge := range s.Edges {
		_, from := nodeIDs[edge.FromID]
		_, to := nodeIDs[edge.ToID]
		if from || to {
			out = append(out, edge)
		}
	}
	return out
}

// CatalogCardLookup finds the details and edges of many cards in one pass
// over the snapshot. Build it once for a loop over cards.
type CatalogCardLookup struct {
	details map[string][]CatalogCardDetail
	edges   map[string][]CatalogEdge
}

func (s *CatalogSnapshot) CardLookup() CatalogCardLookup {
	lookup := CatalogCardLookup{
		details: make(map[string][]CatalogCardDetail),
		edges:   make(map[string][]CatalogEdge),
	}
	if s == nil {
		return lookup
	}
	for _, detail := range s.Details {
		lookup.details[detail.CardID] = append(lookup.details[detail.CardID], detail)
	}
	nodeCards := make(map[string]map[string]struct{}, len(s.Nodes))
	for _, node := range s.Nodes {
		cards := nodeCards[node.ID]
		if cards == nil {
			cards = make(map[string]struct{})
			nodeCards[node.ID] = cards
		}
		cards[node.CardID] = struct{}{}
	}
	// Visit edges in snapshot order and add each edge once per incident card.
	for _, edge := range s.Edges {
		fromCards, toCards := nodeCards[edge.FromID], nodeCards[edge.ToID]
		for cardID := range fromCards {
			lookup.edges[cardID] = append(lookup.edges[cardID], edge)
		}
		for cardID := range toCards {
			if _, alreadyAdded := fromCards[cardID]; !alreadyAdded {
				lookup.edges[cardID] = append(lookup.edges[cardID], edge)
			}
		}
	}
	return lookup
}

func (l CatalogCardLookup) Details(cardID string) []CatalogCardDetail {
	return l.details[cardID]
}

func (l CatalogCardLookup) Edges(cardID string) []CatalogEdge {
	return l.edges[cardID]
}

func catalogMetadataSnapshot(md *MetadataSnapshot) *catalog.MetadataSnapshot {
	if md == nil {
		return &catalog.MetadataSnapshot{}
	}
	out := &catalog.MetadataSnapshot{
		Databases:     make([]catalog.MetadataDatabase, len(md.Databases)),
		Tables:        make([]catalog.MetadataTable, len(md.Tables)),
		Columns:       make([]catalog.MetadataColumn, len(md.Columns)),
		Relationships: make([]catalog.MetadataRelationship, len(md.Relationships)),
		Functions:     make([]catalog.MetadataFunction, len(md.Functions)),
		Indexes:       make([]catalog.MetadataIndex, len(md.Indexes)),
		APIOperations: make([]catalog.MetadataAPIOperation, len(md.APIOperations)),
	}
	for i, v := range md.Databases {
		out.Databases[i] = catalog.MetadataDatabase(v)
	}
	for i, v := range md.Tables {
		out.Tables[i] = catalog.MetadataTable(v)
	}
	for i, v := range md.Columns {
		out.Columns[i] = catalog.MetadataColumn(v)
	}
	for i, v := range md.Relationships {
		out.Relationships[i] = catalog.MetadataRelationship(v)
	}
	for i, v := range md.Functions {
		out.Functions[i] = catalog.MetadataFunction(v)
	}
	for i, v := range md.Indexes {
		out.Indexes[i] = catalog.MetadataIndex(v)
	}
	for i, v := range md.APIOperations {
		out.APIOperations[i] = catalog.MetadataAPIOperation(v)
	}
	return out
}
