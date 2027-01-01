package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4/internal/sdata"
	"github.com/dosco/graphjin/core/v4/sourcecap"
)

// RelatedAccessLimit describes a carried row restriction without exposing its
// predicate. Blocked means Core cannot express a required relationship filter.
type RelatedAccessLimit struct {
	Database string   `json:"database"`
	Table    string   `json:"table"`
	From     []string `json:"from"`
	Blocked  bool     `json:"blocked,omitempty"`
}

// PreviewRelatedAccess compiles a trusted application's staged source rules
// against the current discovered schema without querying or changing it.
// Callers must authorize the configuration and schema they show to a user.
func (g *GraphJin) PreviewRelatedAccess(ctx context.Context, conf *Config, role string) ([]RelatedAccessLimit, error) {
	gj, err := g.getEngine()
	if err != nil {
		return nil, err
	}
	preview := &graphjinEngine{conf: conf}
	out := []RelatedAccessLimit{}
	for _, source := range conf.Sources {
		if source.CanonicalKind() != sourcecap.KindDatabase {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		db := gj.databases[source.Name]
		if db == nil || db.dbinfo == nil {
			return nil, fmt.Errorf("schema unavailable for %s", source.Name)
		}
		info := *db.dbinfo
		info.Tables = slices.Clone(info.Tables)
		if err := preview.compileSourceAccessRules(&info, source.Name, role, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func relatedAccessNames(dbinfo *sdata.DBInfo) []string {
	counts := make(map[string]int, len(dbinfo.Tables))
	for _, table := range dbinfo.Tables {
		// Match the table labels exposed in Setup.
		if table.Type == "" && !table.Blocked {
			counts[strings.ToLower(table.Name)]++
		}
	}
	names := make([]string, len(dbinfo.Tables))
	for i, table := range dbinfo.Tables {
		names[i] = table.Name
		if counts[strings.ToLower(table.Name)] > 1 && table.Schema != "" {
			names[i] = table.Schema + "." + table.Name
		}
	}
	return names
}

// PreviewSourceRule compiles the source-generated rule for one physical
// table, including filters carried across relationships. It runs entirely
// on a copy of the discovered schema. Explicit role overrides are separate
// policy inputs. The returned rule is private compiler configuration.
func (g *GraphJin) PreviewSourceRule(source, table, role string, access SourceAccessConfig) (RoleTable, error) {
	gj, err := g.getEngine()
	if err != nil {
		return RoleTable{}, err
	}
	db := gj.databases[source]
	src, ok := gj.conf.SourceByName(source)
	if !ok || db == nil || db.dbinfo == nil || src.CanonicalKind() != sourcecap.KindDatabase || role == "" {
		return RoleTable{}, errUnavailableSourceTable
	}
	info := *db.dbinfo
	info.Tables = slices.Clone(info.Tables)
	src.Access = access
	conf := *gj.conf
	conf.Sources = []SourceConfig{src}
	conf.Roles = []Role{{Name: role}}
	preview := graphjinEngine{conf: &conf}
	if err := preview.compileSourceAccessRules(&info, source, "", nil); err != nil {
		return RoleTable{}, err
	}
	var found *RoleTable
	for i := range conf.Roles[0].Tables {
		r := &conf.Roles[0].Tables[i]
		if r.Name != table {
			continue
		}
		if found != nil {
			return RoleTable{}, errUnavailableSourceTable
		}
		found = r
	}
	if found == nil || found.Query == nil || found.Query.Block {
		return RoleTable{}, errUnavailableSourceTable
	}
	return *found, nil
}
