package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Recommendations expose a definition only to reviewers in the author's
// account. The review version covers every field, including the target.
// Publishing transfers the immutable definition to account management.
var recommendedExtensions = gql.Rows(cc).Where(
	gql.Match(cc.ReviewAccount, "eq", gql.Param("v1")), gql.Match(cc.Status, "eq", skillRecommended))
var extensionReview = mustStoreRows(recommendedExtensions.Where(gql.Match(cc.ID, "eq", gql.Param("v2"))).Select(cc.Definition, cc.Version, cc.Author))
var extensionReviews = mustStoreRows(recommendedExtensions.Where(gql.Match(cc.ID, "gt", gql.Param("v2"))).OrderBy(cc.ID.Asc()).Limit(100).Select(cc.ID, cc.Definition, cc.Version, cc.Author))
var changeExtension = mustStoreRows(gql.Rows(cc).Where(
	gql.Match(cc.ID, "eq", gql.Param("v8")), gql.Match(cc.Version, "eq", gql.Param("v9")), gql.Match(cc.Scope, "eq", gql.Param("v10"))).
	Update(rowParams(cc.Scope, cc.NameKey, cc.Status, cc.ReviewAccount, cc.ApprovedBy, cc.Version, cc.Definition)...))

func (st extensionStore) reviews(ctx context.Context, d *workspaceDirectory) ([]extensionView, error) {
	// Page past retired authors so their rows cannot hide newer requests.
	var out []extensionView
	active := make(map[string]bool)
	after := ""
	for len(out) < 100 {
		page, err := accessRows(ctx, st.db, st.stmt(extensionReviews), func(row *sql.Rows) (extensionView, error) {
			v := extensionView{Status: skillRecommended, Scope: "personal"}
			var raw string
			if err := row.Scan(&v.ID, &raw, &v.Version, &v.Author); err != nil {
				return v, err
			}
			err := json.Unmarshal([]byte(raw), &v.extensionDefinition)
			return v, err
		}, workAccountID(ctx), after)
		if err != nil {
			return nil, err
		}
		for _, v := range page {
			if _, checked := active[v.Author]; !checked {
				_, err := d.grant(ctx, v.Author, workAccountID(ctx))
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				active[v.Author] = err == nil
			}
			if active[v.Author] {
				out = append(out, v)
				if len(out) == 100 {
					return out, nil
				}
			}
		}
		if len(page) < 100 {
			break
		}
		after = page[len(page)-1].ID
	}
	return out, nil
}

func (s *graphjinService) reviewExtension(ctx context.Context, st extensionStore, in extensionCommand, dir extensionDirectory) error {
	m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	d := s.workspaceDirectory
	if !ok || d == nil || st.setup {
		return errSkillPublisher
	}
	if strings.HasPrefix(in.ID, artifactKindAgentProfile+":") {
		rev, err := strconv.ParseInt(in.Version, 10, 64)
		if err != nil {
			return errSkillChanged
		}
		change := skillPublicationChange{ID: in.ID, Revision: rev, Action: in.Action}
		if in.Action == "publish" {
			if in.Audience == "labels" {
				for _, label := range in.LabelIDs {
					if label == "" {
						return errSkillAudience
					}
					change.Audiences = append(change.Audiences, skillAudience{AccountID: m.ID, LabelID: label, Revision: in.AccessRevision})
				}
			} else if in.Audience == "all" && len(in.LabelIDs) == 0 {
				change.Audiences = []skillAudience{{AccountID: m.ID}}
			} else {
				return errSkillAudience
			}
		}
		return s.changeArtifactPublication(ctx, m, s.installationAdmin(ctx), artifactKindAgentProfile, change)
	}
	review := in.Action == "publish" || in.Action == "decline"
	rows := dir.Extensions
	if review {
		if !slices.Contains(dir.Editable, "account") {
			return errSkillPublisher
		}
		var raw string
		v := extensionView{ID: in.ID, Scope: "personal", Status: skillRecommended}
		if err := st.stmt(extensionReview).Row(ctx, st.db, m.account(), in.ID).Scan(&raw, &v.Version, &v.Author); err != nil || json.Unmarshal([]byte(raw), &v.extensionDefinition) != nil {
			return errSkillChanged
		}
		rows = []extensionView{v}
	}
	i := slices.IndexFunc(rows, func(v extensionView) bool { return v.ID == in.ID && v.Version == in.Version && v.Scope == "personal" })
	if i < 0 {
		return errSkillChanged
	}
	v := rows[i]
	if !s.extensionWritable(v.Kind) {
		return errSkillPublisher
	}
	mine := !review || v.Author == m.owner()
	status, _, by, err := skillPublicationState(in.Action, mine, slices.Contains(dir.Editable, "account"), v.Status, annotationTierObserved, m.owner())
	if err != nil {
		return err
	}
	owner := m.owner()
	if review {
		owner = v.Author
	}
	scope := "member:" + hashString(m.account()+"\x00"+owner)
	next, queue := scope, ""
	if status == skillRecommended {
		queue = m.account()
	}
	if in.Action == "publish" {
		next = extensionStorageScope(ctx, "account")
		v.Scope = "account"
		if err := v.setPolicy(in); err != nil {
			return err
		}
		if v.Kind == "mcp" && dir.Defaults.PersonalMode == "shared" && v.CredentialScope == "" {
			return errSkillAudience
		}
	}
	if st.audit != nil {
		st.audit.Scope = v.Scope
	}
	err = st.change(ctx, func(tx *sql.Tx) error {
		if in.Action == "publish" {
			current, err := st.definitionsAt(ctx, tx)
			if err != nil || !canAddExtension(current, "account", v.extensionDefinition) {
				return errSkillChanged
			}
		}
		if review {
			mid, ok := positiveWorkspaceID(owner)
			var active int
			if !ok || d.statement(privateCurrentAdmin).Row(ctx, tx, mid, m.ID).Scan(&active) != nil {
				return errSkillChanged
			}
		}
		raw, err := json.Marshal(v.extensionDefinition)
		if err != nil {
			return err
		}
		version := taskRandomHex()
		res, err := st.stmt(changeExtension).Exec(ctx, tx, next, hashString(next+v.key()), status, queue, by, version, string(raw), v.ID, v.Version, scope)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errSkillChanged
		}
		if in.Action == "publish" {
			published := v
			published.Version = version
			if err := st.initialLimit(ctx, tx, published, in); err != nil {
				return err
			}
			if err := st.writeAudience(ctx, tx, published, in.AccessRevision); err != nil {
				return err
			}
		}
		// A selected connector can now be pinned by people other than
		// its author. No private grant follows it into shared management.
		if in.Action == "publish" && v.Kind == "mcp" {
			_, err = st.stmt(clearConnectorGrants).Exec(ctx, tx, v.ID)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if in.Action == "publish" {
		s.extensionsChanged(ctx, "account")
	} else {
		s.consoleChanged(ctx, "extension-reviews", m.account(), "")
		s.consoleChanged(ctx, "extensions", m.account(), owner)
	}
	return nil
}
