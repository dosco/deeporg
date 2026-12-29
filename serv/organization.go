package serv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The same registry drives input validation, the editor, and the split between
// summary fields and named sections. A section's limit counts entries.
type organizationField struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Hint    string `json:"hint"`
	Section bool   `json:"section"`
	Limit   int    `json:"limit"`
}

var organizationFields = []organizationField{
	{"name", "Organization name", "The name people use for this organization.", false, 120},
	{"description", "Description", "What does the organization do?", false, 480},
	{"industry", "Field or community", "Your discipline, tradition, cause or area of activity.", false, 100},
	{"business_model", "How we operate", "How do people participate, make decisions and support the work?", false, 240},
	{"customers", "People and groups", "Who takes part or benefits?", false, 240},
	{"offerings", "Activities and offerings", "Describe programs, services, products or projects.", true, 12},
	{"teams", "Groups and teams", "Describe roles and responsibilities.", true, 12},
	{"locations", "Locations", "List physical sites or virtual spaces and what happens there.", true, 12},
	{"terminology", "Terminology", "Explain internal terms and abbreviations.", true, 12},
	{"priorities", "Priorities", "Describe current objectives.", true, 12},
}

func validateOrganization(d operatingSettings, directory bool) error {
	if d.Values == nil || len(d.Measures) > 0 || len(d.Events) > 0 {
		return errors.New("provide organization values without source measures")
	}
	if _, ok := d.Values["name"]; ok && directory {
		return errors.New("the account supplies the organization name")
	}
	raw, err := json.Marshal(d)
	if err != nil || len(raw) > 16<<10 {
		return errors.New("organization profile exceeds 16 KiB")
	}
	valid := func(v string, limit int) bool {
		return v != "" && v == strings.TrimSpace(v) && utf8.RuneCountInString(v) <= limit && strings.IndexFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) < 0
	}
	remaining := len(d.Values) + len(d.Sections)
	for _, f := range organizationFields {
		if !f.Section {
			if v, ok := d.Values[f.Key]; ok {
				remaining--
				if !valid(v, f.Limit) || f.Key != "description" && strings.Contains(v, "\n") {
					return fmt.Errorf("invalid %s (maximum %d characters)", f.Label, f.Limit)
				}
			}
			continue
		}
		entries, ok := d.Sections[f.Key]
		if !ok {
			continue
		}
		remaining--
		if len(entries) == 0 || len(entries) > f.Limit {
			return fmt.Errorf("provide 1 to %d entries for %s", f.Limit, f.Label)
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			key := strings.ToLower(entry.Name)
			if !valid(entry.Name, 80) || strings.Contains(entry.Name, "\n") || !valid(entry.Description, 320) || seen[key] {
				return fmt.Errorf("%s needs unique names (up to 80 characters) and descriptions (up to 320 characters)", f.Label)
			}
			seen[key] = true
		}
	}
	if remaining != 0 {
		return errors.New("unknown or misplaced organization field")
	}
	return nil
}

// Read the account name for background memberships too. The private access
// description is never part of a run unless an admin separately publishes it.
func (s *graphjinService) organizationLayer(ctx context.Context) (operatingLayer, error) {
	m, member := ctx.Value(workspaceContextKey{}).(workspaceMembership)
	d := s.workspaceDirectory
	if d != nil && !member {
		return operatingLayer{}, nil
	}
	l, err := s.operatingLayer(ctx, "organization", -1)
	if err != nil {
		return l, err
	}
	if d != nil {
		name := m.Name
		if name == "" {
			if err := d.statement(wsAccountName).Row(ctx, d.db, m.ID).Scan(&name); err != nil {
				return l, fmt.Errorf("load organization name: %w", err)
			}
		}
		l.Values["name"] = name
	} else if a, ok := s.fs.(*runtimeAssets); ok && a.organization != nil && l.Revision == 0 && s.demoSignIn != nil && s.demoSignIn.AccountID == workAccountID(ctx) {
		// A saved empty profile explicitly clears the demo, just like any edit.
		l.operatingSettings = *a.organization
	}
	return l, nil
}
