package serv

import (
	"net/http"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
)

type workspaceSourceMember struct {
	User          int64  `json:"user_id,string"`
	Membership    string `json:"membership_id"`
	Profile       string `json:"profile"`
	WriteEligible bool   `json:"write_eligible"`
	IdentityRole  bool   `json:"verified_identity_role,omitempty"`
}

// This lists eligible source grants from one roster page. Data role and
// current row conditions can further restrict every listed member.
func (s *graphjinService) workspaceSourceAccessPage(w http.ResponseWriter, r *http.Request, admin workspaceAdministration, name string, policy workspacePolicy, members []workspaceMember, next string) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "private, no-store")
	conf := s.conf()
	source, ok := conf.Core.SourceByName(name)
	ceiling := sourceLimit(policy.SourceCeiling, name)
	if !ok || source.Name != name || ceiling == workspaceSourceExcluded {
		workspaceError(w, http.StatusNotFound, "source is unavailable")
		return
	}
	config, err := s.workspaceAccessConfigRevision(ctx)
	if err != nil {
		writeWorkspaceAccessError(w, err, "source access could not be verified")
		return
	}
	revision := hashString(strconv.FormatInt(admin.account, 10) + "\x00" + strconv.FormatInt(admin.user, 10) + "\x00" +
		policy.Version + "\x00" + config + "\x00" + name)
	values := r.URL.Query()
	if (values.Get("after_user") != "" || values.Has("revision")) && values.Get("revision") != revision {
		workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		return
	}
	rows := []workspaceSourceMember{}
	profiles := workspaceProfilesByID(policy)
	for _, member := range members {
		label := profiles[policy.Assignments[member.ID]]
		limit := min(ceiling, sourceLimit(label.Sources, name))
		if limit != workspaceSourceExcluded && s.validAccessRole(label.Role) {
			rows = append(rows, workspaceSourceMember{
				User: member.UserID, Membership: member.ID, Profile: label.Name,
				WriteEligible: limit == workspaceSourceWriteEligible && !source.ReadOnly,
				IdentityRole:  label.Role == workspaceIdentityRole,
			})
		}
	}
	head, err := s.workspaceDirectory.accessHeader(ctx, s.workspaceDirectory.db, admin.account)
	if err != nil {
		workspaceError(w, http.StatusServiceUnavailable, "source access could not be verified")
		return
	}
	if head.version != policy.Version || conf != s.conf() || !admin.installation && !core.SourceAccessStillCurrent(ctx) {
		workspaceError(w, http.StatusConflict, errWorkspacePolicyConflict.Error())
		return
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{"members": rows, "next_after_user": next, "revision": revision})
}
