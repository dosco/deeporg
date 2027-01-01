package serv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Label IDs can be reused. Bind overrides to the event that created the
// label, not its display name, role, sources or the mutable policy revision.
var operatingLabelCreation = mustStoreRows(gql.Rows(colWSAccessEventChanges).As("c").
	Join("inner", colWSAccessEvents, "e", gql.At("e", gql.Match(colWSAccessEvents.ID, "eq", gql.Ref("c", colWSAccessEventChanges.EventID)))).
	Where(gql.At("e", gql.Match(colWSAccessEvents.AccountID, "eq", gql.Param("v1"))),
		gql.At("c", gql.Match(colWSAccessEventChanges.Resource, "eq", gql.Param("v2")), gql.Match(colWSAccessEventChanges.ResourceKey, "eq", gql.Param("v3")), gql.Match(colWSAccessEventChanges.BeforeValue, "eq", gql.Param("v4")))).
	OrderBy(colWSAccessEventChanges.EventID.Desc()).Limit(1).Select(rowField("c", colWSAccessEventChanges.EventID)))

type labelTarget struct {
	label gjagent.OperatingLabel
	key   string
}

type labelTargetKey struct{}

func labelScope(scope string) bool { return scope == "label" || scope == "label_profile" }

func (d *workspaceDirectory) operatingLabel(ctx context.Context, m workspaceMembership, id string) (labelTarget, error) {
	var t labelTarget
	var role string
	if err := d.statement(wsLabelDetails).Row(ctx, accessConnection(ctx, d.db), m.ID, id).Scan(&t.label.Name, &t.label.Description, &role); err != nil {
		return t, err
	}
	var event int64
	err := d.statement(operatingLabelCreation).Row(ctx, accessConnection(ctx, d.db), m.ID, "label", id, "null").Scan(&event)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	t.label.ID = id
	t.key = workspaceKey(m.account(), id, strconv.FormatInt(event, 10))
	return t, nil
}

// Only the console administration endpoint may select a target. Agent runs
// always use the verified membership, including when executing as a service.
func (s *graphjinService) labelLayers(ctx context.Context, layers operatingLayers, target labelTarget) error {
	if target.key == "" {
		return errChatAccess
	}
	ctx = context.WithValue(ctx, labelTargetKey{}, target)
	for _, scope := range []string{"label", "label_profile"} {
		l, err := s.operatingLayer(ctx, scope, -1)
		if err != nil {
			return err
		}
		l.label = &target.label
		l.labelKey = target.key
		layers[scope] = l
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return errChatAccess
	}
	return nil
}

func (s *graphjinService) memberLabelLayers(ctx context.Context, layers operatingLayers) error {
	t, err := activeLabel(ctx)
	if err != nil || t.key == "" {
		return err
	}
	return s.labelLayers(ctx, layers, t)
}

func (d *workspaceDirectory) operatingLabels(ctx context.Context, account int64) ([]gjagent.OperatingLabel, error) {
	return accessRows(ctx, d.db, d.statement(wsLabels), func(row *sql.Rows) (gjagent.OperatingLabel, error) {
		var v gjagent.OperatingLabel
		var role string
		err := row.Scan(&v.ID, &v.Name, &v.Description, &role)
		return v, err
	}, account)
}

// Each private entry replaces the corresponding shared name in one section.
// Never mutate a demo fixture or the shared layer the admin is editing.
func organizationForLabel(shared, private operatingLayer) *gjagent.OrganizationProfile {
	if len(shared.Values)+len(shared.Sections)+len(private.Values)+len(private.Sections) == 0 {
		return nil
	}
	out := &gjagent.OrganizationProfile{Summary: map[string]string{}, Sections: map[string][]gjagent.OrganizationEntry{}}
	maps.Copy(out.Summary, shared.Values)
	maps.Copy(out.Summary, private.Values)
	maps.Copy(out.Sections, shared.Sections)
	for key, entries := range private.Sections {
		merged := slices.Clone(shared.Sections[key])
		for _, entry := range entries {
			i := slices.IndexFunc(merged, func(e gjagent.OrganizationEntry) bool { return strings.EqualFold(e.Name, entry.Name) })
			if i < 0 {
				merged = append(merged, entry)
			} else {
				merged[i] = entry
			}
		}
		out.Sections[key] = merged
	}
	return out
}

// Resolve the member's own label, independently of any admin preview.
// A changed policy must be reauthorized, even when both labels use one role.
func activeLabel(ctx context.Context) (labelTarget, error) {
	scope := workspaceScope(ctx)
	if scope.label == "" {
		return labelTarget{}, nil
	}
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	if !ok || scope.membership != m.owner() || scope.operatingLabel == nil || !core.SourceAccessStillCurrent(ctx) {
		return labelTarget{}, errChatAccess
	}
	t, err := scope.operatingLabel(ctx)
	if err != nil {
		return labelTarget{}, fmt.Errorf("resolve access label: %w", err)
	}
	if t.key == "" || t.label.ID != scope.label {
		return labelTarget{}, errChatAccess
	}
	return t, nil
}

func labelMatches(ctx context.Context, key string) bool {
	if key == "" {
		return true // Unrestricted or pre-upgrade content.
	}
	t, err := activeLabel(ctx)
	return err == nil && t.key == key
}

// Apply before ordering and pagination so a previous label's messages
// cannot enter chat history or be fetched directly through a managed root.
func visibleLabelRows(ctx context.Context) gql.Predicate {
	t, err := activeLabel(ctx)
	if err != nil || t.key == "" {
		return gql.Eq("label_scope", "")
	}
	return gql.In("label_scope", []string{"", t.key})
}

func runLabelKey(ctx context.Context) string {
	if op, _ := ctx.Value(operatingKey{}).(*gjagent.OperatingContext); op != nil {
		return op.LabelKey
	}
	return ""
}

// A membership can be reassigned during a model call. Apply the same
// revocation check to live output as to the stored event stream.
func runWithLabelAccess(ctx context.Context, runner graphjinAgentRunner, req gjagent.Request) (gjagent.Response, error) {
	if req.Operating == nil || req.Operating.LabelKey == "" {
		return runner.Run(ctx, req)
	}
	if action := req.Observer; action != nil {
		req.Observer = func(event gjagent.ActionEvent) {
			if core.SourceAccessStillCurrent(ctx) {
				action(event)
			}
		}
	}
	if delta := req.OnAnswer; delta != nil {
		req.OnAnswer = func(text string, reset bool) {
			if core.SourceAccessStillCurrent(ctx) {
				delta(text, reset)
			}
		}
	}
	resp, err := runner.Run(ctx, req)
	if !core.SourceAccessStillCurrent(ctx) {
		return gjagent.Response{}, errChatAccess
	}
	return resp, err
}
