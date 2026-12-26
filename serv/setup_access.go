package serv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/dosco/graphjin/auth/v3"
	"github.com/dosco/graphjin/core/v3"
	"gopkg.in/yaml.v3"
)

// Who can read a table.
//
// On a server set up in the browser everyone who signs in reads every table
// of the databases that are connected. An admin narrows that one table at a
// time: a table is for everyone, for admins only, or for nobody. The choice
// is kept in the stored configuration as the source's admin_tables and
// blocked_tables, which the engine already enforces for every query and
// leaves out of the catalog the agent reads. Nothing here decides access; it
// only writes the two lists.
//
// The running engine takes the change at once, through the same staged
// reload a config update uses, so nobody's request or chat is cut off. Only
// if that fails does the server restart itself to load it, as it does when a
// database is connected. Other servers on the same store load it when their
// own check sees the new version.

const (
	routeSetupAccess = "/api/v1/setup/access"

	tableForEveryone = "everyone"
	tableForAdmins   = "admins"
	tableForNobody   = "nobody"
)

// tableAccessName is the name a table goes under in the two lists: its own
// name, or schema.name when another schema of the same database has a table
// of that name.
func tableAccessName(table core.TableInfo, clash map[string]int) string {
	if clash[strings.ToLower(table.Name)] > 1 && table.Schema != "" {
		return table.Schema + "." + table.Name
	}
	return table.Name
}

// tableListed reports whether a list of the stored configuration names the
// table, by its name or by schema.name.
func tableListed(list []string, table core.TableInfo) bool {
	for _, item := range list {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == strings.ToLower(table.Name) || (table.Schema != "" && item == strings.ToLower(table.Schema+"."+table.Name)) {
			return true
		}
	}
	return false
}

// databaseTables lists the tables of one connected database with who can
// read each, for the admin's setup page.
func (s *graphjinService) databaseTables(source core.SourceConfig) []map[string]any {
	var tables []core.TableInfo
	clash := map[string]int{}
	for _, table := range s.connectedTables() {
		if strings.EqualFold(table.Database, source.Name) {
			tables = append(tables, table)
			clash[strings.ToLower(table.Name)]++
		}
	}
	access := s.conf().Core.EffectiveSourceAccess(source)
	out := make([]map[string]any, 0, len(tables))
	for _, table := range tables {
		who := tableForEveryone
		switch {
		case tableListed(access.BlockedTables, table):
			who = tableForNobody
		case tableListed(access.AdminTables, table):
			who = tableForAdmins
		}
		name := tableAccessName(table, clash)
		// The columns, for choosing which one a role's rule matches on, and
		// the foreign keys, for showing which tables a role's row rule
		// carries to.
		var columns []string
		var links []map[string]string
		for _, col := range s.tableColumns(source.Name, name) {
			columns = append(columns, col.Name)
			if target, _, ok := strings.Cut(col.ForeignKey, "."); ok && col.ForeignKeyDatabase == "" && !col.ForeignKeyRecursive && !strings.EqualFold(target, table.Name) {
				links = append(links, map[string]string{"column": col.Name, "table": target})
			}
		}
		sort.Strings(columns)
		sort.SliceStable(links, func(i, j int) bool { return links[i]["column"] < links[j]["column"] })
		row := map[string]any{"name": name, "access": who}
		if len(columns) != 0 {
			row["columns"] = columns
		}
		if len(links) != 0 {
			row["links"] = links
		}
		out = append(out, row)
	}
	// A table that is for nobody is left out of the schema the engine works
	// with, so it is not among the tables found. It is still listed here from
	// the setting itself, or the admin could never open it again.
	listed := func(name string) bool {
		for _, row := range out {
			if strings.EqualFold(row["name"].(string), name) {
				return true
			}
		}
		return false
	}
	for who, names := range map[string][]string{tableForNobody: access.BlockedTables, tableForAdmins: access.AdminTables} {
		for _, name := range names {
			if name = strings.TrimSpace(name); name != "" && !listed(name) {
				out = append(out, map[string]any{"name": name, "access": who})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out
}

// setupAccess saves who can read each table of one database. The body names
// every table that is not for everyone; a table it leaves out is for everyone.
func (s *graphjinService) setupAccess(w http.ResponseWriter, r *http.Request, ah auth.HandlerFunc) {
	if !s.storeBacked() {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "this server is set up through its config files"})
		return
	}
	ctx, ok := s.setupAdminContext(w, r, ah)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Database string            `json:"database"`
		Tables   map[string]string `json:"tables"`
	}
	if !decodeSetupJSON(w, r, &req) {
		return
	}
	var source *core.SourceConfig
	for i := range s.conf().Core.Sources {
		candidate := &s.conf().Core.Sources[i]
		if strings.EqualFold(candidate.Name, strings.TrimSpace(req.Database)) && (candidate.Kind == "" || strings.EqualFold(candidate.Kind, "database")) {
			source = candidate
		}
	}
	if source == nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "no database of that name is connected"})
		return
	}
	known := map[string]bool{}
	for _, table := range s.databaseTables(*source) {
		known[strings.ToLower(table["name"].(string))] = true
	}
	var admins, nobody []string
	for name, who := range req.Tables {
		name = strings.TrimSpace(name)
		if !known[strings.ToLower(name)] {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("the database %s has no table named %s", source.Name, name)})
			return
		}
		switch strings.ToLower(strings.TrimSpace(who)) {
		case tableForAdmins:
			admins = append(admins, name)
		case tableForNobody:
			nobody = append(nobody, name)
		case tableForEveryone, "":
		default:
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "a table is for everyone, admins or nobody"})
			return
		}
	}
	sort.Strings(admins)
	sort.Strings(nobody)

	// A role's rules apply to tables everyone can read. A table closed here
	// loses them, or a role's rule could open an admin-only table to it, and
	// a rule on a table that is for nobody would stop the engine starting.
	closed := append(append([]string(nil), admins...), nobody...)
	restarting, err := s.saveConfigChange(ctx,
		func(doc string) (string, error) {
			doc, err := storedConfigWithTableAccess(doc, source.Name, admins, nobody)
			if err != nil {
				return "", err
			}
			return storedConfigEditGrants(doc, source.Name, func(grants []core.SourceAccessGrant) []core.SourceAccessGrant {
				return dropGrantTables(grants, closed)
			})
		},
		func(conf *core.Config) error {
			src := databaseSource(conf, source.Name)
			if src == nil {
				return fmt.Errorf("no database named %s is running", source.Name)
			}
			src.Access.AdminTables = append([]string(nil), admins...)
			src.Access.BlockedTables = append([]string(nil), nobody...)
			src.Access.Grants = dropGrantTables(src.Access.Grants, closed)
			return nil
		})
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not save the change")
		return
	}
	if s.log != nil {
		s.log.Infof("setup: database %q now has %d tables for admins only and %d for nobody", source.Name, len(admins), len(nobody))
	}
	s.replyConfigChange(w, map[string]any{"database": source.Name}, restarting)
}

// databaseSource finds a database source by name in a config.
func databaseSource(conf *core.Config, name string) *core.SourceConfig {
	for i := range conf.Sources {
		source := &conf.Sources[i]
		if strings.EqualFold(source.Name, strings.TrimSpace(name)) && (source.Kind == "" || strings.EqualFold(source.Kind, "database")) {
			return source
		}
	}
	return nil
}

// saveConfigChange writes a change an admin made to the stored configuration
// and gives it to the running engine. editDoc changes the stored document;
// editLive makes the same change to a copy of the running config. The
// change holds after a restart because it is in the store, and takes effect
// now because the engine reloads with the copy, the way a config update
// does. If the reload fails the change is still saved, and restarting comes
// back true: the caller replies, then the server restarts to load it.
func (s *graphjinService) saveConfigChange(ctx context.Context, editDoc func(doc string) (string, error), editLive func(conf *core.Config) error) (restarting bool, err error) {
	lock := s.configLocker()
	lock.Lock()
	defer lock.Unlock()
	// Held until this server has taken the change, so its own check for a
	// newer stored configuration cannot see the write first and restart it.
	s.storeApplyMu.Lock()
	defer s.storeApplyMu.Unlock()
	// Another copy on the same store, or `deeporg config import`, may write
	// between the read and the write; the version check makes that a retry
	// on the newer document instead of a lost change.
	version, err := updateStoredConfig(ctx, s.accounts.store, s.conf().storeSealKey, editDoc)
	if err != nil {
		return false, err
	}
	if liveErr := s.applyCoreChangeLive(ctx, editLive); liveErr != nil {
		if s.log != nil {
			s.log.Warnf("setup: the change could not be applied while running, so the server restarts to load it: %s", redactRuntimeError(liveErr))
		}
		return s.configApplier != nil, nil
	}
	// This server runs the version just written.
	s.updateRuntime(func(rt *runtimeSnapshot) {
		conf := *rt.conf
		conf.SetStoreVersion(version)
		rt.conf = &conf
	})
	s.storeSeenVersion = version
	return false, nil
}

// replyConfigChange answers a saved change. When the server is to restart
// to load it, the reply goes out first and carries the marker the console
// waits on.
func (s *graphjinService) replyConfigChange(w http.ResponseWriter, reply map[string]any, restarting bool) {
	reply["restarting"] = restarting
	reply["boot"] = setupBootID
	writeJSONStatus(w, http.StatusOK, reply)
	if !restarting {
		return
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	s.applyStoredConfigSoon()
}

// applyCoreChangeLive gives the running engine a changed copy of its config,
// through the staged reload a config update uses. The caller holds the
// config lock. On an error nothing has changed in the running server.
func (s *graphjinService) applyCoreChangeLive(ctx context.Context, edit func(conf *core.Config) error) error {
	if s.gj() == nil {
		return errors.New("the engine is not running")
	}
	oldCore := cloneCoreConfig(s.conf().Core)
	staged := cloneCoreConfig(s.conf().Core)
	if err := edit(&staged); err != nil {
		return err
	}
	if reflect.DeepEqual(staged, oldCore) {
		return nil
	}

	// Always the full reload. The source-scoped one rebuilds only the
	// changed database and leaves the engine unable to reach DeepORG's own
	// store tables, so tasks, chats and watches failed until a restart.
	// These changes are rare and made by an admin, so the cost of a full
	// reload does not matter.
	ms := &mcpServer{service: s, ctx: ctx}
	stage, err := ms.prepareStagedRuntime(&staged, false)
	if err != nil {
		if stage != nil {
			stage.close()
		}
		return err
	}
	ms.commitStagedRuntime(staged, stage)
	if err := s.refreshCatalogAfterCoreConfigChange(oldCore, staged, "access change"); err != nil && s.log != nil {
		s.log.Warnf("setup: catalog refresh after an access change: %s", redactRuntimeError(err))
	}
	// The catalog is built per role from the running engine.
	s.invalidateCatalogCache()
	// The discovery cache serves restarts and other servers; the running
	// engine already has the change.
	s.reconfigureDiscoveryInBackground(ctx)
	return nil
}

// storedConfigWithTableAccess sets the two table lists of one source in the
// document and leaves every other access setting of that source as it was.
func storedConfigWithTableAccess(doc, database string, admins, nobody []string) (string, error) {
	settings, err := parseStoredConfig(doc)
	if err != nil {
		return "", err
	}
	sources, _ := settings["sources"].([]any)
	found := false
	for _, item := range sources {
		source, ok := item.(map[string]any)
		if !ok || !strings.EqualFold(fmt.Sprint(source["name"]), database) {
			continue
		}
		found = true
		access, _ := source["access"].(map[string]any)
		if access == nil {
			access = map[string]any{}
		}
		setList := func(key string, names []string) {
			if len(names) == 0 {
				delete(access, key)
				return
			}
			access[key] = names
		}
		setList("admin_tables", admins)
		setList("blocked_tables", nobody)
		if len(access) == 0 {
			delete(source, "access")
		} else {
			source["access"] = access
		}
	}
	if !found {
		return "", fmt.Errorf("the stored configuration has no database named %s", database)
	}
	out, err := yaml.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
