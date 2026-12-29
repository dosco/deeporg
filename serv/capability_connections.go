package serv

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Administrators manage opaque references to grants. No catalog, ciphertext,
// token or raw grant revision is included in the administrative directory.
type capabilityConnection struct {
	Owner   string `json:"owner"`
	Stamp   string `json:"stamp"`
	Account string `json:"account,omitempty"`
	Member  string `json:"member,omitempty"`
}
type capabilityConnections struct {
	Connections []capabilityConnection `json:"connections"`
	Next        string                 `json:"next,omitempty"`
}

var (
	grantsPage         = connectorGrants.Where(gql.Match(cg.Owner, "gt", gql.Param("v2"))).OrderBy(cg.Owner.Asc()).Limit(101)
	allGrantsPage      = mustStoreRows(grantsPage.Select(cg.Owner, cg.Revision, cg.AccountID, cg.MemberID))
	accountGrantsPage  = mustStoreRows(grantsPage.Where(gql.Match(cg.AccountID, "eq", gql.Param("v3"))).Select(cg.Owner, cg.Revision, cg.AccountID, cg.MemberID))
	accountGrantsClear = mustStoreRows(connectorGrants.Where(gql.Match(cg.AccountID, "eq", gql.Param("v2"))).Delete())
	removeLegacyGrant  = mustStoreRows(ownerGrant.Where(gql.Match(cg.AccountID, "eq", gql.Param("v3"))).Delete())
	grantReference     = mustStoreRows(ownerGrant.Select(cg.Revision, cg.AccountID))
)

func scanConnection(id string) func(*sql.Rows) (capabilityConnection, error) {
	return func(rows *sql.Rows) (capabilityConnection, error) {
		var item capabilityConnection
		var revision string
		err := rows.Scan(&item.Owner, &revision, &item.Account, &item.Member)
		item.Stamp = connectionKey(id, item.Owner, revision)
		return item, err
	}
}

// Older grants have only a hashed owner. Match it against this account's
// immutable memberships before including it in a page or revoking it. Never
// expose a foreign owner as the page cursor. Saving a grant fills its scope.
func (st extensionStore) legacyOwners(ctx context.Context, db accessQueryer, v extensionView) (map[string]string, error) {
	account := workAccountID(ctx)
	owners := map[string]string{}
	if v.CredentialScope == "account" {
		owners[v.grantOwner(ctx, st)] = ""
	} else if m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok && st.directory != nil {
		members, err := st.directory.membersFrom(ctx, db, m.ID)
		if err != nil {
			return nil, err
		}
		for _, member := range members {
			owners[hashString(account+"\x00"+member.ID)] = member.ID
		}
	}
	return owners, nil
}

func (st extensionStore) legacyConnections(ctx context.Context, db accessQueryer, v extensionView, after string) ([]capabilityConnection, error) {
	var owners map[string]string
	var out []capabilityConnection
	for len(out) < 101 {
		rows, err := accessRows(ctx, db, st.stmt(accountGrantsPage), scanConnection(v.ID), v.ID, after, "")
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		if owners == nil {
			owners, err = st.legacyOwners(ctx, db, v)
			if err != nil {
				return nil, err
			}
		}
		for _, row := range rows {
			if member, ok := owners[row.Owner]; ok {
				row.Member, row.Account = member, workAccountID(ctx)
				out = append(out, row)
			}
			after = row.Owner
		}
		if len(rows) < 101 {
			break
		}
	}
	return out, nil
}

func (st extensionStore) connections(ctx context.Context, v extensionView, after string) (capabilityConnections, error) {
	doc, args := allGrantsPage, []any{v.ID, after}
	if !st.setup && v.Scope == "installation" {
		doc = accountGrantsPage
		args = append(args, workAccountID(ctx))
	}
	var result capabilityConnections
	rows, err := accessRows(ctx, st.db, st.stmt(doc), scanConnection(v.ID), args...)
	if err == nil && !st.setup && v.Scope == "installation" {
		older, e := st.legacyConnections(ctx, st.db, v, after)
		if e != nil {
			return result, e
		}
		rows = append(rows, older...)
		slices.SortFunc(rows, func(a, b capabilityConnection) int { return strings.Compare(a.Owner, b.Owner) })
	}
	if err != nil || !core.SourceAccessStillCurrent(ctx) {
		return result, errConnector
	}
	if len(rows) > 100 {
		rows = rows[:100]
		result.Next = rows[99].Owner
	}
	result.Connections = rows
	return result, nil
}

func (st extensionStore) revoke(ctx context.Context, v extensionView, in extensionCommand) error {
	return st.change(ctx, func(tx *sql.Tx) error {
		if err := st.lockDefinition(ctx, tx, v); err != nil {
			return err
		}
		local := !st.setup && v.Scope == "installation"
		if in.Action == "revoke_all" {
			// Rotate the rule version to invalidate in-flight sign-in continuations.
			if v.Rule == nil || v.Rule.Version != in.RuleVersion {
				return errSkillChanged
			}
			if err := st.putRule(ctx, tx, v.ID, *v.Rule); err != nil {
				return err
			}
			if local {
				after := ""
				for {
					rows, err := st.legacyConnections(ctx, tx, v, after)
					if err != nil {
						return err
					}
					for _, row := range rows {
						if _, err := st.stmt(removeLegacyGrant).Exec(ctx, tx, v.ID, row.Owner, ""); err != nil {
							return err
						}
						after = row.Owner
					}
					if len(rows) < 101 {
						break
					}
				}
				_, err := st.stmt(accountGrantsClear).Exec(ctx, tx, v.ID, workAccountID(ctx))
				return err
			}
			_, err := st.stmt(clearConnectorGrants).Exec(ctx, tx, v.ID)
			return err
		}
		var revision, account string
		err := st.stmt(grantReference).Row(ctx, tx, v.ID, in.Owner).Scan(&revision, &account)
		if err != nil || in.Stamp != connectionKey(v.ID, in.Owner, revision) {
			return errSkillChanged
		}
		if local && account == "" {
			owners, err := st.legacyOwners(ctx, tx, v)
			if _, ok := owners[in.Owner]; err != nil || !ok {
				return errSkillChanged
			}
		} else if local && account != workAccountID(ctx) {
			return errSkillChanged
		}
		res, err := st.stmt(removeConnectorGrant).Exec(ctx, tx, v.ID, in.Owner, revision)
		if err != nil {
			return err
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errSkillChanged
		}
		return nil
	})
}
