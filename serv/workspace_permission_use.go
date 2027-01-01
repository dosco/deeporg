package serv

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// The private executor accepts only real scalar columns of a single physical,
// uniquely keyed table. Never accept a document, expression, relationship,
// source identity or additional projection from the person opening it.
func (s *graphjinService) permissionTable(ctx context.Context, b recordScope, definition bool) (*core.TableSchema, error) {
	if s.gj() == nil || !roleNamePattern.MatchString(b.Table) || !starterTableName(b.Table) || len(b.Fields) < 1 || len(b.Fields) > 12 ||
		b.Record == "" || len(b.Record) > 256 || len(b.Source) > 191 || len(b.Table) > 128 || len(b.From) > 128 || len(b.To) > 128 ||
		(b.To == "") != (b.From == "") || b.To != "" && (len(b.Fields) != 1 || b.From == b.To) {
		return nil, errPermissionInput
	}
	src, ok := s.conf().Core.SourceByName(b.Source)
	if !ok || src.Name != b.Source || src.Kind != "database" {
		return nil, errAccessResourceUnavailable
	}
	if allowed, _ := s.conf().sourceCapabilityForSource(src, sourcecap.KeyDataRead); !allowed {
		return nil, errAccessResourceUnavailable
	}
	full, err := s.gj().GetTableSchemaForDatabase(b.Source, b.Table)
	if err != nil || full == nil || full.Blocked || full.Name != b.Table || full.Database != b.Source || full.Type != "" && full.Type != "table" || full.PrimaryKey == "" || len(full.PrimaryKeys) > 1 {
		return nil, errAccessResourceUnavailable
	}
	if definition {
		column := src.Access.NamespaceColumn
		if column == "" {
			column = "account_id"
		}
		if src.Access.Read != core.AccessModeAccount || !slices.ContainsFunc(full.Columns, func(c core.ColumnInfo) bool { return c.Name == column }) {
			return nil, errReportScope
		}
	}
	meta, err := s.gj().GetTableSchemaFor(ctx, b.Source, b.Table)
	if err != nil || meta == nil || meta.Blocked || meta.PrimaryKey != full.PrimaryKey || meta.Schema != full.Schema || meta.Name != full.Name || meta.Database != full.Database {
		return nil, errAccessResourceUnavailable
	}
	for i, f := range b.Fields {
		if !roleNamePattern.MatchString(f) || slices.Contains(b.Fields[:i], f) || !slices.ContainsFunc(meta.Columns, func(c core.ColumnInfo) bool {
			return c.Name == f && !c.Array && !strings.Contains(strings.ToLower(c.Type), "json")
		}) {
			return nil, errAccessResourceUnavailable
		}
	}
	return meta, nil
}

func (s *graphjinService) permissionData(ctx context.Context, p permission) (map[string]any, error) {
	return s.permissionDataTx(ctx, p, nil)
}

func (s *graphjinService) permissionDataTx(ctx context.Context, p permission, tx *sql.Tx) (map[string]any, error) {
	ctx = core.WithSourceUsage(ctx, nil) // Probes are not deliveries.
	b := p.Scope
	if p.IdentityRole != "" && (s.gj() == nil || p.IdentityRole != s.gj().RequestRole(ctx)) {
		return nil, errPermissionEnded
	}
	if p.reportAccess() {
		// Keep the recipient's user/account variables and the enclosing
		// authority check. This value is local to this one private read.
		original := ctx
		ctx = core.WithRequestAccess(ctx, core.RequestAccess{Role: p.Role, AllowedRoles: []string{p.Role}, Sources: map[string]bool{b.Source: false},
			Version: documentHash(p.ID, p.Authority, p.Policy, p.Config), Current: func(context.Context, string) bool {
				return time.Now().Unix() < p.Expires && core.SourceAccessStillCurrent(original)
			}})
	}
	meta, err := s.permissionTable(ctx, b, false)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q := gql.From(meta.Name).Schema(meta.Schema).Database(meta.Database).ByID(gql.Bind(b.Record)).Select(b.Fields).Fresh()
	if p.reportAccess() && !s.gj().RequiresAccountRead(b.Source, meta.Schema, b.Table, p.Role) {
		return nil, errReportScope
	}
	res, err := q.RunWith(core.WithoutDataCache(ctx), s.gj(), nil, &core.RequestConfig{Tx: tx})
	if err != nil || res == nil || len(res.Errors) > 0 || !core.SourceAccessStillCurrent(ctx) {
		return nil, errAccessResourceUnavailable
	}
	var roots map[string]json.RawMessage
	if json.Unmarshal(res.Data, &roots) != nil || len(roots) != 1 {
		return nil, errAccessResourceUnavailable
	}
	var row map[string]any
	dec := json.NewDecoder(bytes.NewReader(roots[b.Table]))
	dec.UseNumber()
	if dec.Decode(&row) != nil {
		return nil, errAccessResourceUnavailable
	}
	if len(row) != len(b.Fields) {
		return nil, errAccessResourceUnavailable
	}
	for _, name := range b.Fields {
		v, ok := row[name]
		if !ok {
			return nil, errAccessResourceUnavailable
		}
		switch v.(type) {
		case nil, string, json.Number, bool:
		default:
			return nil, errAccessResourceUnavailable
		}
	}
	if b.To != "" {
		if row[b.Fields[0]] != b.From {
			return nil, errPermissionEnded
		}
		if workspaceScope(ctx).membership == p.issuer() {
			if err := s.checkPermissionTransition(ctx, p); err != nil {
				return nil, err
			}
		}
	}
	return row, nil
}

func (s *graphjinService) checkPermissionTransition(ctx context.Context, p permission) error {
	b := p.Scope
	target, ok := s.documentFormTarget(ctx, b.Table)
	if !ok || b.Source != s.gj().DefaultDatabase() || target.Key == b.Fields[0] || !s.approvalsEnabled() ||
		!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionRead) {
		return errAccessResourceUnavailable
	}
	answer, err := s.explainWorkspaceRow(ctx, rowAccessQuestion{"update", b.Source, b.Table, b.Record})
	if err != nil || answer.Status != "allowed" || answer.RevisionRequired || !slices.Contains(answer.Fields, b.Fields[0]) {
		return errAccessResourceUnavailable
	}
	if p.ActionPolicy != nil {
		for _, change := range p.ActionPolicy.Then {
			if !slices.Contains(answer.Fields, change.Field) {
				return errAccessResourceUnavailable
			}
		}
	}
	return s.approvalStillPermitted(ctx, map[string]any{"actions": `["data.update"]`})
}

type permissionUse struct {
	ID        string `json:"id"`
	Authority int64  `json:"authority"`
	Request   string `json:"request_id"`
	Action    string `json:"action"`
}

func (s *graphjinService) usePermission(ctx context.Context, a permissionActor, c permissionUse) (permissionResult, error) {
	var out permissionResult
	if isAgentCaller(ctx) || a.manage || a.membership == 0 || !documentRequestID.MatchString(c.Request) || c.Action != "open" && c.Action != "propose" {
		return out, errPermissionInput
	}
	d := s.workspaceDirectory
	rt := s.runtime()
	scope := workspaceScope(ctx)
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		return out, err
	}
	p, err := d.permission(ctx, d.db, a.account, c.ID)
	if err != nil || p.Recipient != a.membership || scope.membership != p.recipient() || p.Kind != "record" && !p.reportAccess() && !p.sectionAccess() && p.Kind != botCheckGrant {
		return out, errAccessResourceUnavailable
	}
	tick, _ := ctx.Value(permissionTick{}).(permissionTick)
	if p.Trigger != tick.watch || p.Trigger != "" && (tick.event == "" || c.Request != documentHash(p.ID, tick.event)) {
		return out, errAccessResourceUnavailable
	}
	if _, err = s.checkPermissionClock(ctx, p); err != nil {
		return out, err
	}
	if c.Action == "propose" && (p.Kind != "record" || p.Scope.To == "") {
		return out, errPermissionInput
	}
	op, fp := a.operation(c.Request), documentHash(c)
	if prior, err := d.permissionReplay(ctx, d.db, a, op, fp); err != nil {
		return out, err
	} else if prior != "" {
		// Never deliver a previously observed row from a receipt.
		return permissionResult{Duplicate: true}, nil
	}
	if c.Authority != p.Authority || s.permissionActive(ctx, d.db, a.account, p, config, time.Now()) != "active" || !core.SourceAccessStillCurrent(ctx) {
		return out, errPermissionEnded
	}
	ctx, cancel := context.WithDeadline(ctx, time.Unix(p.Expires, 0))
	defer cancel()
	ownerCtx := ctx
	if p.reportAccess() {
		if err = s.permittedReport(ctx, d.db, a.account, p, p.Recipient); err != nil {
			return out, err
		}
	} else if p.Kind == "record" && p.Issuer != p.Recipient {
		ownerCtx = s.runOwnerContext(ctx, p.issuer(), p.Role, strconv.FormatInt(a.account, 10), "")
		owner := workspaceScope(ownerCtx)
		if owner.membership != p.issuer() || owner.role != p.Role || owner.version != scope.version {
			return out, errPermissionEnded
		}
		if _, err = s.permissionData(ownerCtx, p); err != nil {
			return out, errAccessResourceUnavailable
		}
	}
	var data map[string]any
	switch {
	case p.sectionAccess():
		data, _, err = s.readBoundSection(ctx, a.account, p)
	case p.Kind == botCheckGrant:
		data, err = s.readBoundBotCheck(ctx, p)
	default:
		data, err = s.permissionData(ctx, p)
	}
	if err != nil {
		return out, err
	}
	var saved permission
	var changed bool
	err = s.permissionTx(ctx, a, scope.version, config, func(ctx context.Context, tx *sql.Tx) error {
		current, err := d.permission(ctx, tx, a.account, p.ID)
		if err != nil {
			return err
		}
		prior, err := d.permissionReplay(ctx, tx, a, op, fp)
		if err != nil {
			return err
		}
		out.Duplicate = prior != ""
		if out.Duplicate {
			return nil
		}
		now := time.Now()
		if rt != s.runtime() || current.Authority != p.Authority || s.permissionActive(ctx, tx, a.account, current, config, now) != "active" ||
			!core.SourceAccessStillCurrent(ctx) {
			return errPermissionEnded
		}
		if c.Action == "propose" {
			if current.Proposal != "" {
				return errPermissionEnded
			}
			current.Proposal = permissionApprovalPrefix + op[:32]
		}
		if current.Trigger != "" {
			reading := documentHash(p.ID, data)
			changed = current.Reading != reading
			current.Reading = reading
		}
		current.claim(now)
		saved = current
		return d.savePermission(ctx, tx, a, current, op, fp, c.Action, now)
	})
	if err != nil || out.Duplicate {
		return out, err
	}
	if c.Action == "propose" {
		if err = s.proposePermissionChange(ownerCtx, saved); err != nil {
			return out, err
		}
	}
	if err = s.permissionDelivery(ctx, a, saved); err != nil {
		return out, err
	}
	path := "delegated"
	bot := ""
	if p.reportAccess() {
		path = "temporary"
	} else if p.Kind == botCheckGrant {
		path, bot = "bounded_check", p.BotCheck.Bot
	} else if p.Trigger != "" {
		path = "schedule"
	}
	if !p.sectionAccess() {
		s.recordWorkspaceUsage(ctx, path, bot, core.SourceUse{Source: p.Scope.Source})
	}
	out.Grant = s.viewPermission(ctx, a, saved, config, time.Now())
	if changed && c.Action == "open" {
		s.notify(ctx, notification{Kind: "permission_check", OwnerID: p.issuer(), AccountID: workAccountID(ctx), Title: "A record you follow changed",
			Body: "Open My access to see which task ran.", DedupeKey: "permission-change:" + op})
	}
	if c.Action == "open" && p.Trigger == "" {
		out.Data = data
	}
	return out, nil
}

// A final check after the claim fences revocations and replaced definitions.
// Exhaustion from this very claim does not invalidate its own result.
func (s *graphjinService) permissionDelivery(ctx context.Context, a permissionActor, p permission) error {
	d := s.workspaceDirectory
	db := accessConnection(ctx, d.db)
	current, err := d.permission(ctx, db, a.account, p.ID)
	if err != nil || current.Authority != p.Authority || !core.SourceAccessStillCurrent(ctx) || ctx.Err() != nil {
		return errPermissionEnded
	}
	if _, err := s.checkPermissionClock(ctx, current); err != nil {
		return err
	}
	state := s.permissionActive(ctx, db, a.account, current, s.conf().storeVersion, time.Now())
	if state != "active" && state != "exhausted" {
		return errPermissionEnded
	}
	return s.boundedPermissionCurrent(ctx, a, current)
}
