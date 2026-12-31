package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/dosco/graphjin/examples"
	"github.com/dosco/graphjin/serv/v4"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Demo data can move between evaluation workers. Authentication and
// source permissions come from compiled fixtures only.
var demoFixtures = map[string]string{
	"corrugated-plant": `app_name: Corrugated Plant Agentic Demo
mode: agentic
host_port: 127.0.0.1:8081
web_ui: true
log_level: "info"
log_format: "plain"
http_compress: true
server_timing: true
auth_fail_block: true
enable_tracing: true
secret_key: corrugated-plant-demo-secret
cors_allowed_origins: ["*"]
default_block: false
default_limit: 50

goal_planning:
  actions:
    - name: planQueuedWorkOrder
      source: erp
      table: work_orders
      description: Move a queued work order into planning.
      require: {status: queued}
      set: {status: planned}
    - name: markPlannedWorkOrderReady
      source: erp
      table: work_orders
      description: Mark a planned work order ready for production.
      require: {status: planned}
      set: {status: ready}

artifacts:
  locked: ["runbook"]

identity:
  user_id_claim: sub
  role_claims: ["roles"]
  namespace_claim: account_id
  admin_roles: ["admin"]

roles:
  - name: warehouse_manager
  - name: sales
  - name: admin

auth:
  type: jwt
  jwt:
    secret: corrugated-demo-jwt-secret

mcp:
  allow_workflow_updates: false
  allow_schema_reload: false
  allow_schema_updates: false

sources:
  - name: erp
    kind: database
    default: true
    type: mysql
    access:
      read: public
      write: authenticated
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false

  - name: demand_warehouse
    kind: database
    type: bigquery
    read_only: true
    access:
      read: public
      write: blocked
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: false
      schema.read: true
      schema.write: false

  - name: plant_code
    kind: code
    path: app
    read_only: true
    infer_db_refs: true
    capabilities:
      code.search: true
      code.read: true
      code.write: false
      code.watch: false
      code.infer_db_refs: true

system:
  root_access:
    gj_config: admin
  capabilities:
    catalog.read: true
    security.read: true
    config.read: true
    runtime.read: true
    raw_graphql.query: true
    raw_graphql.mutate: true
    schema.reload: false
    schema.write: false
    dev_tools.read: true

workflows:
  capabilities:
    execute: true
    read: true
    write: false
`,
	"saas-ops": `app_name: SaaS Ops Demo
mode: agentic
host_port: 127.0.0.1:8083
web_ui: true
log_level: "info"
log_format: "plain"
http_compress: true
server_timing: true
auth_fail_block: false
enable_tracing: true
secret_key: saas-ops-demo-secret
cors_allowed_origins: ["*"]
default_block: false
default_limit: 50

agent:
  display_currency: USD

goal_planning:
  actions:
    - name: raiseOpenTicketToHigh
      source: app
      table: support_tickets
      description: Raise an open ticket from normal to high severity.
      require: {status: open, severity: normal}
      set: {severity: high}
    - name: raiseOpenTicketToUrgent
      source: app
      table: support_tickets
      description: Raise an open ticket from high to urgent severity.
      require: {status: open, severity: high}
      set: {severity: urgent}
    - name: flagAccountChurnRisk
      source: app
      table: accounts
      description: Flag an active account for churn review.
      require: {status: active}
      set: {status: churn_risk}

artifacts:
  locked: ["runbook"]

identity:
  group_claims: [groups]
  role_claims: ["roles"]
  admin_roles: ["admin"]

auth:
  type: jwt
  jwt:
    secret: saas-ops-demo-jwt-secret

mcp:
  allow_workflow_updates: false
  allow_schema_reload: false
  allow_schema_updates: false

sources:
  - name: app
    kind: database
    default: true
    type: sqlite
    access:
      read: public
      write: authenticated
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false

  - name: sla_policies
    kind: file
    backend: local
    root: files
    read_only: true
    max_list_page_size: 25
    capabilities:
      files.list: true
      files.read: true
      files.write: false
      files.delete: false
      files.watch: false

  - name: account_health_api
    kind: api
    specs:
      account-health:
        base_url: http://127.0.0.1:18094
        joins:
          getAccountHealth:
            parent_table: app:main.accounts
            parent_column: id
            param: account_id
            expose_as: account_health
        concurrency:
          max_concurrent: 4
          rate_limit_per_second: 20
    capabilities:
      api.read: true
      api.write: false

system:
  root_access:
    gj_config: admin
  capabilities:
    catalog.read: true
    security.read: true
    config.read: true
    runtime.read: true
    raw_graphql.query: true
    raw_graphql.mutate: true
    schema.reload: false
    schema.write: false
    dev_tools.read: true

workflows:
  capabilities:
    execute: true
    read: true
    write: false

memory:
  enabled: true
  metric_teams: [Finance, Sales, Support]
  metric_publishers:
    - team: Finance
      group: Accountants
    - team: Sales
      group: Sales leads
  organization_metrics:
    - name: MRR
      teams: [Finance, Sales]

# The walkthrough's requester can explicitly delegate a single continuation.
review_delegations:
  - user_id: demo-mrr-requester
    account_id: demo-mrr
    role: user

review_routes:
  - name: Support
    group: Support leads
    subjects: [ticket escalation, response deadlines, open tickets]
    workflows: [sla_breach_check]
    ranking:
      question: "How should we rank the 20 open tickets with the earliest deadlines?"
      saved_query: ticket_sla_context
      root: support_tickets
      columns: [id, subject, severity, sla_due_at]
      choices:
        - label: Severity first
          field: severity
          priority: [critical, urgent, high, normal, low]
        - label: Deadline first
          field: sla_due_at
  - name: Finance
    group: Finance leads
    rule_team: Finance
    subjects: [monthly recurring revenue, invoice collections, subscription payments]
    workflows: [dunning_retry_check]
`,
	"pcb-fab": `app_name: PCB Fab Agentic Demo
mode: agentic
host_port: 127.0.0.1:8082
web_ui: true
log_level: "info"
log_format: "plain"
http_compress: true
server_timing: true
auth_fail_block: true
enable_tracing: true
secret_key: pcb-fab-demo-secret
cors_allowed_origins: ["*"]
default_block: false
default_limit: 50

artifacts:
  locked: ["runbook"]

identity:
  user_id_claim: sub
  role_claims: ["roles"]
  namespace_claim: account_id
  admin_roles: ["admin"]

roles:
  - name: fab_planner
  - name: quality_engineer
  - name: admin

auth:
  type: jwt
  jwt:
    secret: pcb-fab-demo-jwt-secret

mcp:
  allow_workflow_updates: false
  allow_schema_reload: false
  allow_schema_updates: false

sources:
  - name: mes
    kind: database
    default: true
    type: postgres
    access:
      read: public
      write: authenticated
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false

  - name: yield_warehouse
    kind: database
    type: snowflake
    read_only: true
    access:
      read: public
      write: blocked
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: false
      schema.read: true
      schema.write: false

  - name: test_measurements
    kind: database
    type: mongodb
    access:
      read: public
      write: blocked
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: false
      schema.read: true
      schema.write: false

  - name: design_files
    kind: file
    backend: local
    root: files
    read_only: true
    max_list_page_size: 25
    capabilities:
      files.list: true
      files.read: true
      files.write: false
      files.delete: false
      files.watch: false

  - name: supplier_api
    kind: api
    specs:
      parts:
        base_url: http://localhost:8093
        joins:
          getPartBySku:
            parent_table: mes:public.bom_items
            parent_column: sku
            param: sku
            expose_as: supplier_part
        concurrency:
          max_concurrent: 4
          rate_limit_per_second: 10
    capabilities:
      api.read: true
      api.write: false

  - name: dfm_code
    kind: code
    path: app
    read_only: true
    infer_db_refs: true
    capabilities:
      code.search: true
      code.read: true
      code.write: false
      code.watch: false
      code.infer_db_refs: true

system:
  root_access:
    gj_config: admin
  capabilities:
    catalog.read: true
    security.read: true
    config.read: true
    runtime.read: true
    raw_graphql.query: true
    raw_graphql.mutate: true
    schema.reload: false
    schema.write: false
    dev_tools.read: true

workflows:
  capabilities:
    execute: true
    read: true
    write: false

tables:
  - name: test_runs
    source: test_measurements
  - name: test_measurements
    source: test_measurements
  - name: probe_calibrations
    source: test_measurements

relationships:
  - from: test_measurements:test_runs.order_id
    to: mes:public.fab_orders.id
  - from: test_measurements:test_measurements.run_id
    to: test_measurements:test_runs.id
  - from: test_measurements:probe_calibrations.station
    to: test_measurements:test_runs.station
`,
	"contoso": `app_name: Contoso Retail Demo
mode: agentic
host_port: 127.0.0.1:8084
web_ui: true
log_level: "info"
log_format: "plain"
http_compress: true
server_timing: true
auth_fail_block: false
enable_tracing: true
secret_key: contoso-retail-demo-secret
cors_allowed_origins: ["*"]
default_block: false
default_limit: 50

artifacts:
  locked: ["runbook"]

identity:
  role_claims: ["roles"]
  admin_roles: ["admin"]

auth:
  type: jwt
  jwt:
    secret: contoso-retail-demo-secret

mcp:
  allow_workflow_updates: false
  allow_schema_reload: false
  allow_schema_updates: false

sources:
  - name: app
    kind: database
    default: true
    type: sqlite
    access:
      read: public
      write: authenticated
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false

  - name: shipping_policies
    kind: file
    backend: local
    root: files
    read_only: true
    max_list_page_size: 25
    capabilities:
      files.list: true
      files.read: true
      files.write: false
      files.delete: false
      files.watch: false

system:
  root_access:
    gj_config: admin
  capabilities:
    catalog.read: true
    security.read: true
    config.read: true
    runtime.read: true
    raw_graphql.query: true
    raw_graphql.mutate: true
    schema.reload: false
    schema.write: false
    dev_tools.read: true

workflows:
  capabilities:
    execute: true
    read: true
    write: false
`,
	"coffee-roastery": `app_name: Coffee Roastery Agentic Demo
mode: agentic
host_port: 127.0.0.1:8080
web_ui: true
log_level: "info"
log_format: "plain"
http_compress: true
server_timing: true
auth_fail_block: false
enable_tracing: true
secret_key: coffee-roastery-demo-secret
cors_allowed_origins: ["*"]
default_block: false
default_limit: 50

artifacts:
  locked: ["runbook"]

identity:
  role_claims: ["roles"]
  admin_roles: ["admin"]

auth:
  type: jwt
  jwt:
    secret: coffee-roastery-demo-jwt-secret

mcp:
  allow_workflow_updates: false
  allow_schema_reload: false
  allow_schema_updates: false

sources:
  - name: ops
    kind: database
    default: true
    type: postgres
    access:
      read: public
      write: authenticated
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: true
      schema.read: true
      schema.write: false

  - name: roast_warehouse
    kind: database
    type: bigquery
    read_only: true
    access:
      read: public
      write: blocked
      delete: blocked
      missing_namespace_column: allow
    capabilities:
      data.read: true
      data.write: false
      schema.read: true
      schema.write: false

  - name: business_code
    kind: code
    path: app
    read_only: true
    infer_db_refs: true
    capabilities:
      code.search: true
      code.read: true
      code.write: false
      code.watch: false
      code.infer_db_refs: true

system:
  root_access:
    gj_config: admin
  capabilities:
    catalog.read: true
    security.read: true
    config.read: true
    runtime.read: true
    raw_graphql.query: true
    raw_graphql.mutate: true
    schema.reload: false
    schema.write: false
    dev_tools.read: true

workflows:
  capabilities:
    execute: true
    read: true
    write: false
`,
}

func newInstallSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var fixtureName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

func demoDocument(dir string) (string, error) {
	for name, fixture := range map[string]string{"roast_warehouse": "coffee-roastery", "demand_warehouse": "corrugated-plant", "yield_warehouse": "pcb-fab"} {
		if _, err := os.Stat(filepath.Join(dir, "schema-ddl", name+".ddl")); err == nil {
			return demoFixtures[fixture], nil
		}
	}
	schemas, err := filepath.Glob(filepath.Join(dir, "schema-ddl", "*.ddl"))
	if err != nil || len(schemas) != 1 {
		return "", fmt.Errorf("expected a built-in demo or a generated SQLite world in %s", dir)
	}
	name := strings.TrimSuffix(filepath.Base(schemas[0]), ".ddl")
	if !fixtureName.MatchString(name) {
		return "", fmt.Errorf("invalid fixture database name")
	}
	ddl, err := os.ReadFile(schemas[0])
	if err != nil {
		return "", err
	}
	if name == "app" {
		switch {
		case strings.Contains(string(ddl), "writable SaaS ops source"):
			return demoFixtures["saas-ops"], nil
		case strings.Contains(string(ddl), "Contoso Retail"):
			return demoFixtures["contoso"], nil
		}
	}
	w := worldSpec{Name: "Evaluation"}
	dirs, err := os.ReadDir(filepath.Join(dir, "files"))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	for _, entry := range dirs {
		if entry.IsDir() && fixtureName.MatchString(entry.Name()) {
			w.FileSources = append(w.FileSources, worldFileSource{Name: entry.Name(), Root: filepath.Join("files", entry.Name())})
		}
	}
	return strings.Replace(renderWorldConfig(w), "  - name: app\n", "  - name: "+name+"\n", 1), nil
}
func demoConfig(dir string) (*serv.Config, error) {
	doc, err := demoDocument(dir)
	if err != nil {
		return nil, err
	}
	c, err := serv.NewConfig(doc, "yaml")
	if err != nil {
		return nil, err
	}
	for i, src := range c.Core.Sources {
		for key, spec := range src.Specs {
			for name, fixture := range demoFixtures {
				if !strings.HasPrefix(fixture, "app_name: "+c.AppName+"\n") {
					continue
				}
				b, readErr := examples.DemoAssets.ReadFile(name + "/specs/" + key + ".yaml")
				if readErr != nil {
					return nil, readErr
				}
				spec.Document = string(b)
				c.Core.Sources[i].Specs[key] = spec
			}
		}
	}
	c.Serv.DataDir, err = filepath.Abs(dir)
	if c.Auth.JWT.Secret == "" {
		c.Auth.Type = "jwt"
		c.Auth.JWT.Secret = newInstallSecret()
	}
	return c, err
}

func demoAssets(c *serv.Config) serv.Option {
	assets := map[string][]byte{}
	for name, doc := range demoFixtures {
		if !strings.HasPrefix(doc, "app_name: "+c.AppName+"\n") {
			continue
		}
		_ = fs.WalkDir(examples.DemoAssets, name, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := examples.DemoAssets.ReadFile(p)
			if err == nil {
				assets[strings.TrimPrefix(p, name+"/")] = data
			}
			return err
		})
		break
	}
	return serv.OptionDemoAssets(assets)
}
