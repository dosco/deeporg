package serv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

const routeLegacyContext = "/api/v1/agent/context/legacy"

// Blank artifact scopes have no evidence of which label created them.
// Only an owner can classify them. Explicit publication grants are checked
// separately and never inferred from this predicate.
func artifactLabelMatches(ctx context.Context, key string) bool {
	if key == "" {
		return workspaceScope(ctx).label == ""
	}
	return labelMatches(ctx, key)
}

func artifactLabelRows(ctx context.Context) gql.Predicate {
	t, err := activeLabel(ctx)
	if err != nil {
		return gql.Eq("label_scope", "invalid")
	}
	return gql.Eq("label_scope", t.key)
}

type legacyItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Created  string `json:"created_at"`
	Revision int64  `json:"revision"`
}
type legacyView struct {
	Label          string       `json:"label"`
	AccessRevision string       `json:"access_revision"`
	Items          []legacyItem `json:"items"`
}
type legacyEdit struct {
	ID             string `json:"id"`
	Revision       int64  `json:"revision"`
	AccessRevision string `json:"access_revision"`
}

var legacyKinds = []string{artifactKindMemory, artifactKindSavedQuery, artifactKindWorkflow, artifactKindFragment, artifactKindAnnotation, artifactKindAgentProfile, artifactKindSkill}

// Count affected rows directly. After assignment the original predicate
// can no longer select the row and a name-derived ID may have changed.
var classifyLegacyItem = mustStoreRows(gql.Rows(colArtifacts).
	Where(gql.Match(colArtifacts.ID, "eq", gql.Param("v4")), gql.Match(colArtifacts.Kind, "eq", gql.Param("v5")),
		gql.Match(colArtifacts.OwnerID, "eq", gql.Param("v6")), gql.Match(colArtifacts.AccountID, "eq", gql.Param("v7")),
		gql.Match(colArtifacts.Revision, "eq", gql.Param("v8")), gql.Match(colArtifacts.LabelScope, "eq", ""),
		gql.Match(colArtifacts.Visibility, "eq", "user"), gql.Match(colArtifacts.ReadOnly, "eq", false)).
	Update(gql.Set(colArtifacts.ID, gql.Param("v1")), gql.Set(colArtifacts.LabelScope, gql.Param("v2")), gql.Set(colArtifacts.UpdatedAt, gql.Param("v3"))).
	UpdateExpr(gql.Set(colArtifacts.Revision, gql.Object(gql.Arg("add", gql.List(colArtifacts.Revision, 1))))))

func legacyOwner(ctx context.Context, owner string) gql.Predicate {
	return gql.And(gql.Eq("owner_id", owner), gql.Eq("account_id", workAccountID(ctx)), gql.Eq("label_scope", ""), gql.In("kind", legacyKinds), gql.Eq("visibility", "user"), gql.Eq("read_only", false))
}

func (s *graphjinService) legacyContext(ctx context.Context, cmd *legacyEdit) (legacyView, error) {
	t, err := activeLabel(ctx)
	owner, ok := artifactUserID(ctx)
	if err != nil || t.key == "" || !ok || isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		return legacyView{}, errChatAccess
	}
	filter := legacyOwner(ctx, owner)
	if cmd != nil {
		if cmd.ID == "" || cmd.Revision <= 0 || cmd.AccessRevision == "" || cmd.AccessRevision != workspaceScope(ctx).version {
			return legacyView{}, errOperatingConflict
		}
		row, e := s.rawArtifactRow(ctx, cmd.ID)
		if e != nil {
			return legacyView{}, e
		}
		kind := stringMapValue(row, "kind")
		if !matchesThreadOwner(row, owner, workAccountID(ctx)) || !slices.Contains(legacyKinds, kind) || stringMapValue(row, "label_scope") != "" || s.conf().artifactSourceReadOnly() || !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionUpdate) || s.checkArtifactKindWritable(kind) != nil {
			return legacyView{}, errChatAccess
		}
		if stringMapValue(row, "tier") == annotationTierApproved || stringMapValue(row, "status") == skillRecommended {
			return legacyView{}, errChatAccess
		}
		if !core.SourceAccessStillCurrent(ctx) {
			return legacyView{}, errChatAccess
		}
		id := cmd.ID
		if kind == artifactKindSavedQuery || kind == artifactKindWorkflow || kind == artifactKindFragment {
			id = scopedArtifactID(ctx, owner, kind, stringMapValue(row, "name"))
		}
		db, dialect, _, ok := s.artifactDB()
		if !ok {
			return legacyView{}, errChatAccess
		}
		result, e := s.internalStoreExec(ctx, db, dialect, classifyLegacyItem, id, t.key, storeNow(), cmd.ID, kind, owner, workAccountID(ctx), cmd.Revision)
		if e != nil {
			if id != cmd.ID {
				return legacyView{}, errOperatingConflict
			}
			return legacyView{}, e
		}
		if n, e := result.RowsAffected(); e != nil || n != 1 {
			return legacyView{}, errOperatingConflict
		}
		if e = s.bumpArtifactRevision(ctx, "artifacts"); e != nil {
			return legacyView{}, e
		}
		s.markArtifactChanged("legacy classification")
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("artifacts", "id revision name kind created_at tier status").Where(filter))
	if err != nil {
		return legacyView{}, err
	}
	v := legacyView{Label: t.label.Name, AccessRevision: workspaceScope(ctx).version, Items: []legacyItem{}}
	for _, row := range rows {
		if stringMapValue(row, "tier") == annotationTierApproved || stringMapValue(row, "status") == skillRecommended {
			continue
		}
		item := legacyItem{ID: stringMapValue(row, "id"), Kind: stringMapValue(row, "kind"), Revision: int64MapValue(row, "revision"), Created: stringMapValue(row, "created_at")}
		if item.Kind != artifactKindMemory && item.Kind != artifactKindAnnotation {
			item.Name = stringMapValue(row, "name")
		}
		v.Items = append(v.Items, item)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return legacyView{}, errChatAccess
	}
	return v, nil
}

func (h *HttpService) legacyHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(h, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := h.Load().(*graphjinService)
		if !consoleSameOrigin(r) {
			workspaceError(w, 403, "unavailable")
			return
		}
		var cmd *legacyEdit
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			cmd = &legacyEdit{}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			dec.DisallowUnknownFields()
			if dec.Decode(cmd) != nil || dec.Decode(new(any)) != io.EOF {
				workspaceError(w, 400, "invalid classification")
				return
			}
		default:
			workspaceError(w, 405, "use GET or POST")
			return
		}
		v, err := s.legacyContext(s.applyIdentityContext(r.Context()), cmd)
		if errors.Is(err, errOperatingConflict) {
			workspaceError(w, 409, "The item or access changed, or the name is already used. Refresh before assigning.")
			return
		}
		if err != nil {
			workspaceError(w, 403, "classification unavailable")
			return
		}
		writeJSONStatus(w, 200, v)
	}), ah)
}
