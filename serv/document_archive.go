package serv

import (
	"context"
	"errors"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Only the private store compiler can enumerate archived heads. Read no
// content until the immutable owner, account and scope have been checked.
var archivedDocumentHeads = mustStoreRows(gql.Rows(docCols).Where(
	gql.Match(docCols.AccountID, "eq", gql.Param("v1")),
	gql.Match(docCols.OwnerID, "eq", gql.Param("v2")),
	gql.Match(docCols.ScopeKey, "eq", gql.Param("v3")),
	gql.Match(docCols.Archived, "eq", gql.Param("v4")),
	gql.Match(docCols.ID, "gt", gql.Param("v5")),
).Select(docCols.ID, docCols.Revision, docCols.UpdatedAt).OrderBy(docCols.ID.Asc()).Limit(51))

var archivedDocumentHead = mustStoreRows(gql.Rows(docCols).Where(
	gql.Match(docCols.AccountID, "eq", gql.Param("v1")),
	gql.Match(docCols.OwnerID, "eq", gql.Param("v2")),
	gql.Match(docCols.ScopeKey, "eq", gql.Param("v3")),
	gql.Match(docCols.Archived, "eq", gql.Param("v4")),
	gql.Match(docCols.ID, "eq", gql.Param("v5")),
).Select(docCols.Revision, docCols.AccessVersion))

var errDocumentInUse = errors.New("Remove sharing, schedules and maintenance before archiving this document.")

func (s *graphjinService) documentArchive(ctx context.Context, ns string, c documentCommand) (any, error) {
	db, kind, _, ok := s.artifactDB()
	if !ok || isAgentCaller(ctx) || !s.documentAllowed(ctx, systemActionRead) {
		return nil, errDocumentAccess
	}
	ctx = core.WithoutDataCache(ctx)
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	owner, _ := artifactUserID(ctx)
	account, scope := workAccountID(ctx), s.documentScope(ctx, ns)
	if c.Action == "archived" {
		rows, err := storeStatement(kind, schema, archivedDocumentHeads).Query(ctx, db, account, owner, scope, true, c.ID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var heads []map[string]any
		var next string
		for rows.Next() {
			var id, updated string
			var revision int64
			if err := rows.Scan(&id, &revision, &updated); err != nil {
				return nil, err
			}
			if len(heads) == 50 {
				next = stringMapValue(heads[49], "id")
				break
			}
			heads = append(heads, map[string]any{"id": id, "revision": revision, "updated_at": updated})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		list, err := s.summarizeHeads(ctx, heads)
		return map[string]any{"documents": list, "next": next}, err
	}
	if c.ID == "" || c.Revision < 1 || !s.documentAllowed(ctx, systemActionDelete) || !s.documentAllowed(ctx, systemActionUpdate) {
		return nil, errDocumentAccess
	}
	var version, scheduleVersion string
	switch c.Action {
	case "archive":
		a, head, err := s.documentAccessFor(ctx, ns, c.ID)
		if err != nil || a.Role != docOwner {
			return nil, errDocumentAccess
		}
		if head != c.Revision {
			return nil, errDocumentConflict
		}
		scheduleVersion, version = a.scheduleVersion, a.version
		audience, err := s.documentAudience(ctx, c.ID, owner, version)
		if err != nil {
			return nil, err
		}
		if len(audience.Recipients) > 0 {
			return nil, errDocumentInUse
		}
		if s.watchesEnabled() {
			watches, err := s.internalStoreAllRows(ctx, s.storeQuery("watches", "id delivery_json").Where(workOwnerScope(ctx, owner)))
			if err != nil {
				return nil, err
			}
			for _, w := range watches {
				if report := watchDocumentReport(w); report != nil && report.ID == c.ID {
					return nil, errDocumentInUse
				}
			}
		}
	case "unarchive":
		var revision int64
		if err := storeStatement(kind, schema, archivedDocumentHead).Row(ctx, db, account, owner, scope, true, c.ID).Scan(&revision, &version); err != nil {
			return nil, errDocumentAccess
		}
		if revision != c.Revision {
			return nil, errDocumentConflict
		}
	default:
		return nil, errDocumentAccess
	}
	// Check the current reader's full evidence chain, including earlier revisions.
	rows, err := s.internalStoreRows(ctx, s.storeQuery("document_revisions", "id body evidence dependencies").Where(gql.Eq("id", documentRevisionKey(c.ID, c.Revision))).Limit(1))
	if err != nil || len(rows) != 1 {
		return nil, errDocumentAccess
	}
	view, err := s.decodeDocumentRevision(ctx, rows[0])
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return nil, errDocumentAccess
	}
	if c.Action == "archive" && view.maintenance != nil {
		return nil, errDocumentInUse
	}
	q := s.storeQuery("documents", "id").ByID(gql.Bind(c.ID)).Require(
		gql.Eq("account_id", account), gql.Eq("owner_id", owner), gql.Eq("scope_key", scope),
		gql.Eq("revision", c.Revision), gql.Eq("access_version", version))
	if c.Action == "archive" {
		// Retire frozen section releases in the same owned transaction as
		// the archive. A schedule edit still conflicts with this change.
		nextVersion := taskRandomHex()
		fence := q.As("retire_releases").Require(gql.Eq("schedule_version", scheduleVersion)).
			Update(map[string]any{"access_version": nextVersion})
		archive := s.storeQuery("documents", "id").As("archive_document").ByID(gql.Bind(c.ID)).
			Require(gql.Eq("account_id", account), gql.Eq("owner_id", owner), gql.Eq("access_version", nextVersion)).Delete()
		_, err = s.internalStoreResult(ctx, gql.ChangeSet(fence, archive))
	} else {
		_, err = s.internalStoreResult(ctx, q.Restore())
	}
	if err != nil {
		if errors.Is(err, core.ErrMatchCount) {
			return nil, errDocumentConflict
		}
		return nil, err
	}
	return c.DocumentRef, nil
}
