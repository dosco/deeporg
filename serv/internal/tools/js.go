// Generates the JSON Schema for DeepORG database settings.
// Run via `make config-schema` or `go generate` from the serv module root;
// the emitted serv/config.schema.json is checked into the repo.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/dosco/graphjin/serv/v4"
	"github.com/invopop/jsonschema"
)

const schemaID = "https://graphjin.com/schema/config.json"

func main() {
	out := flag.String("o", "", "write the schema to this file instead of stdout")
	flag.Parse()

	r := &jsonschema.Reflector{
		// Match the settings decoder's mapstructure tags and lowercase defaults.
		FieldNameTag: "mapstructure",
		KeyNamer:     strings.ToLower,
		// Config keys are optional unless explicitly tagged
		// jsonschema:"required"; the default omitempty heuristic would mark
		// nearly every key required and drown editors in warnings.
		RequiredFromJSONSchemaTags: true,
		// Root the schema at the Config object itself so editors surface
		// field docs at the top level.
		ExpandedStruct: true,
		Anonymous:      true,
	}

	// $defs are keyed by bare type name, and three reachable types are all
	// called Config: serv.Config (the root), core.Config, and agent.Config.
	// ExpandedStruct inlines the root and then deletes its definition, so a
	// same-named type from another package was left pointing at a $ref that no
	// longer existed — agent.* has never appeared in this schema. Qualify any
	// name that would collide with the root's.
	rootName := reflect.TypeOf(serv.Config{}).Name()
	r.Namer = func(t reflect.Type) string {
		name := t.Name()
		if name == "" || name != rootName {
			return name
		}
		if t.PkgPath() == reflect.TypeOf(serv.Config{}).PkgPath() {
			return name
		}
		return packageQualifiedName(t, name)
	}

	// Field descriptions come from Go source comments. The repo is
	// multi-module, so comments must be registered per module with its real
	// import path; directories are relative to the serv module root.
	//
	// AddGoComments keys each package by path.Join(base, walkedDir), so a
	// module is walked from its own directory: walking "../core" keyed core's
	// comments under .../core/core and none of them matched a type.
	root, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	for _, m := range []struct{ pkg, dir string }{
		{"github.com/dosco/graphjin/core/v4", "../core"},
		{"github.com/dosco/graphjin/serv/v4", "."},
		{"github.com/dosco/graphjin/auth/v4", "../auth"},
		{"github.com/dosco/graphjin/agent/v4", "../agent"},
	} {
		if err := os.Chdir(filepath.Join(root, m.dir)); err != nil {
			panic(err)
		}
		if err := r.AddGoComments(m.pkg, "."); err != nil {
			panic(fmt.Sprintf("comments %s: %v", m.dir, err))
		}
	}
	if err := os.Chdir(root); err != nil {
		panic(err)
	}

	s := r.Reflect(&serv.Config{})
	// Guard the comment wiring: if core's comments stop matching, Table's
	// documented fields lose their descriptions silently.
	if table, ok := s.Definitions["Table"]; ok {
		described := false
		for pair := table.Properties.Oldest(); pair != nil; pair = pair.Next() {
			if pair.Value.Description != "" {
				described = true
			}
		}
		if !described {
			panic("core doc comments did not reach the schema: check the AddGoComments paths")
		}
	}
	s.ID = schemaID
	s.Title = "DeepORG Configuration"
	s.Description = "Settings for an agentic DeepORG installation."
	// The standalone compiler and demo fixtures have additional settings.
	for _, key := range []string{"config_path", "enable_schema", "enable_introspection", "production", "reload_on_config_change", "disable_production_security", "disable_allow_list", "allow_list", "inherits", "secrets", "auth", "auth_fail_block", "artifacts", "mode", "host_port", "host", "port", "database", "databases", "db_type", "filesystems", "openapi", "openapi_specs_dir", "metadata", "catalog", "roles_query"} {
		s.Properties.Delete(key)
	}
	for def, key := range map[string]string{"Role": "tables", "Table": "database", "SourceConfig": "specs_dir", "WorkflowsConfig": "path"} {
		if d, ok := s.Definitions[def]; ok {
			d.Properties.Delete(key)
		}
	}

	// These types are reachable only through the removed compiler options.
	// Do not suggest legacy providers or per-role tables to schema clients.
	for _, name := range []string{
		"ArtifactsConfig", "Auth", "JWTConfig",
		"DatabaseConfig", "FilesystemConfig", "RoleTable", "Query", "Insert", "Update", "Upsert", "Delete",
	} {
		delete(s.Definitions, name)
	}

	b, err := json.MarshalIndent(s, "", "\t")
	if err != nil {
		panic(err)
	}
	b = append(b, '\n')

	if *out == "" {
		fmt.Print(string(b))
		return
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		panic(err)
	}
}

// packageQualifiedName prefixes a type name with its owning package so it
// cannot collide in $defs: github.com/dosco/graphjin/agent/v4.Config becomes
// AgentConfig. Trailing module version elements (v2, v3, …) are skipped.
func packageQualifiedName(t reflect.Type, name string) string {
	parts := strings.Split(t.PkgPath(), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		part := parts[i]
		if part == "" || (len(part) > 1 && part[0] == 'v' && strings.Trim(part[1:], "0123456789") == "") {
			continue
		}
		return strings.ToUpper(part[:1]) + part[1:] + name
	}
	return name
}
