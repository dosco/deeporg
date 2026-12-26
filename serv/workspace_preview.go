package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/dosco/graphjin/auth/v3"
)

type workspacePreviewGroup struct {
	Resource      string `json:"resource"`
	LegacyAccount string `json:"legacy_account"`
	LegacyOwner   string `json:"legacy_owner"`
	AccountID     string `json:"account_id,omitempty"`
	UserID        string `json:"user_id,omitempty"`
	Status        string `json:"status"`
	Records       int64  `json:"records"`
}

type workspacePreview struct {
	Deferred  map[string]int64        `json:"deferred"`
	Groups    []workspacePreviewGroup `json:"groups"`
	Totals    map[string]int64        `json:"totals"`
	Truncated bool                    `json:"truncated"`
}

func (d *workspaceDirectory) migrationPreview(ctx context.Context, enabled []string) (workspacePreview, error) {
	out := workspacePreview{
		Groups:   []workspacePreviewGroup{},
		Deferred: map[string]int64{},
		Totals:   map[string]int64{"mapped": 0, "unresolved": 0, "ambiguous": 0},
	}
	const sampleLimit = 500
	scopes, err := d.db.QueryContext(ctx, d.bind(`SELECT a.id, a.scope_alias, u.id, u.legacy_owner
		FROM {accounts} a LEFT JOIN {members} m ON a.id = m.account_id
		LEFT JOIN {users} u ON m.user_id = u.id WHERE a.legacy = 1`))
	if err != nil {
		return out, err
	}
	type reference struct{ account, owner string }
	type mapping struct {
		count int
		user  int64
	}
	accounts := map[string]int64{}
	users := map[reference]mapping{}
	for scopes.Next() {
		var account int64
		var scope string
		var user *int64
		var owner *string
		if err := scopes.Scan(&account, &scope, &user, &owner); err != nil {
			scopes.Close() //nolint:errcheck
			return out, err
		}
		accounts[scope] = account
		if user != nil && owner != nil {
			ref := reference{scope, *owner}
			entry := users[ref]
			entry.count++
			entry.user = *user
			users[ref] = entry
		}
	}
	scopes.Close() //nolint:errcheck
	if err := scopes.Err(); err != nil {
		return out, err
	}
	add := func(resource, scope, owner string, records int64) {
		if managedWorkspaceScope(scope) {
			return
		}
		g := workspacePreviewGroup{Resource: resource, Records: records, Status: "unresolved", LegacyOwner: safeArtifactIdentity(owner, false), LegacyAccount: "Default account"}
		if scope != "" {
			g.LegacyAccount = safeArtifactIdentity(scope, false)
		}
		if id, known := accounts[scope]; known {
			g.AccountID = strconv.FormatInt(id, 10)
			entry := users[reference{scope, owner}]
			switch {
			case entry.count > 1:
				g.Status = "ambiguous"
			case entry.count == 1:
				g.Status = "mapped"
				g.UserID = strconv.FormatInt(entry.user, 10)
			}
		}
		out.Totals[g.Status] += records
		if len(out.Groups) < sampleLimit {
			out.Groups = append(out.Groups, g)
		} else {
			out.Truncated = true
		}
	}
	for _, table := range enabled {
		switch table {
		case "threads", "messages", "runs", "notifications", "tasks", "task_entries", "watches", "watch_events", "artifacts", "approvals", "agent_usage", "run_events":
			query := `SELECT account_id, owner_id, COUNT(*) FROM ` + d.table(table) +
				` GROUP BY account_id, owner_id ORDER BY account_id, owner_id`
			if table == "run_events" {
				query = `SELECT r.account_id, r.owner_id, COUNT(*) FROM ` + d.table(table) + " e LEFT JOIN " +
					d.table("runs") + ` r ON r.id = e.run_id GROUP BY r.account_id, r.owner_id ORDER BY r.account_id, r.owner_id`
			}
			rows, err := d.db.QueryContext(ctx, query)
			if err != nil {
				return out, err
			}
			for rows.Next() {
				var scope, owner *string
				var n int64
				if err := rows.Scan(&scope, &owner, &n); err != nil {
					rows.Close() //nolint:errcheck
					return out, err
				}
				var scopeText, ownerText string
				if scope != nil {
					scopeText = *scope
				}
				if owner != nil {
					ownerText = *owner
				}
				add(table, scopeText, ownerText, n)
			}
			rows.Close() //nolint:errcheck
			if err := rows.Err(); err != nil {
				return out, err
			}
		case "personal_metrics", "metric_contributions", "metric_publications", "workflow_receipts", "review_rules", "work_metrics":
			// These keys include hashes of legacy identity and other fields.
			// Count them separately rather than inferring an owner from a hash.
			var count int64
			if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+d.table(table)).Scan(&count); err != nil {
				return out, err
			}
			out.Deferred[table] = count
		case "human_reviews":
			rows, err := d.db.QueryContext(ctx, `SELECT document FROM `+d.table(table)+` ORDER BY id`)
			if err != nil {
				return out, err
			}
			index := map[reference]int{}
			type reviewGroupCount struct {
				ref   reference
				count int64
			}
			var groups []reviewGroupCount
			for rows.Next() {
				var document string
				if err := rows.Scan(&document); err != nil {
					rows.Close() //nolint:errcheck
					return out, err
				}
				var review struct{ Account, Owner string }
				// An unreadable record is counted as unresolved.
				if json.Unmarshal([]byte(document), &review) != nil {
					review.Account, review.Owner = "", ""
				}
				ref := reference{review.Account, review.Owner}
				i, exists := index[ref]
				if !exists {
					i = len(groups)
					index[ref] = i
					groups = append(groups, reviewGroupCount{ref: ref})
				}
				groups[i].count++
			}
			rows.Close() //nolint:errcheck
			if err := rows.Err(); err != nil {
				return out, err
			}
			for _, group := range groups {
				add(table, group.ref.account, group.ref.owner, group.count)
			}
		}
	}
	return out, nil
}

func (s1 *HttpService) workspacePreviewHTTP(ah auth.HandlerFunc) http.Handler {
	return apiV1Handler(s1, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		s := s1.Load().(*graphjinService)
		ctx := s.applyIdentityContext(r.Context())
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// The preview reads the existing directory. Opening it never provisions
		// users, accounts or memberships.
		_, verified, err := s.workspacePrincipal(ctx)
		if err != nil {
			workspaceError(w, http.StatusServiceUnavailable, "sign-in could not be verified")
			return
		}
		if !verified || !s.callerIsAdmin(ctx) {
			workspaceError(w, http.StatusForbidden, "migration preview requires an installation admin")
			return
		}
		preview, err := s.workspaceDirectory.migrationPreview(ctx, s.storeTableNames())
		if err != nil {
			if s.log != nil {
				s.log.Warnf("identity migration preview: %v", err)
			}
			workspaceError(w, http.StatusServiceUnavailable, "the migration preview could not be calculated")
			return
		}
		writeJSONStatus(w, http.StatusOK, preview)
	}), ah)
}
