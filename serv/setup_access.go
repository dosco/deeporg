package serv

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"gopkg.in/yaml.v3"
)

// Who can read a table.
//
// An installation admin limits the data roles that can see a table. A table
// can be available to eligible roles, admin data roles only, or no role. The choice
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

const installationAccessAuditKind = "installation_access_change"
const installationAccessDraftBytes = 1 << 20

type installationAccessDraftKey struct{}

type installationAccessAudit struct {
	Revision string   `json:"revision"`
	Actor    string   `json:"user_id"`
	Comment  string   `json:"comment"`
	Sources  []string `json:"sources,omitempty"`
	Role     string   `json:"role,omitempty"`
	Time     string   `json:"created_at"`
	expected string
}

type setupTableAccessEdit struct {
	Database string            `json:"database"`
	Tables   map[string]string `json:"tables"`
}

type setupTableAccessPolicy struct {
	database       string
	admins, nobody []string
}

func (s *graphjinService) setupAccess(w http.ResponseWriter, r *http.Request, ah auth.HandlerFunc) {
	if !s.storeBacked() {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "database setup is unavailable for this server"})
		return
	}
	ctx, ok := s.setupAdminContext(w, r, ah)
	if !ok {
		return
	}
	var draft struct {
		Version string                 `json:"version"`
		Comment string                 `json:"comment"`
		Changes []setupTableAccessEdit `json:"changes"`
	}
	switch r.Method {
	case http.MethodPost:
		var edit setupTableAccessEdit
		if !decodeSetupJSON(w, r, &edit) {
			return
		}
		draft.Changes = []setupTableAccessEdit{edit}
	case http.MethodPatch:
		if !decodeSetupJSONLimit(w, r, &draft, installationAccessDraftBytes) {
			return
		}
		if draft.Version == "" {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "provide the installation settings revision"})
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if len(draft.Changes) == 0 || len(draft.Changes) > 100 || len(draft.Comment) > 1000 {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "provide up to 100 source edits and a comment of up to 1000 bytes"})
		return
	}
	edits := make([]setupTableAccessPolicy, 0, len(draft.Changes))
	sources := make([]string, 0, len(draft.Changes))
	seen := map[string]bool{}
	for _, change := range draft.Changes {
		policy, err := s.validateSetupTableAccess(change)
		if err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if seen[policy.database] {
			writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "edit each database once"})
			return
		}
		seen[policy.database] = true
		sources = append(sources, policy.database)
		edits = append(edits, policy)
	}
	ctx, err := s.withInstallationAccessAudit(ctx, installationAccessAudit{
		Comment: strings.TrimSpace(draft.Comment), Sources: sources, expected: draft.Version,
	})
	if err != nil {
		writeJSONStatus(w, http.StatusServiceUnavailable, map[string]any{"error": "could not verify the administrator"})
		return
	}
	restarting, err := s.saveConfigChange(ctx,
		func(doc string) (string, error) {
			for _, edit := range edits {
				var err error
				doc, err = storedConfigWithTableAccess(doc, edit.database, edit.admins, edit.nobody)
				if err != nil {
					return "", err
				}
			}
			return doc, nil
		},
		func(conf *core.Config) error {
			for _, edit := range edits {
				src := databaseSource(conf, edit.database)
				if src == nil {
					return fmt.Errorf("no database named %s is running", edit.database)
				}
				src.Access.AdminTables = edit.admins
				src.Access.BlockedTables = edit.nobody
			}
			return nil
		})
	if err != nil {
		writeStoredConfigUpdateError(w, err, "could not save the access changes")
		return
	}
	s.replyConfigChange(w, map[string]any{"database": sources[0], "databases": sources}, restarting)
}

func (s *graphjinService) validateSetupTableAccess(edit setupTableAccessEdit) (setupTableAccessPolicy, error) {
	policy := setupTableAccessPolicy{}
	source := databaseSource(&s.conf().Core, strings.TrimSpace(edit.Database))
	if source == nil {
		return policy, errors.New("no database of that name is connected")
	}
	policy.database = source.Name
	known := make(map[string]string)
	for _, table := range s.databaseTables(*source) {
		name := table["name"].(string)
		known[strings.ToLower(name)] = name
	}
	granted := make(map[string]bool)
	shortNames := make(map[string]bool)
	for _, grant := range s.conf().Core.EffectiveSourceAccess(*source).Grants {
		for _, table := range grant.Tables {
			name := strings.ToLower(strings.TrimSpace(table.Name))
			granted[name] = true
			if _, unqualified, qualified := strings.Cut(name, "."); qualified {
				shortNames[unqualified] = true
			}
		}
	}
	for name, who := range edit.Tables {
		canonical, ok := known[strings.ToLower(strings.TrimSpace(name))]
		if !ok {
			return policy, fmt.Errorf("the database %s has no table named %s", source.Name, name)
		}
		who = strings.ToLower(strings.TrimSpace(who))
		if who == tableForAdmins || who == tableForNobody {
			name := strings.ToLower(canonical)
			_, unqualified, qualified := strings.Cut(name, ".")
			if granted[name] || granted[unqualified] || (!qualified && shortNames[name]) {
				return policy, fmt.Errorf("table %s has data-role rules; update its visibility and rules together with config apply", canonical)
			}
		}
		switch who {
		case tableForAdmins:
			policy.admins = append(policy.admins, canonical)
		case tableForNobody:
			policy.nobody = append(policy.nobody, canonical)
		case tableForEveryone, "":
		default:
			return policy, errors.New("a table is for everyone, admins or nobody")
		}
		delete(known, strings.ToLower(canonical))
	}
	sort.Strings(policy.admins)
	sort.Strings(policy.nobody)
	return policy, nil
}

func (s *graphjinService) withInstallationAccessAudit(ctx context.Context, audit installationAccessAudit) (context.Context, error) {
	audit.Actor, _ = artifactUserID(ctx)
	if s.workspaceDirectory != nil {
		p, ok, err := s.workspacePrincipal(ctx)
		if err != nil {
			return nil, err
		}
		if !ok || !s.workspaceInstallationAdmin(ctx, p) {
			return nil, errWorkspaceAdmin
		}
		p, err = s.workspaceDirectory.register(ctx, p)
		if err != nil {
			return nil, err
		}
		audit.Actor = strconv.FormatInt(p.id, 10)
	}
	audit.Time = storeNow()
	return context.WithValue(ctx, installationAccessDraftKey{}, &audit), nil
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
	store, key := s.accounts.store, s.conf().storeSealKey
	doc, current, err := readStoredConfigWithVersion(ctx, store, key)
	if err != nil {
		return false, err
	}
	if running := s.conf().storeVersion; running != "" && running != current {
		return false, ErrStoredConfigChanged
	}
	if audit, _ := ctx.Value(installationAccessDraftKey{}).(*installationAccessAudit); audit != nil && audit.expected != "" && audit.expected != current {
		return false, ErrStoredConfigChanged
	}
	next, err := editDoc(doc)
	if err != nil {
		return false, err
	}
	version, err := writeStoredConfigIfVersion(ctx, store, key, next, current)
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
