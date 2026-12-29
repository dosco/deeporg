package serv

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"time"
)

// Look up only setup admins. The paginated people list can omit a newer
// administrator on large installations.
var connectorSetupAdmins = mustStoreDocument(authByKind.Where(authCols.LookupKey.EqParam("v2")).
	Select(authCols.ID).OrderBy(authCols.CreatedAt.Asc(), authCols.ID.Asc()))

// A connection belongs to a credential scope, independently of who published
// its definition or attempted the call. Never address a shared alert to the
// caller just because they could use the connector.
func (st extensionStore) connectionRecipient(ctx context.Context, v extensionView) (owner, account string) {
	account = workAccountID(ctx)
	switch v.CredentialScope {
	case "", "personal":
		owner, _ = artifactUserID(ctx)
	case "account":
		id, err := strconv.ParseInt(account, 10, 64)
		if err != nil || st.directory == nil {
			return "", ""
		}
		// Most failures need one grant lookup, even on a large account.
		if v.contact != "" {
			grant, err := st.directory.grant(ctx, v.contact, account)
			if err == nil && grant.member.Role == "admin" {
				if grant.principal.localID == "" {
					return v.contact, account
				}
				if person, err := st.service.grantLogin(ctx, grant); err == nil && person != nil {
					return v.contact, account
				}
			}
		}
		members, err := st.directory.members(ctx, id)
		if err != nil {
			return "", ""
		}
		for _, m := range members {
			if m.Role != "admin" {
				continue
			}
			if m.localID != "" {
				if person, _, err := st.service.localWorkLogin(ctx, m.ID, account); err != nil || person == nil {
					continue
				}
			}
			return m.ID, account
		}
	case "installation":
		// Setup has no account of its own. Deliver a server-only notice to
		// one existing Inbox of a current setup admin. Do not create a grant.
		account = ""
		if st.service.accounts == nil {
			return "", ""
		}
		store := st.service.accounts.store
		ids, err := accessRows(ctx, store.db, store.statement(connectorSetupAdmins), func(row *sql.Rows) (string, error) {
			var id string
			err := row.Scan(&id)
			return id, err
		}, accountKind, accountRoleAdmin)
		if err != nil {
			return "", ""
		}
		for _, id := range ids {
			a, err := st.service.accounts.current(ctx, id)
			if err != nil || a == nil || a.Disabled || a.Role != accountRoleAdmin {
				continue
			}
			p := st.service.localPrincipal(a)
			if owner != "" && p.key != v.contact {
				continue
			}
			if st.directory == nil {
				owner = a.ID
				if p.key == v.contact {
					break
				}
				continue
			}
			p.id, err = st.directory.user(ctx, p.key)
			if err != nil {
				continue
			}
			memberships, err := st.directory.memberships(ctx, p)
			if err != nil || len(memberships) == 0 {
				continue
			}
			for _, m := range memberships {
				accountCtx := st.service.workspaceContext(ctx, p, m)
				if !st.service.nativeSystemRootAccess(accountCtx, notificationsRootTable, systemActionRead) {
					continue
				}
				if p.key == v.contact {
					return m.owner(), m.account()
				}
				owner, account = m.owner(), m.account()
				break
			}
		}
	}
	return owner, account
}

func (st extensionStore) notifyConnectionOwner(ctx context.Context, v extensionView, event capabilityEvent) {
	if !st.service.notificationsEnabled() {
		return
	}
	// A late failure from an old grant must not page its former owner.
	if v.Revision != "" && !st.connectionCurrent(ctx, v, event.Action != "check") {
		return
	}
	owner, account := st.connectionRecipient(ctx, v)
	if owner == "" {
		return
	}
	link := "/user/bots?extensions=1"
	if v.CredentialScope == "installation" {
		link = "/admin/setup?extensions=1"
	}
	body := "The provider did not confirm a request. Check the connection and verify any changes before retrying."
	switch event.Outcome {
	case "sign_in":
		body = "Sign in again and review the tools this connection can use."
	case "tools_changed":
		body = "The provider changed its tools. Reconnect and review the tool selection."
	case "timeout":
		body = "The provider timed out. Check its status and verify any changes before retrying."
	}
	st.service.notify(ctx, notification{
		OwnerID: owner, AccountID: account, Kind: "connector_issue", Severity: notificationSeverityWarning,
		Title: v.Name + " needs attention", Body: body, RefKind: "connector", RefID: v.ID,
		Link:      link + "&connector=" + url.QueryEscape(v.ID),
		DedupeKey: "connector_issue:" + event.connection + ":" + event.Outcome + ":" + time.Now().UTC().Format(time.DateOnly),
	})
}
