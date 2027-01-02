package serv

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/queryshape"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// Each run gets its own catalog, model context and audit. Only the question
// and a published bot definition are common inputs. A different label never
// authorizes a private prompt, previous answer or label-specific instructions.
type conversationReaders struct {
	contexts []context.Context
	labels   map[string]string
}

func (s *graphjinService) conversationReaders(ctx context.Context, v conversationView, members []conversationMember, j conversationJob) (conversationReaders, bool) {
	r := conversationReaders{labels: make(map[string]string)}
	for _, member := range members {
		viewer := ctx
		if member.ID != v.Me {
			viewer = s.ownerContext(ctx, member.ID, accountRoleUser, v.account)
		}
		if !s.collaborationParticipant(ctx, viewer) {
			return conversationReaders{}, false
		}
		_, current := s.conversationProfile(viewer, j.Bot, j.owner)
		label, err := activeLabel(viewer)
		if current == "" || current != j.input.BotStamp || err != nil || label.key == "" {
			return conversationReaders{}, false
		}
		r.contexts = append(r.contexts, viewer)
		r.labels[member.ID] = label.key
	}
	return r, r.labels[v.Me] != "" && len(r.labels) == len(members)
}

func (r conversationReaders) mixed() bool {
	var first string
	for _, key := range r.labels {
		if first != "" && key != first {
			return true
		}
		first = key
	}
	return false
}

func (p conversationProof) matches(ctx context.Context, member string) bool {
	// Original pilot rows have one required label for the entire audience.
	if p.Labels == nil {
		return p.Label != "" && labelMatches(ctx, p.Label)
	}
	return p.Labels[member] != "" && labelMatches(ctx, p.Labels[member])
}

func (s *graphjinService) conversationProofAllowed(ctx context.Context, j conversationJob, r conversationReaders, p conversationProof, publish bool) bool {
	if len(r.contexts) == 0 || p.Config != s.conf().storeVersion || p.BotStamp != j.input.BotStamp ||
		p.Label == "" || p.Label != r.labels[j.owner] || len(p.Reads) == 0 {
		return false
	}
	for _, viewer := range r.contexts {
		id, ok := artifactUserID(viewer)
		if !ok || !p.matches(viewer, id) || !s.collaborationAccess(ctx, viewer, publish && id == j.owner).allowsBot(p.Reads) {
			return false
		}
	}
	return true
}

func (s *graphjinService) canReadConversationBot(ctx context.Context, v conversationView, m conversationMessage) bool {
	var proof conversationProof
	if json.Unmarshal([]byte(m.evidence), &proof) != nil || proof.Config != s.conf().storeVersion ||
		len(proof.Reads) == 0 || proof.BotStamp == "" || !proof.matches(ctx, v.Me) {
		return false
	}
	if _, stamp := s.conversationProfile(ctx, m.BotID, m.AuthorID); stamp != proof.BotStamp {
		return false
	}
	author := s.ownerContext(ctx, m.AuthorID, accountRoleUser, v.account)
	if !s.collaborationParticipant(ctx, author) || !proof.matches(author, m.AuthorID) {
		return false
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversation_members", "id").
		Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("conversation_id", v.ID), gql.Eq("member_id", m.AuthorID), gql.Lt("joined_seq", m.Seq)).Limit(1))
	if err != nil || len(rows) != 1 {
		return false
	}
	if _, stamp := s.conversationProfile(author, m.BotID, m.AuthorID); stamp != proof.BotStamp {
		return false
	}
	return s.canReadReportMetric(ctx, proof.Publication) && s.canReadReportMetric(author, proof.Publication) && s.collaborationAccess(author, ctx, false).allowsBot(proof.Reads) && s.collaborationAccess(author, author, false).allowsBot(proof.Reads) && shareScopesCurrent(ctx, author)
}

// Use the existing data agent with a runtime limited to ordinary database
// reads and a catalog without personal artifacts or remote operations.
type conversationReadRuntime struct {
	gjagent.GraphRuntime
	catalog *core.CatalogSnapshot
	readers conversationReaders
	audit   *runAuditRecorder
	tables  map[string]bool
}

func (r *conversationReadRuntime) QueryCatalog(ctx context.Context, args map[string]any) (any, error) {
	// A normal service catalog detail may attach personal measures, goals
	// and business definitions. Use only this run's filtered schema.
	if ids := agentDetailIDs(args); len(ids) > 0 {
		return agentCatalogDetailResult(r.catalog, ids), nil
	}
	where, err := catalogObjectArg(args, "where")
	if err != nil {
		return nil, err
	}
	order, err := catalogStringMapArg(args, "order_by")
	if err != nil {
		return nil, err
	}
	limit := catalogIntArg(args, "limit")
	if limit < 1 || limit > 100 {
		limit = 20
	}
	q := core.CatalogQuery{Search: stringArg(args, "search"), Where: where, OrderBy: order, Limit: limit,
		Kind: stringArg(args, "kind"), Database: stringArg(args, "database"), Schema: stringArg(args, "schema"),
		Table: stringArg(args, "table"), Column: stringArg(args, "column"), Explain: catalogBoolArg(args, "explain")}
	result, err := r.catalog.QueryResult(q)
	if err != nil {
		return nil, err
	}
	return agentCatalogResult{Revision: r.catalog.Revision, Count: len(result.Cards), Limit: limit,
		Truncated: len(result.Cards) >= limit, Cards: gjagent.SummarizeCatalogCards(result.Cards),
		Matches: result.Matches, Facets: result.Facets, Next: agentCatalogNextForQuery(q, result.Cards)}, nil
}

func (r *conversationReadRuntime) GraphQLHelp(ctx context.Context, args map[string]any) (any, error) {
	if guide, err := gjagent.GuideHelp(args); err != nil || guide != nil {
		return guide, err
	}
	topic := strings.ToLower(stringArg(args, "for"))
	if topic == "" {
		topic = "discovery"
	}
	return r.QueryCatalog(ctx, map[string]any{"id": "help:" + topic})
}

func (r *conversationReadRuntime) ValidateWhereClause(context.Context, map[string]any) (any, error) {
	// The default validator suggests columns from the caller's wider schema.
	return nil, errors.New("use query_catalog for visible filters")
}

func (r *conversationReadRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	query := stringArg(args, "query")
	shape, err := queryshape.Inspect(query)
	if err != nil || shape.Operation != "query" || len(shape.Roots) == 0 || stringArg(args, "namespace") != "" {
		return nil, errors.New("use a read-only database query")
	}
	for _, root := range shape.Roots {
		if root.Nested || !r.tables[root.Name] {
			return nil, errors.New("use a visible database table and a flat selection")
		}
	}
	// Never expose a compiler hint, raw error, or a result that bypassed
	// dispatch auditing. Rejected attempts contribute no data to the model.
	var audit core.ExecutionAudit
	var calls int
	scoped := core.WithSharedReadAudience(core.WithoutDataCache(withAgentCaller(ctx)), r.readers.contexts...)
	scoped = core.WithExecutionAudit(scoped, func(_ context.Context, a core.ExecutionAudit) {
		audit, calls = a, calls+1
	})
	result, err := r.GraphRuntime.ExecuteGraphQL(scoped, args)
	if err != nil || calls != 1 || audit.Operation != "query" || audit.Failed || audit.Partial || len(audit.Fragments) == 0 {
		return nil, errors.New("use a single database and only the available fields")
	}
	r.audit.record(ctx, audit)
	return result, nil
}

func (s *graphjinService) runConversationBot(ctx context.Context, j conversationJob, question string, p *gjagent.ProfileInstructions, readers conversationReaders) (string, conversationProof) {
	return s.runConversationRead(ctx, j, question, p, readers, nil)
}

func (s *graphjinService) runConversationRead(ctx context.Context, j conversationJob, question string, p *gjagent.ProfileInstructions, readers conversationReaders, history []conversationPrivateTurn) (string, conversationProof) {
	var proof conversationProof
	if len(history) > 0 && (len(readers.contexts) != 1 || readers.labels[j.owner] == "") {
		return "", proof
	}
	label, err := activeLabel(ctx)
	if err != nil || label.key == "" || len(readers.contexts) == 0 {
		return "", proof
	}
	proof.Config, proof.Label, proof.BotStamp = s.conf().storeVersion, label.key, j.input.BotStamp
	config := readOnlyAgentConfig(agentConfigFromService(s.conf()))
	base, err := gjagent.NewCoreRuntime(s.gj(), config)
	if err != nil {
		return "", proof
	}
	md, err := s.gj().MetadataSnapshot()
	if err != nil {
		return "", proof
	}
	opts := core.CatalogBuildOptions{HideConfig: true}
	for _, viewer := range readers.contexts {
		if !shareScopesCurrent(ctx, viewer) || !s.sourceModeRootAccessAllowed("gj_catalog", runtimeRoleClass(viewer)) {
			return "", proof
		}
		// ApplyCatalogVisibility appends each viewer's exclusions. Their
		// union leaves only the sources, tables and columns everyone sees.
		s.gj().ApplyCatalogVisibility(viewer, &opts)
	}
	opts.HideConfig = true
	snap := s.buildCatalogSnapshotCached(md, md, &s.conf().Core, opts)
	external := make(map[string]bool, len(md.APIOperations))
	for _, op := range md.APIOperations {
		external[strings.ToLower(op.RootName)] = true
	}
	tables := make(map[string]bool)
	storeSchema := strings.ToLower(s.conf().Core.EffectiveArtifactsConfig().Schema)
	if storeSchema == "" {
		storeSchema = defaultStoreSchema
	}
	snap = snap.Without(func(c core.CatalogCard) bool {
		if c.Kind == "help" {
			return false
		}
		src, ok := s.conf().Core.SourceByName(c.DatabaseName)
		name := strings.ToLower(c.TableName)
		if !ok || src.CanonicalKind() != sourcecap.KindDatabase || name == "" || external[name] ||
			strings.EqualFold(c.SchemaName, storeSchema) || strings.HasPrefix(name, storeSchema+"_") ||
			strings.HasPrefix(name, "gj_") || strings.HasPrefix(name, "_") {
			return true
		}
		if c.Kind == "table" {
			tables[c.TableName] = true
		}
		return c.Kind != "table" && c.Kind != "column"
	})
	if len(tables) == 0 {
		return "", proof
	}
	audit := newRunAudit(ctx, proof.Config, auditInputs{ReviewedInputs: true, LabelKey: proof.Label})
	runtime := &conversationReadRuntime{GraphRuntime: base, readers: readers, audit: audit, catalog: snap, tables: tables}
	model, err := s.agentModelOptions(config)
	if err != nil {
		return "", proof
	}
	worker, err := gjagent.New(s.gj(), config, append(model, gjagent.WithRuntime(runtime))...)
	if err != nil {
		return "", proof
	}
	ctx = withRunThreadProfile(withRunSpeaker(ctx, j.room, j.ID, j.Bot), j.Bot)
	ctx, err = core.WithDatabaseCallBudget(ctx, 32)
	if err != nil {
		return "", proof
	}
	// The worker deliberately discards lead-only Profile and History.
	// Supply only the verified published brief and, for a private follow-up,
	// the server-loaded exchanges whose dependencies are rechecked on save.
	req := gjagent.Request{Instruction: question}
	brief := "\n\nPublished bot instructions and reference material: " + jsonText(p)
	if len(question)+len(brief) <= 16<<10 && len(history) == 0 {
		req.Instruction += brief
	} else {
		req.Context = map[string]any{"published_bot": p}
		if len(history) > 0 {
			req.Context["private_exchange"] = history
		}
	}
	resp, err := s.withBudgets(worker).Run(ctx, req)
	requirements := shareRequirements{}
	if err != nil || resp.Status != gjagent.StatusAnswered || len(resp.Errors) != 0 ||
		requirements.fold(audit.snapshot(), proof.Config, nil) != nil || len(requirements.fragments) == 0 {
		return "", proof
	}
	answer := strings.TrimSpace(gjagent.SanitizeText(resp.Answer, configuredAgentSecret(config)))
	if len(answer) > maxMessageBytes {
		return "", proof
	}
	proof.Reads = requirements.fragments
	return answer, proof
}
