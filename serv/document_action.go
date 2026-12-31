package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

const documentApprovalPrefix = "apr_doc_"
const legacyGoalDocumentApprovalPrefix = goalApprovalPrefix + "doc_"

func isDocumentApproval(id string) bool {
	return strings.HasPrefix(id, documentApprovalPrefix) || strings.HasPrefix(id, legacyGoalDocumentApprovalPrefix)
}

type documentSubmission struct {
	Block     string         `json:"block"`
	RequestID string         `json:"request_id"`
	Values    map[string]any `json:"values"`
}

type documentActionRef struct {
	Grant string `json:"grant,omitempty"`
	gjagent.DocumentRef
	Block string `json:"block"`
}

type documentActionReceipt struct {
	documentActionRef
	Actor     string           `json:"actor"`
	Status    string           `json:"status"`
	DecidedBy string           `json:"decided_by,omitempty"`
	Approval  gjagent.Approval `json:"approval"`
}

var documentRequestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)

func (s *graphjinService) documentFormTarget(ctx context.Context, table string) (gjagent.DocumentFormTarget, bool) {
	var target gjagent.DocumentFormTarget
	db := s.gj().DefaultDatabase()
	if !starterTableName(table) || db == "" || !core.SourceAccessAllowed(ctx, db, true) || !core.SourceAccessStillCurrent(ctx) {
		return target, false
	}
	src, ok := s.conf().Core.SourceByName(db)
	if !ok || src.ReadOnly {
		return target, false
	}
	if allowed, _ := s.conf().sourceCapabilityForSource(src, sourcecap.KeyDataWrite); !allowed {
		return target, false
	}
	if kind, ok := s.dryRunDatabaseKind(db); !ok || !dryRunDatabaseTypes[kind] {
		return target, false
	}
	schema, err := s.gj().GetTableSchemaFor(ctx, db, table)
	if err != nil || schema.Blocked || schema.Name != table || schema.Database != db || schema.Type != "" && schema.Type != "table" || schema.PrimaryKey == "" || len(schema.PrimaryKeys) > 1 {
		return target, false
	}
	// A hidden member of a composite key must never turn it into a single key.
	full, err := s.gj().GetTableSchemaForDatabase(db, table)
	if err != nil || len(full.PrimaryKeys) > 1 || full.PrimaryKey != schema.PrimaryKey {
		return target, false
	}
	target.Table = table
	target.Key = schema.PrimaryKey
	if s.approvalsEnabled() && s.conf().MCP.AllowMutations {
		actions, _ := s.gj().Actions(ctx)
		target.Goal = slices.ContainsFunc(actions, func(a core.ActionInfo) bool {
			return len(a.Targets) == 1 && a.Targets[0] == (core.ActionTarget{Source: db, Schema: schema.Schema, Table: table})
		})
	}
	for _, c := range schema.Columns {
		if !c.Array {
			target.Columns = append(target.Columns, c.Name)
		}
	}
	return target, true
}

func (s *graphjinService) documentFormTargets(ctx context.Context, g gjagent.DocumentGoal) []gjagent.DocumentFormTarget {
	if !g.UsesForms() {
		return nil
	}
	// Prefer tables mentioned in the request, then the existing bindings.
	tables := s.connectedTables()
	order := strings.ToLower(g.Instruction)
	var targets []gjagent.DocumentFormTarget
	seen := map[string]bool{}
	add := func(name string) {
		if seen[name] || len(targets) >= 12 {
			return
		}
		seen[name] = true
		if t, ok := s.documentFormTarget(ctx, name); ok {
			targets = append(targets, t)
		}
	}
	for _, b := range g.Document.Blocks {
		if b.Form != nil {
			add(b.Form.Table)
		}
	}
	for _, t := range tables {
		if strings.Contains(order, strings.TrimSuffix(strings.ToLower(t.Name), "s")) {
			add(t.Name)
		}
	}
	if len(targets) == 0 && len(tables) <= 12 {
		for _, t := range tables {
			add(t.Name)
		}
	}
	return targets
}

func (s *graphjinService) checkDocumentForm(ctx context.Context, f gjagent.DocumentForm) (gjagent.DocumentFormTarget, error) {
	target, ok := s.documentFormTarget(ctx, f.Table)
	if !ok || f.CheckTarget([]gjagent.DocumentFormTarget{target}) != nil || !s.documentAllowed(ctx, systemActionUpdate) {
		return target, errDocumentAccess
	}
	if s.approvalsEnabled() && (!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)) {
		return target, errDocumentAccess
	}
	action := gjagent.CapabilityActionDataInsert
	if f.Operation != "insert" {
		action = gjagent.CapabilityActionDataUpdate
	}
	profile := s.agentCapabilityProfile(ctx)
	if profile == nil || !slices.Contains(profile.AllowedActions, action) {
		return target, errDocumentAccess
	}
	return target, nil
}

// Check the current reader against a row in the saved form. Never return
// values from the row, hidden columns, or permissions outside this form.
type formAccess struct {
	Editable         []string `json:"editable"`
	Allowed          bool     `json:"allowed"`
	RevisionRequired bool     `json:"revision_required,omitempty"`
}

func (s *graphjinService) documentFormContract(ctx context.Context, ns string, v documentView, sub *documentSubmission) (formAccess, error) {
	var out formAccess
	for _, b := range v.Document.Blocks {
		if b.ID != sub.Block || b.Form == nil || b.Form.Operation == "insert" {
			continue
		}
		f := *b.Form
		t, err := s.checkDocumentForm(ctx, f)
		if err != nil {
			return out, err
		}
		fields, err := f.Values(sub.Values)
		if err != nil {
			return out, err
		}
		rc := &core.RequestConfig{}
		if ns != "" {
			rc.SetNamespace(ns)
		}
		res, err := gql.From(f.Table).ByID(gql.Bind(fields[t.Key])).Select(t.Key).
			Fresh().Contract().RunWith(ctx, s.gj(), nil, rc)
		if err != nil || res == nil || len(res.Errors) > 0 || res.Extensions == nil || res.Extensions.Contract == nil || !core.SourceAccessStillCurrent(ctx) {
			return out, errDocumentAccess
		}
		contract := res.Extensions.Contract
		p := contract.Permissions
		if !p.Visible || !p.Update {
			return out, nil
		}
		// These forms do not carry a row revision. Never present an
		// unconditional write on a table that requires one.
		out.RevisionRequired = contract.RevisionRequired
		out.Allowed = !out.RevisionRequired
		for _, field := range f.Fields {
			if field.Column == t.Key {
				continue
			}
			if slices.Contains(p.EditableFields, field.Column) {
				out.Editable = append(out.Editable, field.Column)
			} else if _, supplied := fields[field.Column]; supplied {
				out.Allowed = false
			}
		}
		return out, nil
	}
	return out, errDocumentAccess
}

// Rebuild one bound mutation from the exact revision. Only the primary key
// goes into the predicate. Scalar inputs are variables, never query text.
func (s *graphjinService) documentMutation(ctx context.Context, v documentView, block string, inputs map[string]any) (string, map[string]any, error) {
	if !v.Access.editable() {
		return "", nil, errDocumentAccess
	}
	for _, b := range v.Document.Blocks {
		if b.ID != block || b.Form == nil {
			continue
		}
		f := *b.Form
		t, err := s.checkDocumentForm(ctx, f)
		if err != nil {
			return "", nil, err
		}
		fields, err := f.Values(inputs)
		if err != nil {
			return "", nil, err
		}
		vars := map[string]any{"form_fields": fields}
		ref := documentActionRef{v.Access.Grant, v.Document.DocumentRef, block}
		name := "Form_" + documentHash(ref)[:24]
		q := gql.From(f.Table)
		if f.Operation != "insert" {
			vars["form_key"] = fields[t.Key]
			delete(fields, t.Key)
			if f.Operation == "goal" {
				goal := gql.Goal(q.Database(s.gj().DefaultDatabase()).ByID(gql.Param("form_key")).Want(gql.Values(fields))).Named(name)
				doc, raw, err := goal.Build(gql.Vars(vars))
				if err != nil {
					return "", nil, err
				}
				var bound map[string]json.RawMessage
				if err := json.Unmarshal(raw, &bound); err != nil {
					return "", nil, err
				}
				for key, value := range bound {
					if _, exists := vars[key]; !exists {
						vars[key] = value
					}
				}
				return doc.String(), vars, nil
			}
			q = q.Where(gql.Eq(t.Key, gql.Param("form_key"))).Update(gql.Param("form_fields"))
		} else {
			q = q.Insert(gql.Param("form_fields"))
		}
		returns := []any{t.Key}
		for _, field := range f.Fields {
			if _, ok := fields[field.Column]; ok && field.Column != t.Key {
				returns = append(returns, field.Column)
			}
		}
		doc, _, err := q.Named(name).Returning(returns...).Build(gql.Vars(vars))
		if err != nil {
			return "", nil, err
		}
		return doc.String(), vars, nil
	}
	return "", nil, errDocumentAccess
}

func (s *graphjinService) submitDocument(ctx context.Context, ns string, c documentCommand) (documentActionReceipt, error) {
	var empty documentActionReceipt
	sub := c.Submission
	if c.ID == "" || isAgentCaller(ctx) || sub == nil || !documentRequestID.MatchString(sub.RequestID) || c.Patch != nil || len(c.Definitions) > 0 || c.Capture != "" || c.Digest != "" {
		return empty, errDocumentAccess
	}
	owner, ok := artifactUserID(ctx)
	if !ok {
		return empty, errDocumentAccess
	}
	request := documentHash(workAccountID(ctx), owner, ns, sub.RequestID)
	// Coalesce duplicate deliveries before preview. In particular, two SQLite
	// rollback transactions can block each other. Each waiter must still
	// reauthorize and compare the payload after waking. The unique approval
	// row below also protects against retries across replicas and restarts.
	done := make(chan struct{})
	for {
		other, loaded := s.documentSubmissions.LoadOrStore(request, done)
		if !loaded {
			break
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-other.(chan struct{}):
		}
	}
	defer func() {
		s.documentSubmissions.Delete(request)
		close(done)
	}()
	v, err := s.loadDocument(ctx, ns, c.DocumentRef)
	if err != nil {
		return empty, err
	}
	if c.Revision <= 0 || c.Revision != v.Head {
		return empty, errDocumentConflict
	}
	ref := documentActionRef{v.Access.Grant, c.DocumentRef, sub.Block}
	query, vars, err := s.documentMutation(ctx, v, sub.Block, sub.Values)
	if err != nil {
		return empty, err
	}
	_, goalErr := core.GoalTargets(query)
	goal := goalErr == nil
	id := documentApprovalPrefix + request
	raw, _ := json.Marshal(vars)
	lookup := func() (documentActionReceipt, bool, error) {
		row, err := s.approvalRow(ctx, id)
		if err == nil && row == nil {
			// A goal submitted by an earlier build keeps its existing decision.
			row, err = s.approvalRow(ctx, legacyGoalDocumentApprovalPrefix+request)
		}
		if err != nil || row == nil {
			return empty, false, err
		}
		if !s.workspaceRowAllowed(ctx, row) || stringMapValue(row, "owner_id") != owner || !core.SourceAccessStillCurrent(ctx) {
			return empty, false, errDocumentAccess
		}
		hash := approvalHash(query, string(raw), ns, owner, runtimeRoleClass(ctx), approvalDigest(row))
		if stringMapValue(row, "hash") != hash {
			return empty, false, errDocumentConflict
		}
		var summary struct {
			Text     string
			Document documentActionRef
		}
		var preview map[string]any
		if json.Unmarshal([]byte(stringMapValue(row, "summary_json")), &summary) != nil || summary.Document != ref || json.Unmarshal([]byte(stringMapValue(row, "preview_json")), &preview) != nil {
			return empty, false, errDocumentConflict
		}
		status := approvalStatus(row, time.Now())
		return documentActionReceipt{ref, owner, status, stringMapValue(row, "decided_by"), gjagent.Approval{ID: stringMapValue(row, "id"), Hash: hash, Query: query, Variables: vars, Summary: summary.Text, Preview: preview, Result: approvalPublicResult(row), Status: status, ExpiresAt: stringMapValue(row, "expires_at")}}, true, nil
	}
	if r, found, err := lookup(); found || err != nil {
		return r, err
	}
	if _, update := vars["form_key"]; update {
		access, err := s.documentFormContract(ctx, ns, v, sub)
		if err != nil || !access.Allowed {
			return empty, errDocumentAccess
		}
	}
	rt, err := newServiceAgentRuntime(s, agentConfigFromService(s.conf()))
	if err != nil {
		return empty, err
	}
	ctx = withRunOrigin(withRunThread(ctx, "", ""), runOrigin{Origin: "document"})
	out, _, submitErr := rt.(*serviceAgentRuntime).proposeBoundWrite(ctx, map[string]any{"query": query, "variables": vars, "namespace": ns, "propose_goal": goal}, id, &ref)
	// The approval primary key arbitrates concurrent deliveries and retries.
	if r, found, err := lookup(); found || err != nil {
		return r, err
	}
	if submitErr != nil {
		return empty, submitErr
	}
	if result, ok := out.(map[string]any); ok && goal {
		if data, ok := result["data"].(map[string]any); ok {
			if plan, ok := data["goal"].(core.GoalPlan); ok {
				switch plan.Status {
				case "found":
					return documentActionReceipt{documentActionRef: ref, Actor: owner, Status: "satisfied"}, nil
				case "impossible":
					return empty, errors.New("no permitted action sequence reaches the requested state")
				default:
					return empty, fmt.Errorf("goal planning stopped with status %s", plan.Status)
				}
			}
		}
	}
	return empty, errors.New("the form submission could not be previewed")
}

func (s *graphjinService) checkDocumentApproval(ctx context.Context, row map[string]any) error {
	var meta struct{ Document documentActionRef }
	var args struct {
		Fields map[string]any `json:"form_fields"`
		Key    any            `json:"form_key"`
	}
	if json.Unmarshal([]byte(stringMapValue(row, "summary_json")), &meta) != nil || json.Unmarshal([]byte(stringMapValue(row, "variables_json")), &args) != nil || args.Fields == nil {
		return errApprovalStale
	}
	v, err := s.loadDocument(ctx, stringMapValue(row, "namespace"), meta.Document.DocumentRef)
	if err != nil || v.Head != meta.Document.Revision || v.Access.Grant != meta.Document.Grant {
		return errApprovalStale
	}
	if args.Key != nil {
		for _, b := range v.Document.Blocks {
			if b.ID == meta.Document.Block && b.Form != nil {
				args.Fields[b.Form.Key] = args.Key
			}
		}
	}
	query, vars, err := s.documentMutation(ctx, v, meta.Document.Block, args.Fields)
	raw, _ := json.Marshal(vars)
	if err != nil || query != stringMapValue(row, "query") || string(raw) != stringMapValue(row, "variables_json") {
		return errApprovalStale
	}
	return nil
}
