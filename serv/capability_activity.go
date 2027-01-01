package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// This is an allowlist of metadata. Never serialize a command, provider error,
// endpoint, tool arguments, conversation, response, or grant into the journal.
type capabilityEvent struct {
	At         string `json:"at"`
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	Account    string `json:"account,omitempty"`
	Actor      string `json:"actor,omitempty"`
	Bot        string `json:"bot,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Action     string `json:"action"`
	Outcome    string `json:"outcome"`
	Elapsed    int64  `json:"elapsed_ms,omitempty"`
	connection string
}

type connectorHealth struct {
	Status      string `json:"status"`
	Checked     string `json:"checked,omitempty"`
	LastSuccess string `json:"last_success,omitempty"`
}
type capabilityActivity struct {
	Events []capabilityEvent `json:"events"`
	Next   string            `json:"next,omitempty"`
}

var (
	ca                  = storecols.CapabilityActivity
	addCapabilityEvent  = mustStoreRows(insertColumns(ca.Table, ca.ID, ca.AccountID, ca.Actor, ca.CapabilityID, ca.Scope, ca.Connection, ca.Event))
	activityPage        = gql.Rows(ca).Where(gql.Match(ca.ID, "lt", gql.Param("v1"))).OrderBy(ca.ID.Desc()).Limit(101)
	setupActivity       = mustStoreRows(activityPage.Where(gql.Match(ca.Scope, "eq", "installation")).Select(ca.ID, ca.Event))
	accountActivityPage = activityPage.Where(gql.Match(ca.AccountID, "eq", gql.Param("v2")))
	accountActivity     = mustStoreRows(accountActivityPage.Select(ca.ID, ca.Event))
	personalActivity    = mustStoreRows(accountActivityPage.Where(gql.Match(ca.Actor, "eq", gql.Param("v3"))).Select(ca.ID, ca.Event))
	connectionActivity  = mustStoreRows(gql.Rows(ca).Where(gql.Match(ca.Connection, "eq", gql.Param("v1"))).OrderBy(ca.ID.Desc()).Limit(50).Select(ca.Event))
	errToolsChanged     = errors.New("connector tools changed")
	errSignInRequired   = errors.New("connector sign-in required")
)

func connectionKey(id, owner, revision string) string {
	return hashString(id + "/" + owner + "/" + revision)
}

func (st extensionStore) activityArgs(ctx context.Context, event capabilityEvent) ([]any, error) {
	now := time.Now().UTC()
	event.At = now.Format(time.RFC3339Nano)
	event.Account = workAccountID(ctx)
	event.Actor, _ = artifactUserID(ctx)
	if st.setup {
		event.Account = ""
	}
	if event.Outcome == "" {
		event.Outcome = "saved"
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%019d-%s", now.UnixNano(), taskRandomHex())
	return []any{key, event.Account, event.Actor, event.ID, event.Scope, event.connection, string(raw)}, nil
}

func (st extensionStore) recordActivity(ctx context.Context, db metadataExecer, event capabilityEvent) error {
	args, err := st.activityArgs(ctx, event)
	if err != nil {
		return err
	}
	if db == st.db {
		_, err = storeAutocommit(ctx, st.db, st.kind, st.stmt(addCapabilityEvent), args...)
	} else {
		_, err = st.stmt(addCapabilityEvent).Exec(ctx, db, args...)
	}
	return err
}

func healthOutcome(err error) string {
	switch {
	case err == nil:
		return "healthy"
	case errors.Is(err, errToolsChanged):
		return "tools_changed"
	case errors.Is(err, errSignInRequired):
		return "sign_in"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errSkillChanged):
		return "access_changed"
	default:
		return "unavailable"
	}
}

// Only actual provider requests reach this point. A replay of a checkpoint
// cannot create a second usage entry. Persist a bounded outcome on cancellation.
func (st extensionStore) observe(ctx context.Context, v extensionView, action, tool string, start time.Time, err error) error {
	// A timed-out request can also fail its final access check. Preserve
	// the actual cause, including a caller cancellation.
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	event := st.observation(ctx, v, action, tool, start, err)
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if recordErr := st.recordActivity(logCtx, st.db, event); recordErr != nil {
		return recordErr
	}
	if action == "call" && err == nil {
		st.service.observeConnector(ctx, v, st.botID, false)
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errSkillChanged) {
		st.notifyConnectionOwner(logCtx, v, event)
	}
	return nil
}

func (st extensionStore) observation(ctx context.Context, v extensionView, action, tool string, start time.Time, err error) capabilityEvent {
	return capabilityEvent{ID: v.ID, Scope: v.Scope, Action: action, Bot: st.botID, Tool: tool, Elapsed: time.Since(start).Milliseconds(), Outcome: healthOutcome(err), connection: connectionKey(v.ID, v.grantOwner(ctx, st), v.instance)}
}

func (st extensionStore) health(ctx context.Context, v extensionView, g connectorGrant) (*connectorHealth, error) {
	if v.Revision == "" {
		return nil, nil
	}
	events, err := accessRows(ctx, st.db, st.stmt(connectionActivity), func(rows *sql.Rows) (capabilityEvent, error) {
		var e capabilityEvent
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return e, err
		}
		err := json.Unmarshal([]byte(raw), &e)
		return e, err
	}, connectionKey(v.ID, v.grantOwner(ctx, st), v.instance))
	if err != nil {
		return nil, err
	}
	h := &connectorHealth{Status: "unchecked"}
	for _, e := range events {
		if e.Outcome == "cancelled" {
			continue
		}
		if e.Action != "call" && e.Action != "write" && e.Action != "check" && e.Action != "connect" && e.Action != "exchange" {
			continue
		}
		if h.Checked == "" {
			h.Checked, h.Status = e.At, e.Outcome
			if h.Status == "saved" {
				h.Status = "healthy"
			}
		}
		if (e.Action == "call" || e.Action == "write") && e.Outcome == "healthy" {
			h.LastSuccess = e.At
			break
		}
	}
	if v.Auth != "none" && !g.Token.Valid() && (g.Token == nil || g.Token.RefreshToken == "") {
		h.Status = "sign_in"
	}
	return h, nil
}

// Health probes perform discovery and compare saved specifications. They never
// call a tool, add a new tool or silently accept a changed contract.
func (st extensionStore) probe(ctx context.Context, c *http.Client, v *extensionView, g connectorGrant) error {
	if !st.connectionCurrent(ctx, *v, false) {
		return errSkillChanged
	}
	if err := st.refresh(ctx, c, v, &g); err != nil {
		return err
	}
	client, catalog, err := openConnector(ctx, c, *v, g)
	if err != nil {
		return err
	}
	defer client.Close()
	if !st.connectionCurrent(ctx, *v, false) {
		return errSkillChanged
	}
	for _, saved := range g.Catalog {
		if slices.Contains(v.Tools, saved.Name) && !slices.ContainsFunc(catalog, func(t connectorTool) bool { return reflect.DeepEqual(t, saved) }) {
			return errToolsChanged
		}
	}
	if len(catalog) == 0 {
		return errToolsChanged
	}
	return nil
}

func (st extensionStore) activity(ctx context.Context, defs []extensionView, admin bool, before string) (capabilityActivity, error) {
	out := capabilityActivity{Events: []capabilityEvent{}}
	if before == "" {
		before = "9"
	}
	actor, _ := artifactUserID(ctx)
	doc, args := personalActivity, []any{before, workAccountID(ctx), actor}
	if st.setup {
		doc, args = setupActivity, args[:1]
	} else if admin {
		doc, args = accountActivity, args[:2]
	}
	rows, err := st.stmt(doc).Query(ctx, st.db, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	allowed := map[string]bool{}
	for _, v := range defs {
		if v.allows(workspaceScope(ctx).label) || admin && v.Scope == "account" || st.setup {
			allowed[v.ID] = true
		}
	}
	var cursor string
	for i := 0; rows.Next(); i++ {
		if i == 100 {
			out.Next = cursor
			break
		}
		var raw string
		var e capabilityEvent
		if rows.Scan(&cursor, &raw) != nil || json.Unmarshal([]byte(raw), &e) != nil {
			return out, errConnector
		}
		if st.setup {
			// Installation oversight never exposes private conversation identifiers.
			if e.Account != "" {
				e.Bot = ""
				e.Actor = ""
			}
		} else {
			if e.Scope == "personal" && e.Actor != actor {
				continue
			}
			if !allowed[e.ID] {
				continue
			}
		}
		out.Events = append(out.Events, e)
	}
	if !core.SourceAccessStillCurrent(ctx) {
		return out, errConnector
	}
	return out, rows.Err()
}
