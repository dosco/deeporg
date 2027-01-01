package serv

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
)

type PermissionWorkflowConfig struct {
	TeamReports    bool `mapstructure:"team_reports" json:"team_reports" jsonschema:"default=false"`
	ReportSections bool `mapstructure:"report_sections" json:"report_sections" jsonschema:"default=false"`
	BotChecks      bool `mapstructure:"bot_checks" json:"bot_checks" jsonschema:"default=false"`
}

// encoding/json accepts repeated keys and case aliases. Reviewed commands
// must have a single interpretation before they enter the typed planner.
func distinctPermissionKeys(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 8 {
			return false
		}
		t, err := dec.Token()
		if err != nil {
			return false
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				token, err := dec.Token()
				key, ok := token.(string)
				// All command property names are ASCII. Reject Unicode case
				// aliases accepted by encoding/json before comparing names.
				for i := 0; i < len(key); i++ {
					if key[i] >= 0x80 {
						return false
					}
				}
				key = strings.ToLower(key)
				if err != nil || !ok || seen[key] || !value(depth+1) {
					return false
				}
				seen[key] = true
			}
		case json.Delim('['):
			for dec.More() {
				if !value(depth + 1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = dec.Token()
		return err == nil
	}
	return value(0) && ensureJSONEOF(dec) == nil
}

func decodePermissionBody(r io.Reader, v any) bool {
	raw, err := io.ReadAll(r)
	if err != nil || !distinctPermissionKeys(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(new(any)) == io.EOF
}

// Use the same dependencies for today's switches and for historical
// validation. A section read inherits roster conditions from its preview.
func (p permission) workflows() PermissionWorkflowConfig {
	return PermissionWorkflowConfig{
		TeamReports:    p.Kind == teamReportGrant || p.Batch != "",
		ReportSections: p.sectionAccess(),
		BotChecks:      p.Kind == botCheckGrant,
	}
}

func (c PermissionWorkflowConfig) allows(p permission) bool {
	switch p.Kind {
	case teamReportGrant, sectionPreviewGrant, sectionReadGrant, botCheckGrant,
		"record", recordPolicyGrant, "report", "temporary":
		w := p.workflows()
		return (!w.TeamReports || c.TeamReports) &&
			(!w.ReportSections || c.ReportSections) && (!w.BotChecks || c.BotChecks)
	default:
		return false
	}
}

// A fixed report request is independent of the surface that collected it.
// The published report owns the role, projection and record.
type reportGrantRequest struct {
	Report, Recipient, Reviewer, Purpose string
	Expires                              int64
	Limit                                int
}

func (r reportGrantRequest) command(requestID string) permissionCommand {
	return permissionCommand{
		Action: "issue", Request: requestID, Recipient: r.Recipient,
		Report: r.Report, Purpose: r.Purpose, Expires: r.Expires, Limit: r.Limit,
	}
}

func (s *graphjinService) bindReportGrant(ctx context.Context, caller workspaceGrant, r reportGrantRequest) (reportGrantRequest, workspaceGrant, error) {
	member := caller.member
	subject, approver := caller, caller
	var err error
	if r.Recipient != "" {
		subject, err = s.permissionPerson(ctx, member, r.Recipient)
		if err != nil {
			return r, approver, errAccessResourceUnavailable
		}
	}
	if r.Reviewer != "" {
		approver, err = s.permissionPerson(ctx, member, r.Reviewer)
		if err != nil {
			return r, approver, errAccessResourceUnavailable
		}
	}
	if approver.member.Role != "admin" || member.Role != "admin" && subject.member.owner() != member.owner() {
		return r, approver, errAccessResourceUnavailable
	}
	r.Recipient = subject.member.owner()
	return r, approver, nil
}

type permissionWindow struct {
	Start int64 `json:"starts_at"`
	End   int64 `json:"expires_at"`
	Limit int   `json:"limit"`
}

func (w permissionWindow) valid(now time.Time, maxHours int) bool {
	return w.Limit >= 1 && w.Limit <= 1000 && w.Start < w.End &&
		w.End > now.Unix() && w.End <= now.Add(time.Duration(maxHours)*time.Hour).Unix()
}
