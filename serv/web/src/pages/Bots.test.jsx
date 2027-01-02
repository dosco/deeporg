import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ConsoleProvider } from "@/components/Layout/console-context";
import Bots from "./Bots";
import Blueprints from "./Blueprints";

const team = {
  id: "agent_profile:fin", name: "Finance", author_ref: "bob", tier: "approved", revision: 3,
  description: "Review financial reports", content: "Use invoices", bot_scope: "team",
  knowledge: "Sales exclude tax.", skill_ids: ["skill:sales"], starters: ["Show sales"],
  checks: [{ question: "What were our sales?", expected: "Exclude tax." }],
};
const update = {
  ...team, id: "agent_profile:draft", name: "Finance v2", target_ref: team.id, catalog_revision: "3",
  tier: "observed", revision: 2, status: "recommended", author_ref: "alice",
};
let client;
afterEach(() => {
  cleanup();
  client.clear();
  vi.unstubAllGlobals();
});

function directory({ exchange = false, bots = [team], emptySkills = false, route = "/user/bots", review = false, shared = false, changes = {}, teamPublisher = false, accountPublisher = false, corrections = "", standing = false, ticketSLA = false, history = false, recurring = false, failSetup = "" } = {}) {
  const user = userEvent.setup();
  const requests = [];
  const invoice = { name: "overdue-invoices", version: "1.0.0", role: { id: "billing", skill: "invoice-review" }, metric: { id: "unpaid-invoices", window: "before" } };
  const drafts = [];
  let countMonitor = { active: false, revision: "count-0", state: "stopped" };
  let portfolio = { active: false, revision: "0", state: "stopped" };
  const portable = name => JSON.stringify({ blueprint: { ...invoice, name }, maximum: 3, digest: "v1", examples: [{}, {}, {}] });
  const release = { id: "team-release", version: "reviewed-version", digest: "v1", team: "team:fin", team_name: "Finance", maximum: 3, blueprint: { ...invoice, name: "monthly-bills" } };
  let teamReleases = teamPublisher ? [] : [release];
  if (history) teamReleases = [{ ...release, maximum: 7, can_manage: true }];
  const slaDefinition = { name: "ticket-sla", workflow: "ticket-sla/1", minimum: 2, digest: "sla-release-digest" };
  let slaMonitor = { active: false, revision: "sla-0", state: "stopped" };
  const revenueDefinition = { name: "revenue-operations", workflow: "revenue-operations/1", days: 45, percent: 8, digest: "standing-digest" };
  const workflowPlan = definition => ({ ...definition, steps: [
    { id: "handoff", name: "Ask Finance", output: "Private team review" },
    { id: "verdict", name: "Recheck the team’s result", requires: ["handoff"], output: "Limited verdict for the dispatch" },
    { id: "link", name: "Verify the ticket belongs to this dispatch", requires: ["verdict"], output: "Current ticket-to-dispatch link" },
    { id: "approval", name: "Review the delegated ticket goal in Inbox", requires: ["link"], output: "Approved priority and status transitions" },
  ] });
  if (standing) teamReleases = [{ id: "team-revenue", version: "standing-v1", team_name: "Finance", standing: revenueDefinition }];
  if (ticketSLA) teamReleases = [{ id: "team-sla", version: "sla-v1", team_name: "Support", standing: slaDefinition }];
  if (corrections === "publisher") {
    teamReleases = [{ ...release, can_review_corrections: true, corrections: [{ id: "suggestion", maximum: 7 }] }];
  }
  if (corrections === "recipient") {
    drafts.push({ ...JSON.parse(portable("local-bills")), maximum: 5, imported: true, team_origin: { ...release, version: "earlier" } });
    teamReleases = [{ ...release, maximum: 7, can_suggest: true }];
  }
  const policySuggestion = {
    action: "delegate", request_id: "draft-request", name: "West support escalation", limit: 20, expires_at: 1924905600,
    scope: { source: "app", table: "tickets", fields: ["priority"], from: "normal", to: "high" },
    action_policy: { field: "region", equals: "west", daily: 3, and: [{ field: "queue", equals: "support" }],
      then: [{ field: "status", from: "open", to: "escalated" }] },
  };
  const bootstrap = { account_directory: true, identity: { user_ref: "alice" }, account: { id: "17" } };
  vi.stubGlobal("fetch", vi.fn(async (url, options = {}) => {
    const payload = options.body ? JSON.parse(options.body) : {};
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    if (url.endsWith("/graphql")) {
      if (payload.query.includes("mutation")) {
        requests.push(payload.variables.input);
        return Response.json({ data: { gj_artifacts: { ...payload.variables.input, id: "new" } } });
      }
      return Response.json({ data: { gj_artifacts: payload.variables.kind === "skill"
        ? (emptySkills ? [] : [{ id: "skill:sales", name: "Sales totals", revision: 2, tier: "approved" }]) : bots } });
    }
    if (options.body) requests.push(payload);
    if (url.endsWith("/accounts/17/access/grants/preview")) return Response.json({ grant: payload, review: "new-proof" });
    if (failSetup && payload.action === failSetup) {
      failSetup = "";
      return Response.json({ error: "Setup interrupted." }, { status: 409 });
    }
    if (url.endsWith("/accounts/17/access/grants")) return Response.json({ grant: { ...payload, id: "policy-2", authority: 4 } });
    if (url.endsWith("?view=team")) {
      return Response.json({ teams: teamPublisher ? [{ id: "team:fin", name: "Finance" }] : [], releases: teamReleases, ...(accountPublisher && { can_share: true, can_publish_account: true }) });
    }
    if (url.includes("?view=team_history")) return Response.json({
      versions: [
        { team_origin: { version: teamReleases[0].version }, maximum: teamReleases[0].maximum },
        { team_origin: { version: "earlier-reviewed" }, maximum: 3 },
      ],
      adopters: [{ membership: "24", active: true, at: "2026-06-08T07:00:00Z" }],
    });
    if (url.endsWith("?view=standing&task=task%3Acheck")) {
      if (!options.body) return Response.json({
        rooms: [{ room: "finance", title: "Finance", version: "members-1", linked: countMonitor.revision === "linked" }],
        monitor: countMonitor, watches: [{ id: "count-clock", name: "Hourly · UTC" }], can_create: true,
        actions: [{ id: "grant-1", authority: 3, name: "Alert Finance", expires: 1924905600,
          scope: { source: "app", table: "queues", record: "41", fields: ["priority"], from: "normal", to: "high" } },
          { id: "policy-1", authority: 2, name: "US collections", expires: 1924905600, limit: 20,
            action_policy: { field: "region", equals: "US", daily: 3 },
            scope: { source: "app", table: "invoices", fields: ["priority"], from: "normal", to: "high" } },
          { id: "policy-2", authority: 4, name: "West support escalation", expires: 1924905600, limit: 20,
            action_policy: { field: "region", equals: "west", and: [{ field: "queue", equals: "support" }],
              then: [{ field: "status", from: "open", to: "escalated" }], daily: 3 },
            scope: { source: "app", table: "tickets", fields: ["priority"], from: "normal", to: "high" } }],
      });
      if (payload.action === "link" || payload.action === "unlink") {
        countMonitor = { ...countMonitor, revision: payload.action === "link" ? "linked" : "unlinked" };
        return Response.json(countMonitor);
      }
      if (payload.action === "clock") return Response.json({ ...countMonitor, clock: "count-clock" });
      const reading = { day: "2026-06-08", count: "1", breach: true, calculation: "Open invoices" };
      const plan = payload.monitor?.count.grant?.id === "policy-2";
      const policy = plan || payload.monitor?.count.grant?.id === "policy-1"
        ? { name: plan ? "West support escalation" : "US collections", expires: 1924905600, daily: 3, today: 1, used: 5, limit: 20, pending: 0, verified: 0, other: 0 } : undefined;
      if (payload.action === "preview") return Response.json({ ...countMonitor, reading, policy, state: "preview", review: "count-proof" });
      countMonitor = payload.action === "stop" ? { active: false, revision: "count-2", state: "stopped" } : {
        active: true, revision: "count-1", state: "investigating", incident: "case-1", checks: 1, cases: 1, recovered: 0,
        action_status: policy ? "daily_limit" : payload.monitor.count.grant ? "pending" : undefined,
        policy: policy && { ...policy, today: 3, used: 7, pending: 1, verified: 1, interrupted: plan ? 1 : 0 },
        mapping: payload.monitor, checked: "2026-06-08T07:00:00Z", next_check: "2026-06-08T08:00:00Z",
      };
      return Response.json({ ...countMonitor, reading: countMonitor.active ? reading : undefined });
    }
    if (url.endsWith("?view=running") && recurring) return Response.json({ can_monitor: true, assignments: [
      { task: "task:check", name: "overdue-invoices", kind: "report", state: "within_target", maximum: 5, monitoring: countMonitor.active },
    ] });
    if (url.endsWith("?view=running")) return Response.json({ assignments: history ? [
      { task: "task:locked", name: "local-bills", kind: "report", state: "within_target", shared_version: "earlier-reviewed",
        local_digest: "local-definition", checks: 3, within_target: 2, draft_calls: 1, draft_tokens: 120 },
      { task: "task:workflow", name: "packing-review", kind: "workflow", state: "executed", approvals: 1, verified: 1 },
    ] : [] });
    if (url.endsWith("?view=agent")) return Response.json({
      checks: [{ id: "task:check", name: "Check overdue invoices" }],
      sources: [{ id: "count-ref", kind: "metric", default_database: true, name: "Finance · Outstanding bills" },
        { id: "routine-ref", kind: "routine", name: "Weekly backlog" }],
    });
    if (url.endsWith("?view=exchange")) {
      const origin = { id: "listed", publisher: "northwind", version: 2, digest: "f".repeat(64), public_key: "a".repeat(64) };
      const name = "regional-check";
      const listing = { origin, name, available: true, metric: "unpaid-invoices", maximum: 3, listed_at: "2026-06-08" };
      if (!options.body) return Response.json({ items: exchange ? [listing] : [], admin: exchange, can_sign: exchange });
      const report = JSON.parse(portable(payload.name || name));
      const release = { ...origin, report, terms: "Private adaptation allowed." };
      if (payload.action === "adopt") drafts.push({ ...report, imported: true, origin });
      return Response.json({ release, review: "exchange-proof", applied: !!payload.review || payload.action === "report" });
    }
    if (url.includes("?view=standing&workflow=ticket-sla")) {
      if (!options.body) return Response.json({
        monitor: slaMonitor, watches: [{ id: "clock", name: "Every 15 minutes" }],
        roles: [{ id: "support", name: "Support" }],
        inputs: [{ id: "tickets", name: "Tickets", fields: "id opened_at sla_due_at status resolved_at" }],
      });
      const reading = { day: "2026-06-08", tickets: { open: 3, breached: 2 }, breach: true };
      if (payload.action === "preview") return Response.json({ ...slaMonitor, reading, state: "preview", review: "sla-proof" });
      slaMonitor = {
        active: true, state: "investigating", revision: "sla-1", mapping: payload.monitor, checked: "2026-06-08T07:00:00Z",
        unpaid: 2, cases: 1, recovered: 0, verified: 0, checks: 1,
        blueprint: { definition: slaDefinition, origin: { ...payload.team_share, digest: slaDefinition.digest } },
      };
      return Response.json({ ...slaMonitor, reading });
    }
    if (url.endsWith("?view=revenue")) {
      if (!options.body) return Response.json({
        monitor: portfolio, watches: [{ id: "clock", name: "Daily" }],
        shareable: portfolio.active ? revenueDefinition : null,
        roles: [{ id: "billing", name: "Billing" }, { id: "accounts", name: "Account review" }, { id: "collections", name: "Collections" }],
        inputs: [
          { id: "invoices", name: "Invoices", fields: "customer_id due_date" }, { id: "customers", name: "Customer checks", fields: "dispute support" },
          { id: "rates", name: "Daily rates", fields: "base quote" }, { id: "payments", name: "Payments", fields: "invoice_id status" },
        ],
      });
      const reading = { day: "2026-06-08", percent: "52.9412", total: "212.50", overdue: "112.50", breach: true, blocked: 1,
        drafts: [{ invoice: "1", message: "Please review invoice 1." }] };
      if (payload.action === "preview") return Response.json({ ...portfolio, reading, state: "preview", review: "revenue-proof" });
      portfolio = payload.action === "stop" ? { active: false, revision: "2", state: "stopped" } : {
        active: true, state: "investigating", revision: "1", mapping: payload.revenue, checked: "2026-06-08T07:00:00Z",
        unpaid: 2, cases: 1, recovered: 0, verified: 0,
        next_check: "2026-06-09T07:00:00Z",
        blueprint: payload.team_share ? { definition: revenueDefinition, origin: { ...payload.team_share, digest: revenueDefinition.digest } } : undefined,
      };
      return Response.json({ ...portfolio, reading: portfolio.active ? reading : undefined });
    }
    if (url.endsWith("&work=ticket")) return Response.json({
      tasks: [{ id: "task-1", name: "Investigate this ticket" }],
      grants: ["priority", "status", "status"].map((field, index) => ({
        id: "grant-" + index, field, name: "Change " + field, authority: index + 2, subject: index === 2 ? "54" : "41", expires: 2000000000,
      })),
    });
    if (url.endsWith("?view=protocols")) {
      if (!options.body) return Response.json({ sources: [{ id: "app", name: "Sales" }], teams: [{ id: "team:fin", name: "Finance" }], checks: [{ id: "payment", name: "Payment" }] });
      if (payload.action === "review_workflow") return Response.json({ workflow: workflowPlan(payload.workflow), decision: "review" });
      return Response.json(payload.action === "prepare" ? { review: "local", summary: "Has payment cleared?" } : { id: "one", summary: "Sent." });
    }
    if (url.includes("/profiles/blueprints?")) return Response.json({
      can_monitor: recurring, metrics: [{ id: "published", name: "Unpaid invoices", dates: ["due"] }],
      assignments: drafts[0]?.epoch ? [{ id: "task:old", name: "Old invoice report", release: "v1" }] : requests.some(r => r.action === "activate") ? [{ id: "task:check", name: "Check overdue invoices", maximum: 5 }] : [],
    });
    if (url.endsWith("/profiles/blueprints")) {
      if (!options.body) return Response.json({ drafts: [...drafts], can_save: true, can_draft_policy: recurring, can_draft_recurring: recurring, can_export: true, can_manage: true });
      const name = payload.name || "monthly-bills";
      if (payload.action === "review_team_rollback") return Response.json({
        review: "rollback-proof", changes: [{ field: "Suggested maximum", before: "7", after: "3" }],
      });
      if (payload.action === "rollback_team") {
        teamReleases = [{ ...teamReleases[0], version: "restored-review", maximum: 3 }];
        return Response.json({ saved: true });
      }
      if (payload.standing && payload.action === "review_team_share") return Response.json({ standing: revenueDefinition, review: "standing-proof" });
      if (payload.workflow && payload.action === "review_team_share") return Response.json({ workflow: workflowPlan(payload.workflow), review: "workflow-proof" });
      if (payload.action === "review_team_share" || payload.action === "review_team_copy") {
        return Response.json({ file: JSON.parse(portable(payload.team_share.name || name)), review: "team-proof" });
      }
      if (payload.action === "share_team") {
        teamReleases = [payload.workflow ? { ...release, blueprint: undefined, workflow: workflowPlan(payload.workflow), can_withdraw: true } :
          { ...release, can_withdraw: true }];
        return Response.json({ saved: true });
      }
      if (payload.action === "suggest_correction") {
        teamReleases = [{ ...teamReleases[0], corrections: [{ id: "suggestion", maximum: payload.maximum, mine: true }] }];
        return Response.json({ saved: true });
      }
      if (payload.action === "review_correction") {
        return Response.json({ file: { ...JSON.parse(portable(name)), maximum: 7 }, review: "correction-proof" });
      }
      if (payload.action === "publish_correction") {
        teamReleases = [{ ...teamReleases[0], maximum: 7, version: "corrected", corrections: [] }];
        return Response.json({ saved: true });
      }
      if (payload.action === "request_skill") return Response.json({ id: "question_shared" });
      if (payload.action === "draft_blueprint" && payload.draft_kind === "recurring") {
        if (!payload.skill_request && !payload.instruction.includes("minutes")) return Response.json({ question: "How often should I check?" });
        if (payload.instruction?.includes("unclear") && !payload.mapping) return Response.json({
          question: "Which bot and skill should I use?", match: { source: "count-ref" },
        });
        const failed = payload.instruction?.includes("unsafe");
        const skill = payload.draft_skill || payload.improve_skill ? {
          id: "skill:private", name: "Support queue triage", description: "Use when the open ticket count crosses its limit.",
          content: "Open a case above 10 tickets. For tickets in the west region and support queue, ask for approval to raise priority from normal to high, then change status from open to escalated. Verify each change. Limit proposals to 3 a day and 20 total for 7 days. Close after two scheduled checks at 5 or fewer.",
          passed: !failed, expires_at: Math.floor(Date.now() / 1000) + 900,
          tests: [
            { situation: "No open case. Scheduled count is 10.", expected: "idle", actual: "idle" },
            { situation: "No open case. Scheduled count is 11.", expected: "review", actual: failed ? "execute" : "review" },
            { situation: "Open case with 0 consecutive recovery checks so far. Scheduled count is 5.", expected: "keep", actual: "keep" },
            { situation: "Open case with one recovery check so far. Scheduled count is 5.", expected: "close", actual: "close" },
            { situation: "Record filters, ordered changes, limits and duration", expected: "matches", actual: "matches" },
          ],
        } : undefined;
        if (payload.improve_skill) {
          skill.id = "skill:sales";
          skill.name = "Sales totals";
          skill.previous = { revision: 2, content: "Open above 20 tickets.", tests: skill.tests.map((test, i) =>
            i === 1 ? { ...test, actual: "idle" } : test) };
          skill.shared = { profile: team.id, bot: team.name, audience: "Everyone in this account" };
        }
        if (skill && payload.mapping?.profile === team.id) skill.shared = { profile: team.id, bot: team.name, audience: "Everyone in this account" };
        const actor = skill ? { profile: skill.shared?.profile || "default", skill: skill.id }
          : { profile: payload.mapping?.profile || team.id, skill: payload.mapping?.skill || "skill:sales" };
        const match = { source: payload.source || "count-ref", ...actor };
        if (payload.instruction?.includes("stale")) match.skill = "skill:removed";
        if (failed) return Response.json({ question: "This skill failed a test. Revise your request.", match, skill });
        return Response.json({ match, skill, policy: policySuggestion, hours: 168, review: "policy-proof",
          example: { value: "12", review: "task-proof" },
          recurring: { save_review: "save-proof", cron: "*/15 * * * *", zone: payload.zone, next: "2027-01-01T15:15:00Z",
            mapping: { ...actor, name: "support-backlog", release: "v1", maximum: 10, publication: "published" },
            count: { direction: "above", threshold: 10, recovery: 5, checks: 2 } },
        });
      }
      if (payload.action === "draft_blueprint" && payload.draft_kind === "action_policy") {
        if (!payload.instruction.includes("days")) return Response.json({ question: "How long should the policy last?" });
        return Response.json({ policy: policySuggestion, hours: 168, review: "policy-proof" });
      }
      if (payload.action === "draft_blueprint") return Response.json({
        name: "invoice-backlog", maximum: 3, example: { value: "1", summary: "One overdue invoice." },
        passed: true, review: "agent-proof",
      });
      if (payload.action === "adopt_team") {
        drafts.push({ ...JSON.parse(portable(payload.team_share.name)), imported: true, team_origin: release });
        return Response.json({ saved: true, name: payload.team_share.name });
      }
      if (payload.action === "reuse") return Response.json({ summary: "Prior count", review: "new-review", reused: {
        name, profile: team.id, skill: "skill:sales", publication: "published", date: "due", before: "2026-01-02", maximum: 4, release: "v2",
      } });
      if (payload.action === "compare" || payload.action === "apply") {
        const applied = payload.action === "apply";
        if (payload.change.operation === "shared_update") {
          const proposed = payload.change.resolution === "local" ? 5 : 7;
          if (applied) drafts[0] = { ...drafts[0], maximum: proposed, team_origin: teamReleases[0], epoch: 1 };
          return Response.json({ name, current: 5, base: 3, incoming: 7, proposed, conflict: true, digest: "v1", applied,
            review: payload.change.resolution ? "upgrade-proof" : "" });
        }
        const conflict = payload.change.operation === "update";
        const proposed = payload.change.resolution === "local" ? 3 : 6;
        if (applied) drafts[0] = { ...drafts[0], maximum: proposed, digest: "v2", epoch: 1 };
        return Response.json({ name, current: 3, base: 1, incoming: 6, proposed, conflict, digest: "v2", applied,
          assignments: !applied && payload.change.resolution ? { rows: [
            { task: "task:bp_1", maximum: 2, value: "4", before: "above", proposed: proposed >= 4 ? "within" : "above" },
          ] } : undefined,
          review: conflict && !payload.change.resolution ? "" : "release-proof" });
      }
      if (payload.action === "install" || payload.action === "save") {
        drafts.push({ ...JSON.parse(portable(name)), imported: payload.action === "install" });
      }
      if (["teach", "inspect", "review", "export", "save", "install"].includes(payload.action)) {
        return Response.json({ name, review: "proof", file: portable(name), passed: true });
      }
      if (payload.action === "example") return Response.json({ value: "1", summary: "One overdue invoice." });
    }
    if (url.endsWith("/profiles/blueprints")) return Response.json({
      summary: "One overdue invoice.", review: "review-1",
      ...(payload.action === "preview" ? {} : { task: "task:check", thread: "home" }),
    });
    if (url.endsWith("/access")) {
      const lead = url.endsWith("/default/access");
      return Response.json({ items: [
        { kind: "mcp", scope: "account", credential_scope: "account", audience: "labels", name: "Docs", target: "selected", ...(lead ? { reason: "custom_only" } : { tool_count: 2, write_count: 1 }) },
        { kind: "skill", scope: "installation", name: "Handbook", target: "all" },
        ...(lead ? [] : [{ reason: "missing_pin" }]),
      ] });
    }
    if (url.includes("?view=activity")) return Response.json({ events: [
      { action: "call", bot: team.id, actor: "24", account: "17", tool: "read_page", outcome: "healthy", id: "ext_1", at: "2026-12-29T12:00:00Z" },
      { action: "suspend", actor: "11", account: "17", outcome: "saved", id: "ext_2", at: "2026-12-29T12:10:00Z" },
    ] });
    if (url.includes("?view=connections")) return Response.json({ connections: [{ owner: "unique", member: "24", account: "17", stamp: "s1" }] });
    if (url.endsWith("/extensions")) return Response.json({
      revenue_operations: true, ...(ticketSLA && { standing_blueprints: ["revenue-operations/1", "ticket-sla/1"] }), blueprint_library: true, blueprint_protocols: true, blueprint_actions: true, blueprints: [invoice],
      writes_enabled: true,
      kinds: ["skill", "mcp", "knowledge", "instruction", "builtin", "bot"].map((name) => ({ name, label: name })),
      catalog: [
        { kind: "mcp", name: "Linear", auth: "oauth", url: "https://mcp.linear.app/mcp", target: "selected", description: "Work with issues." },
        { kind: "skill", name: "Briefing", description: "Before a meeting", content: "Check dates.", target: "custom" },
        { kind: "builtin", name: "remember", description: "Remember facts", target: "all" },
      ],
      label_options: review ? { access_revision: "42", labels: [{ id: "ops", name: "Operations" }] } : undefined,
      editable: review ? ["personal", "account"] : ["personal"],
      extensions: [
        { ...(shared && { credential_scope: "account", connected: true, connection_locked: true }), id: "ext_1", kind: "mcp", target: "selected", scope: "account", name: "Docs", auth: "oauth", url: "https://docs.example/mcp", version: "1", ...changes },
        { id: "ext_2", kind: "skill", target: "default", scope: "personal", name: "Refunds", content: "Check receipts.", version: "2" },
      ],
      reviews: review ? [{ id: "ext_3", kind: "mcp", name: "Orders", target: "custom", url: "https://orders.example/mcp", auth: "oauth", version: "3" }] : [],
    });
    if (url.endsWith("/publication")) return Response.json({
      can_publish: review, recommendations: review ? [update] : [],
      published: [{ ...team, audiences: [{ account_id: "17", label_id: "fin" }] }],
      targets: [{ id: "17", name: "Retail", access_revision: "11", labels: [{ id: "fin", name: "Finance team" }] }],
    });
    if (url.endsWith("/memory?choices=1")) return Response.json({ choices: [{ selection: "time-v2", content: "Use Pacific time." }] });
    if (url.endsWith("/memory")) return Response.json({
      enabled: true, can_suggest: true, memories: [{ id: "n1", content: "Use euros." }, { id: "n2", content: "Other note." }],
    });
    if (url.endsWith("/test")) return Response.json({ answer: "Sales are up." });
    throw Error("Unexpected URL " + url);
  }));
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap }}>
        <MemoryRouter initialEntries={[route]}>{route.startsWith("/user/blueprints") ? <Blueprints /> : <Bots />}</MemoryRouter>
      </ConsoleProvider>
    </QueryClientProvider>,
  );
  return { user, requests };
}

it("opens the same builder from the chat shortcut, pins skills and saves a private bot", async () => {
  const { user, requests } = directory({ route: "/user/bots?new=1", bots: [] });
  const form = within(await screen.findByRole("dialog"));
  await user.type(form.getByLabelText("Name"), "Revenue");
  await user.type(form.getByLabelText("Standing instructions"), "Use invoices");
  await user.click(await form.findByLabelText(/Sales totals/));
  await user.click(await form.findByLabelText(/Docs · MCP/));
  expect(form.queryByText(/Refunds/)).toBeNull();
  await user.click(form.getByText("Add a starter"));
  await user.type(form.getByLabelText("Starter 1"), "Show sales");
  await user.click(form.getByText("Save bot"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(requests).toEqual([expect.objectContaining({
    kind: "agent_profile", name: "Revenue", content: "Use invoices", skill_ids: ["skill:sales"], extension_ids: ["ext_1"], starters: ["Show sales"],
  })]);
  expect(requests[0]).not.toHaveProperty("tier");
});

it("keeps drafts out of the chat picker and copies only the chosen correction to a suggestion", async () => {
  const { user, requests } = directory({ bots: [team, update] });
  await screen.findByRole("heading", { name: team.name });
  expect(screen.queryByLabelText("Default bot")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Team" }));
  expect(screen.queryByText(update.name)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Details" }));
  await user.click((await screen.findAllByText("Suggest as bot knowledge"))[0]);
  expect(screen.getByLabelText("Knowledge")).toHaveValue("Sales exclude tax.\nUse euros.");
  await user.click(screen.getByText("Save draft"));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]).toMatchObject({ target_ref: team.id, catalog_revision: "3", knowledge: "Sales exclude tax.\nUse euros." });
  expect(JSON.stringify(requests)).not.toContain("Other note.");
});

it("tests both revisions separately and publishes only the reviewed draft to the existing label", async () => {
  const { user, requests } = directory({ review: true });
  await user.click(await screen.findByRole("button", { name: "Review (1)" }));
  await user.click(screen.getByRole("button", { name: "Review" }));
  const panel = within(await screen.findByRole("dialog"));
  expect(panel.getByLabelText("Finance team")).toBeChecked();
  expect(panel.getByLabelText("Everyone in Retail")).not.toBeChecked();
  await user.click(panel.getByText("Run published"));
  await user.click(panel.getByText("Run draft"));
  await waitFor(() => expect(panel.getAllByText("Sales are up.")).toHaveLength(2));
  await user.click(panel.getByText("Approve and publish"));
  await waitFor(() => expect(requests).toEqual([
    { revision: 3, question: team.checks[0].question },
    { revision: 2, question: team.checks[0].question },
    { action: "publish", id: update.id, revision: 2, audiences: [{ account_id: "17", label_id: "fin", access_revision: "11" }] },
  ]));
});

it("lets a member recommend a private skill without changing the account connector", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  const dialog = within(await screen.findByRole("dialog"));
  expect(await dialog.findByText("Only you")).toBeInTheDocument();
  await user.click(dialog.getByText("Manage"));
  await user.click(await dialog.findByText("Recommend for account"));
  await waitFor(() => expect(requests).toEqual([{ action: "recommend", id: "ext_2", version: "2" }]));
  expect(dialog.getAllByText("Remove")).toHaveLength(1);
  expect(dialog.queryByText("Approve for account")).toBeNull();
});

it("shows the exact connector and target before approving a recommendation", async () => {
  const { user, requests } = directory({ review: true });
  await user.click(await screen.findByRole("button", { name: /Capabilities.*1 to review/ }));
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(await dialog.findByText("Review (1)"));
  expect(await dialog.findByText(/orders.example/)).toBeInTheDocument();
  await user.click(dialog.getByText("Approve for account"));
  await waitFor(() => expect(requests).toEqual([{ action: "publish", id: "ext_3", version: "3" }]));
});

it("keeps connector setup separate from private sign-in and warns before changing its target", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", review: true });
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(await dialog.findByText("Add"));
  await user.selectOptions(await dialog.findByLabelText(/^Type/), "mcp");
  await user.selectOptions(dialog.getByLabelText(/^Scope/), "account");
  await user.type(dialog.getByLabelText("Capability name"), "Tracker");
  await user.type(dialog.getByLabelText("MCP server URL"), "https://tracker.example/mcp");
  await user.selectOptions(dialog.getByLabelText(/^Sign-in method/), "bearer");
  expect(dialog.queryByLabelText("Bearer token")).toBeNull();
  await user.click(dialog.getByText("Add connector"));
  await waitFor(() => expect(requests).toEqual([{
    action: "create", kind: "mcp", scope: "account", name: "Tracker", url: "https://tracker.example/mcp", auth: "bearer", target: "selected",
  }]));
  await dialog.findByText("Saved.");
  await user.click(dialog.getByText("Set up connection"));
  await user.selectOptions(dialog.getByLabelText("Target for Docs"), "default");
  expect(dialog.getByText(/disconnects all members/)).toBeInTheDocument();
  await user.click(dialog.getByText("Save target"));
  await waitFor(() => expect(requests[1]).toEqual({ action: "retarget", id: "ext_1", version: "1", target: "default" }));
});

it("uses the saved account and definition for an OAuth return and consumes the continuation once", async () => {
  const pending = { accountId: "17", id: "ext_1", version: "1", continuation: "sealed" };
  sessionStorage.setItem("mcp-return", JSON.stringify(pending));
  const { requests } = directory({ route: "/user/bots?state=return&code=example&iss=https%3A%2F%2Fauth.example" });
  await screen.findByText(/Connected. Choose the tools/);
  expect(requests).toEqual([{ action: "exchange", id: "ext_1", version: "1", continuation: "sealed", state: "return", issuer: "https://auth.example", code: "example" }]);
  expect(sessionStorage.getItem("mcp-return")).toBeNull();
});

it("rejects OAuth returns after switching accounts", async () => {
  sessionStorage.setItem("mcp-changed", JSON.stringify({ accountId: "99", id: "ext_1", version: "1", continuation: "sealed" }));
  const { requests } = directory({ route: "/user/bots?state=changed&code=test" });
  await screen.findByText(/account changed/);
  expect(requests).toEqual([]);
  expect(sessionStorage.getItem("mcp-changed")).toBeNull();
});

it("lets an admin choose an account connection and access labels while approving", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1" });
  await user.click(await within(await screen.findByRole("dialog")).findByText("Review (1)"));
  const approve = await screen.findByRole("button", { name: "Approve for account" });
  const review = within(approve.closest("article"));
  const owner = review.getByLabelText(/^Who connects/);
  expect(within(owner).queryByText("Setup admin")).toBeNull();
  await user.selectOptions(owner, "account");
  await user.selectOptions(review.getByLabelText(/^Who can use it/), "labels");
  expect(approve).toBeDisabled();
  await user.click(review.getByLabelText("Operations"));
  await user.click(review.getByLabelText("Restrict tools before anyone connects"));
  await user.type(review.getByLabelText("Allowed tool names"), "read_orders, read_orders");
  await user.click(approve);
  await waitFor(() => expect(requests).toEqual([{
    action: "publish", id: "ext_3", version: "3", credential_scope: "account", limited: true, tools: ["read_orders"],
    audience: "labels", label_ids: ["ops"], access_revision: "42",
  }]));
});

it("shows shared connector readiness without credential controls", async () => {
  const { user } = directory({ shared: true, route: "/user/bots?extensions=1" });
  const card = within(await screen.findByRole("article", { name: "Docs" }));
  expect(card.getByText("Connected")).toBeInTheDocument();
  expect(card.getByText("Shared in this account")).toBeInTheDocument();
  expect(card.getByText("Account settings locked")).toBeInTheDocument();
  await user.click(card.getByText("View details"));
  expect(screen.queryByText("Sign in with OAuth")).toBeNull();
  expect(screen.queryByText("Disconnect")).toBeNull();
});

it("explains access for the selected bot and switches to the primary bot without editing either", async () => {
  const { user, requests } = directory();
  await user.click(await screen.findByRole("button", { name: "Details" }));
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(dialog.getByRole("button", { name: "Effective access" }));
  expect(await dialog.findByText("Available (2)")).toBeInTheDocument();
  expect(dialog.getByText(/Limited by access label/)).toBeInTheDocument();
  expect(dialog.getByText("Account admin · Shared in this account · 2 tools · 1 write requires approval")).toBeInTheDocument();
  expect(dialog.getByText("Skill · Installation · Primary bot and all custom bots")).toBeInTheDocument();
  expect(dialog.getByText("Unavailable selection")).toBeInTheDocument();
  const select = dialog.getByRole("combobox", { name: "Preview access for" });
  expect(select).toHaveValue(team.id);
  await user.selectOptions(select, "default");
  expect(await dialog.findByText("Choose a custom bot to use this.")).toBeInTheDocument();
  expect(dialog.queryByText(/2 tools|Unavailable selection/)).toBeNull();
  await user.click(dialog.getByRole("button", { name: "Manage capabilities" }));
  expect(await dialog.findByRole("button", { name: "Library (2)" })).toBeInTheDocument();
  expect(requests).toEqual([]);
});

it("lets account admins narrow inherited tools and confirm membership revocation", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1",
    changes: { scope: "installation", can_govern: true, rule: { version: "rv" }, inherited: { limited: true, allowed: ["read_page"] } } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Connections"));
  await user.click(modal.getByText("Set up connection"));
  expect(modal.queryByLabelText("Target for Docs")).toBeNull();
  await user.click(modal.getByText(/Tool permissions ·/));
  expect(modal.getByText("Setup permits read_page.")).toBeInTheDocument();
  await user.click(modal.getByLabelText("Allow only listed tools"));
  const field = modal.getByLabelText("Allowed tool names");
  await user.type(field, "restricted");
  expect(modal.getByText("Save tool permissions")).toBeDisabled();
  await user.clear(field);
  await user.click(modal.getByLabelText("read_page"));
  await user.click(modal.getByText("Save tool permissions"));
  await modal.findByText("Tool permissions saved.");
  expect(requests[0]).toMatchObject({ action: "tool_policy", rule_version: "rv", limited: true, tools: ["read_page"] });
  await user.click(modal.getByText("Manage saved connections"));
  await user.click(await modal.findByText("Revoke"));
  expect(requests).toHaveLength(1);
  expect(modal.getByText(/Remove Docs access for Membership 24/)).toBeInTheDocument();
  await user.click(modal.getByText("Confirm revoke"));
  await waitFor(() => expect(requests[1]).toMatchObject({ action: "revoke", owner: "unique", stamp: "s1" }));
});

it("explains blocked tools to a member and checks or filters activity without exposing admin controls", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", changes: {
    revision: "g", available: ["read_page", "search"], tools: ["read_page"], connected: true, blocked_tools: ["search"],
    health: { status: "healthy", last_success: "2026-12-29T12:00:00Z" },
  } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Tools and settings"));
  expect(modal.getByRole("checkbox", { name: /search.*Blocked by admin/ })).toBeDisabled();
  expect(modal.queryByText("Suspend")).toBeNull();
  expect(modal.queryByText("Manage saved connections")).toBeNull();
  await user.click(modal.getByText("Check connection"));
  await waitFor(() => expect(requests[0]).toMatchObject({ action: "check", revision: "g" }));
  await user.click(modal.getByText("Activity"));
  expect(await modal.findByText("Docs · Tool call · read_page")).toBeInTheDocument();
  expect(modal.queryByText(/Member 24/)).toBeNull();
  await user.type(modal.getByLabelText("Filter activity on this page"), "finance");
  expect(modal.queryByText(/Refunds · Suspended/)).toBeNull();
  expect(modal.getByText(/Docs · Tool call/)).toBeInTheDocument();
});

it("explains when the admin policy blocks the entire selection", async () => {
  directory({ shared: true, route: "/user/bots?extensions=1", changes: { connected: false, tools_blocked: true } });
  const card = within(await screen.findByRole("article", { name: "Docs" }));
  expect(card.getByText("Tools blocked")).toBeInTheDocument();
  expect(card.getByText(/selected tools are blocked by admin policy/)).toBeInTheDocument();
  expect(card.queryByText(/Waiting for admin|Awaiting connection/)).toBeNull();
});

it("prefills a reviewed OAuth template without connecting or enabling writes automatically", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1" });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Catalog"));
  await user.type(modal.getByLabelText("Search catalog"), "issues");
  expect(modal.queryByText("Briefing")).toBeNull();
  await user.click(modal.getByText("Review template"));
  expect(modal.getByLabelText("MCP server URL")).toHaveValue("https://mcp.linear.app/mcp");
  expect(modal.getByLabelText(/^Scope/)).toHaveValue("account");
  const writes = modal.getByLabelText("Allow write tools with approval");
  expect(writes).not.toBeChecked();
  expect(requests).toEqual([]);
  await user.click(writes);
  await user.click(modal.getByText("Add connector"));
  await waitFor(() => expect(requests[0]).toMatchObject({ name: "Linear", kind: "mcp", auth: "oauth", target: "selected", write_mode: "approval", scope: "account" }));
});

it("keeps personal catalog entries read-only and imports a reviewable knowledge snapshot", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Catalog"));
  await user.click(within(modal.getByRole("article", { name: "Linear" })).getByText("Review template"));
  expect(modal.queryByLabelText("Allow write tools with approval")).toBeNull();
  await user.selectOptions(modal.getByLabelText(/^Type/), "knowledge");
  await user.type(modal.getByLabelText("Capability name"), "Terms");
  await user.upload(modal.getByLabelText("Import reference text"), new File(["Fiscal May"], "terms.md", { type: "text/markdown" }));
  await waitFor(() => expect(modal.getByLabelText("Reference material")).toHaveValue("Fiscal May"));
  await user.click(modal.getByText("Add knowledge"));
  await waitFor(() => expect(requests[0]).toEqual({ action: "create", scope: "personal", name: "Terms", kind: "knowledge", content: "Fiscal May", target: "all" }));
});

it("selects primary memories for this bot without copying text into its definition", async () => {
  const { user, requests } = directory();
  await user.click(await screen.findByRole("button", { name: "Details" }));
  const mode = await screen.findByLabelText(/Memory for my chats with Finance/);
  expect(mode).toHaveValue("private");
  await user.selectOptions(mode, "selected");
  await user.click(await screen.findByLabelText("Use Pacific time."));
  await user.click(screen.getByText("Save memory settings"));
  await waitFor(() => expect(requests).toEqual([{ mode: "selected", selected: ["time-v2"] }]));
});

it("creates an account bot with a selected connector and an explicit distribution", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1",
    changes: { restricted: true, audience: "labels", label_ids: ["ops"] } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Add"));
  await user.selectOptions(modal.getByLabelText(/^Type/), "bot");
  await user.selectOptions(modal.getByLabelText(/^Scope/), "account");
  await user.selectOptions(modal.getByLabelText(/^Distribution/), "available");
  await user.type(modal.getByLabelText("Capability name"), "Research");
  await user.type(modal.getByLabelText("Bot instructions"), "Find the original document.");
  expect(modal.getByLabelText(/^Include Docs/)).toBeDisabled();
  await user.selectOptions(modal.getByLabelText(/^Who can use it/), "labels");
  await user.click(modal.getByLabelText("Operations"));
  await user.click(modal.getByLabelText(/^Include Docs/));
  await user.click(modal.getByText("Add bot"));
  await waitFor(() => expect(requests[0]).toMatchObject({
    action: "create", kind: "bot", scope: "account", target: "available", name: "Research",
    content: "Find the original document.", bot: { extension_ids: ["ext_1"] }, audience: "labels", label_ids: ["ops"],
  }));
});

it("adds an optional bot without changing the primary bot", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", changes: {
    kind: "bot", target: "available", name: "Research", content: "Check sources.",
  } });
  await user.click(await screen.findByText("Add to my bots"));
  await waitFor(() => expect(requests[0]).toMatchObject({ action: "assign", id: "ext_1", version: "1" }));
});

it("sends only the reviewed dispatch reference and assignment", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  await user.click(await screen.findByText("Catalog"));
  const card = within(await screen.findByRole("article", { name: "Dispatch checks" }));
  await user.click(card.getByText("Set up a check"));
  for (const [label, id] of [[/^Bot for Shipping/, team.id], [/^Pinned skill/, "skill:sales"], [/^Dispatch source/, "app"], [/^Required check/, "payment"], [/^Team to ask/, "team:fin"]]) {
    await user.selectOptions(await card.findByLabelText(label), id);
  }
  const number = card.getByLabelText("Dispatch number");
  await user.type(number, "7001");
  await user.click(card.getByText("Review question"));
  expect(await card.findByText("Send to team")).toBeInTheDocument();
  await user.click(card.getByRole("button", { name: "Edit check" }));
  await user.type(card.getByLabelText("Dispatch number"), "2");
  expect(card.queryByText("Send to team")).toBeNull();
  await user.click(card.getByText("Review question"));
  await user.click(await card.findByText("Send to team"));
  expect(await card.findByText("Open Inbox")).toHaveAttribute("href", "/user/inbox");
  expect(requests.at(-1)).toEqual({ action: "ask", review: "local", protocol: {
    profile: team.id, skill: "skill:sales", subject: "70012", source: "app", check: "payment", team: "team:fin",
  } });
});

it("previews a Blueprint with local bindings and saves only the reviewed mapping", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1" });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Catalog"));
  const report = within(await modal.findByRole("article", { name: "Overdue invoices" }));
  await user.click(report.getByText("Try here"));
  await user.selectOptions(await report.findByLabelText(/^Bot for billing/), team.id);
  await user.selectOptions(report.getByLabelText(/^Pinned skill/), "skill:sales");
  await user.selectOptions(report.getByLabelText(/^Published count/), "published");
  await user.selectOptions(report.getByLabelText(/^Date column/), "due");
  fireEvent.change(report.getByLabelText(/^Due before/), { target: { value: "2026-03-02" } });
  await user.click(report.getByText("Preview count"));
  expect(await report.findByText("One overdue invoice.")).toBeInTheDocument();
  await user.click(report.getByText("Edit assignment"));
  fireEvent.change(report.getByLabelText(/^Maximum count/), { target: { value: "1" } });
  expect(report.queryByText("Save task and post report")).toBeNull();
  await user.click(report.getByText("Preview count"));
  await user.click(await report.findByText("Save task and post report"));
  expect(requests[2]).toEqual({ action: "activate", review: "review-1", mapping: {
    name: "overdue-invoices", profile: team.id, skill: "skill:sales", maximum: 1, publication: "published", date: "due", before: "2026-03-02",
  } });
  expect(await report.findByText("Open report in chat")).toHaveAttribute("href", "/user/agent?thread=home");
  await user.click(await report.findByText("Run again"));
  expect(requests[3]).toEqual({ action: "run", task: "task:check" });
});

it("rehearses a file before installing a private draft and requires local mappings", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  await user.click(await screen.findByText("Catalog"));
  await user.click(await screen.findByText("Import a Blueprint"));
  const upload = screen.getByLabelText("Blueprint JSON file");
  await user.upload(upload, new File(["x".repeat(8193)], "large.json", { type: "application/json" }));
  expect(screen.getByRole("alert")).toHaveTextContent("8 KB");
  expect(requests).toEqual([]);
  await user.upload(upload, new File(["file contents"], "monthly.json", { type: "application/json" }));
  expect(await screen.findByText(/Publisher unverified/)).toBeInTheDocument();
  expect(requests).toEqual([{ action: "inspect", file: "file contents" }]);
  await user.click(screen.getByText("Save private draft"));
  const item = within(await screen.findByRole("article", { name: "Monthly bills" }));
  expect(item.queryByText("Review export")).toBeNull();
  await user.click(item.getByText("Try here"));
  expect(await item.findByLabelText("Maximum count on target")).toHaveValue(3);
  expect(item.getByLabelText(/^Bot for/)).toHaveValue("");
  expect(requests[1]).toMatchObject({ action: "install", review: "proof" });
  expect(requests).toHaveLength(2);
});

it("tests the corrected target before saving and reviews a separate outgoing file", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  requests.push({ action: "activate" });
  await user.click(await screen.findByText("Catalog"));
  await user.click(await screen.findByText("Try here"));
  await user.click(await screen.findByText("Teach from this check"));
  await user.type(await screen.findByLabelText("Shareable name"), "monthly-bills");
  await user.type(screen.getByLabelText("Corrected maximum"), "3");
  await user.click(screen.getByText("Test correction"));
  expect(await screen.findByText(/Verified count of 1/)).toBeInTheDocument();
  expect(requests[2]).toEqual({ action: "teach", task: "task:check", name: "monthly-bills", maximum: 3, expected: "1" });
  await user.click(screen.getByText("Save corrected draft"));
  expect(requests[3]).toMatchObject({ action: "save", review: "proof" });
  await user.click(await screen.findByText("Review export"));
  expect(await screen.findByText("Approve and download")).toBeInTheDocument();
  expect(requests.at(-1)).toEqual({ action: "review", name: "monthly-bills" });
});
it("pairs two grants for the same ticket and only proposes a plan", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  await user.click(await screen.findByText("Catalog"));
  const card = within(await screen.findByRole("article", { name: "Ticket escalation" }));
  await user.click(card.getByText("Plan an escalation"));
  for (const [field, id] of [[/^Bot for Support/, team.id], [/^Pinned skill/, "skill:sales"], [/^Open task/, "task-1"], [/^Priority permission/, "grant-0"]]) {
    await user.selectOptions(await card.findByLabelText(field), id);
  }
  expect(card.getByText("Propose escalation")).toBeDisabled();
  expect(card.queryByText(/#54/)).toBeNull();
  await user.selectOptions(card.getByLabelText(/^Escalation permission/), "grant-1");
  await user.click(card.getByText("Propose escalation"));
  expect(await card.findByText("Review in Inbox")).toHaveAttribute("href", "/user/inbox");
  expect(requests).toEqual([{ action: "propose_escalation", protocol: {
    task: "task-1", profile: team.id, skill: "skill:sales", subject: "41",
    grants: [{ id: "grant-0", authority: 2 }, { id: "grant-1", authority: 3 }],
  } }]);
});

it("reviews a private portfolio, invalidates a changed review and stops monitoring", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  await user.click(await screen.findByText("Catalog"));
  const card = within(await screen.findByRole("article", { name: "Revenue Operations" }));
  await user.click(card.getByText("Open portfolio"));
  for (const bot of await card.findAllByLabelText(/^Bot for /)) await user.selectOptions(bot, team.id);
  for (const skill of card.getAllByLabelText(/^Pinned skill/)) await user.selectOptions(skill, "skill:sales");
  await user.selectOptions(card.getByLabelText(/^Time-limited schedule/), "clock");
  await user.click(card.getByText("Review calculation and policy"));
  expect(await card.findByText(/52.9412% overdue/)).toBeVisible();
  expect(card.queryByText(/Request approval/)).toBeNull();
  await user.click(card.getByText("Edit settings"));
  await user.type(card.getByLabelText("Invoices"), "_us");
  expect(card.queryByText("Start monitoring")).toBeNull();
  await user.click(card.getByText("Review calculation and policy"));
  await user.click(await card.findByText("Start monitoring"));
  expect(requests.at(-1)).toMatchObject({ action: "activate", review: "revenue-proof", revenue: { mode: "draft", invoices: "app.invoices_us", watch: "clock" } });
  expect(await card.findByText(/Open case/)).toBeVisible();
  await user.click(card.getByText("Stop monitoring"));
  expect(requests.at(-1)).toMatchObject({ action: "stop", expected: "1" });
});
it("compares updates, resolves conflicting maxima and applies only the reviewed choice", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  await user.click(await screen.findByText("Catalog"));
  await user.click(await screen.findByText("Import a Blueprint"));
  await user.upload(screen.getByLabelText("Blueprint JSON file"), new File(["original"], "one.json", { type: "application/json" }));
  await user.click(await screen.findByText("Save private draft"));
  const report = within(await screen.findByRole("article", { name: "Monthly bills" }));
  await user.click(report.getByText("Manage releases"));
  await user.upload(report.getByLabelText(/^Updated Blueprint JSON/), new File(["new"], "two.json", { type: "application/json" }));
  await user.click(report.getByText("Compare releases"));
  expect(await report.findByText(/The source maximum was 1/)).toBeVisible();
  expect(report.queryByText("Update private copy")).toBeNull();
  await user.click(report.getByText("Keep local maximum"));
  expect(await report.findByText(/Maximum 3 → 3/)).toBeVisible();
  await user.click(report.getByText("Reconsider maximum"));
  await user.click(await report.findByText("Use incoming maximum"));
  expect(await report.findByText(/Maximum 3 → 6/)).toBeVisible();
  await user.click(report.getByText("Release comparison and checks"));
  expect(report.getByText("Current count · 4")).toBeVisible();
  expect(report.getByText("Reviewed maximum 2 · Above target")).toBeVisible();
  expect(report.getByText("Proposed maximum 6 · Within target")).toBeVisible();
  expect(requests.some(r => r.action === "apply")).toBe(false);
  await user.click(report.getByText("Update private copy"));
  expect(await screen.findByText(/Suggested maximum 6/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ name: "monthly-bills", action: "apply", change: { operation: "update", resolution: "incoming" }, file: "new", review: "release-proof" });
  const updated = within(screen.getByRole("article", { name: "Monthly bills" }));
  await user.click(updated.getByText("Try here"));
  await user.click(await updated.findByText("Preview with current release"));
  expect(await updated.findByText("Prior count")).toBeVisible();
  await user.click(updated.getByText("Count and assignment settings"));
  expect(updated.getByText(/Maximum 4/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "reuse", name: "monthly-bills", task: "task:old", expected: "v2" });
});
it("keeps standing Blueprints available in the Catalog alongside signed file exchange", async () => {
  const { user } = directory({ route: "/user/bots?extensions=1", exchange: true, ticketSLA: true });
  await user.click(await screen.findByText("Catalog"));
  expect(await screen.findByRole("article", { name: "Ticket SLA" })).toBeVisible();
  expect(screen.getAllByRole("article", { name: "Revenue Operations" })).toHaveLength(1);
  expect(await screen.findByText("Blueprint Exchange")).toBeVisible();
});

it("inspects an Exchange release, adopts privately and flags a problem locally", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", exchange: true });
  await user.click(await screen.findByText("Catalog"));
  await user.click(await screen.findByText("Blueprint Exchange"));
  await user.type(screen.getByLabelText("Search the Exchange"), "northwind");
  const entry = within(screen.getByRole("article", { name: "regional-check release 2" }));
  await user.click(entry.getByText("Inspect verified release"));
  expect(await entry.findByText("Private adaptation allowed.")).toBeVisible();
  expect(requests).toEqual([{ action: "inspect", id: "listed" }]);
  await user.click(entry.getByText("Save private copy"));
  const local = within(await screen.findByRole("article", { name: "Regional check" }));
  expect(local.getByText(/Source release 2/)).toBeVisible();
  expect(local.queryByText("Publish to Blueprint Exchange")).toBeNull();
  expect(requests.at(-1)).toEqual({ action: "adopt", id: "listed", review: "exchange-proof" });
  await user.click(entry.getByText("Report a problem"));
  await user.selectOptions(entry.getByLabelText("Reason"), "identity");
  await user.click(entry.getByText("Report locally"));
  expect(await entry.findByText(/Reported to this installation/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "report", reason: "identity", id: "listed" });
});

it("requires a separately supplied key and review before listing a signed release", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", exchange: true });
  await user.click(await screen.findByText("Catalog"));
  await user.click(await screen.findByText("Blueprint Exchange"));
  await user.click(screen.getByText("Curate a release or withdrawal"));
  await user.upload(screen.getByLabelText("Signed Exchange JSON"), new File(["package"], "report.json", { type: "application/json" }));
  await user.click(screen.getByText("Check signature and examples"));
  expect(requests).toHaveLength(0);
  await user.type(screen.getByLabelText("Expected publisher"), "northwind");
  fireEvent.change(screen.getByLabelText("Verified public key"), { target: { value: "a".repeat(64) } });
  await user.click(screen.getByText("Check signature and examples"));
  await user.click(await screen.findByText("List for this installation"));
  expect(requests.at(-1)).toEqual({ action: "curate", publisher: "northwind", public_key: "a".repeat(64), file: "package", review: "exchange-proof" });
  expect(await screen.findByText("Catalog updated.")).toBeVisible();
});
it("requires a separate external publication review for a taught report", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", exchange: true });
  requests.push({ action: "activate" });
  await user.click(await screen.findByText("Catalog"));
  const original = within(await screen.findByRole("article", { name: "Overdue invoices" }));
  await user.click(original.getByText("Try here"));
  await user.click(await original.findByText("Teach from this check"));
  await user.type(await original.findByLabelText("Shareable name"), "monthly-bills");
  await user.type(original.getByLabelText("Corrected maximum"), "3");
  await user.click(original.getByText("Test correction"));
  await user.click(await original.findByText("Save corrected draft"));
  const report = within(await screen.findByRole("article", { name: "Monthly bills" }));
  await user.click(report.getByText("Publish to Blueprint Exchange"));
  await user.type(report.getByLabelText("Publisher name"), "northwind");
  await user.click(report.getByText("Review external publication"));
  expect(await report.findByText("Private adaptation allowed.")).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "publish", name: "monthly-bills", publisher: "northwind" });
  await user.click(report.getByText("Authorize distribution and sign"));
  expect(requests.at(-1)).toMatchObject({ action: "publish", review: "exchange-proof" });
  expect(await report.findByText(/Signed and listed/)).toBeVisible();
});

it("opens an adopted team report in the ordinary Blueprint setup", async () => {
  const { user, requests } = directory({ route: "/user/blueprints" });
  const chooser = within(screen.getByRole("group", { name: "Blueprint libraries" }));
  await user.click(chooser.getByRole("button", { name: "Team" }));
  const shared = within(await screen.findByRole("article", { name: "monthly bills from Finance" }));
  expect(shared.queryByText("Withdraw from team")).toBeNull();
  await user.click(shared.getByRole("button", { name: "Try here" }));
  await user.clear(shared.getByLabelText("Private copy name"));
  await user.type(shared.getByLabelText("Private copy name"), "europe-bills");
  await user.click(shared.getByRole("button", { name: "Review private copy" }));
  await user.click(await shared.findByRole("button", { name: "Save private copy" }));
  const adopted = within(await screen.findByRole("article", { name: "europe bills" }));
  expect(adopted.getByText(/Private copy of a shared release/)).toBeVisible();
  expect(await adopted.findByLabelText("Maximum count on target")).toHaveValue(3);
  expect(adopted.getByLabelText(/^Bot for/)).toHaveValue("");
  expect(requests).toEqual([
    { action: "review_team_copy", team_share: { id: "team-release", version: "reviewed-version", name: "europe-bills" } },
    { action: "adopt_team", team_share: { id: "team-release", version: "reviewed-version", name: "europe-bills" }, review: "team-proof" },
  ]);
});

it("shares a taught report only after reviewing the chosen team and digest", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", teamPublisher: true });
  const original = within(await screen.findByRole("article", { name: "overdue invoices" }));
  requests.push({ action: "activate" });
  await user.click(original.getByRole("button", { name: "Try here" }));
  await user.click(await original.findByText("Teach from this check"));
  await user.type(await original.findByLabelText("Shareable name"), "monthly-bills");
  await user.type(original.getByLabelText("Corrected maximum"), "3");
  await user.click(original.getByText("Test correction"));
  await user.click(await original.findByText("Save corrected draft"));
  const draft = within(await screen.findByRole("article", { name: "monthly bills" }));
  await user.click(draft.getByText("Share with a team"));
  await user.click(draft.getByRole("button", { name: "Review team share" }));
  expect(requests.at(-1)).toEqual({ action: "review_team_share", name: "monthly-bills", expected: "v1", team_share: { team: "team:fin" } });
  await user.click(await draft.findByRole("button", { name: "Share with Finance" }));
  expect(await draft.findByText(/Shared with Finance/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "share_team", name: "monthly-bills", expected: "v1", team_share: { team: "team:fin" }, review: "team-proof" });
});

it("teaches a published count manually or drafts from a routine without copying its schedule", async () => {
  const { user, requests } = directory({ route: "/user/blueprints" });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft from a check or count"));
  const check = await agent.findByLabelText("Verified check");
  await user.selectOptions(check, "count-ref");
  await user.click(agent.getByText("Set the target manually"));
  expect(requests.at(-1)).toEqual({ action: "example", source: "count-ref" });
  await user.type(await agent.findByLabelText("Shareable name"), "bill-count");
  await user.type(agent.getByLabelText("Maximum count"), "0");
  await user.click(agent.getByText("Test target"));
  expect(requests.at(-1)).toEqual({ action: "teach", source: "count-ref", name: "bill-count", maximum: 0, expected: "1" });
  await agent.findByText("Save Blueprint draft");
  await user.selectOptions(check, "routine-ref");
  expect(agent.queryByText("Save Blueprint draft")).toBeNull();
  await user.type(agent.getByLabelText("What should the draft capture?"), "Flag more than three.");
  await user.click(agent.getByText("Ask Blueprint Agent"));
  expect(requests.at(-1)).toEqual({ action: "draft_blueprint", source: "routine-ref", instruction: "Flag more than three." });
  await user.click(await agent.findByText("Save Blueprint draft"));
  expect(requests.at(-1)).toEqual({ action: "save", source: "routine-ref", name: "invoice-backlog", maximum: 3, expected: "1", review: "agent-proof" });
});

it("reviews a Blueprint Agent draft for the check selected in chat before saving or sharing", async () => {
  const { user, requests } = directory({ route: "/user/blueprints?check=task%3Acheck", teamPublisher: true, accountPublisher: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  const check = await agent.findByLabelText("Verified check");
  expect(check).toHaveValue("task:check");
  await user.type(agent.getByLabelText("What should the draft capture?"), "Reuse this check with a target of three.");
  await user.click(agent.getByRole("button", { name: "Ask Blueprint Agent" }));
  const save = await agent.findByRole("button", { name: "Save Blueprint draft" });
  expect(agent.getByLabelText("Shareable name")).toHaveValue("invoice-backlog");
  expect(agent.getByText(/Verified count of 1/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "draft_blueprint", task: "task:check", instruction: "Reuse this check with a target of three." });
  await user.click(save);
  expect(requests.at(-1)).toEqual({ action: "save", task: "task:check", name: "invoice-backlog", maximum: 3, expected: "1", review: "agent-proof" });
  const draft = within(await screen.findByRole("article", { name: "invoice backlog" }));
  await user.click(draft.getByText("Share Blueprint"));
  await user.selectOptions(draft.getByLabelText("Audience"), "member");
  await user.type(draft.getByLabelText(/Coworker/), "pat@example.com");
  await user.click(draft.getByRole("button", { name: "Review share" }));
  expect(requests.at(-1)).toMatchObject({ action: "review_team_share", team_share: { recipient: "pat@example.com" } });
  await user.selectOptions(draft.getByLabelText("Audience"), "account");
  await user.click(draft.getByRole("button", { name: "Review share" }));
  expect(requests.at(-1)).toMatchObject({ action: "review_team_share", team_share: { account_wide: true } });
  expect(requests.some(r => r.action === "share_team")).toBe(false);
});

it("suggests a correction and upgrades the existing copy with its local maximum", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", corrections: "recipient" });
  await user.click(screen.getByRole("button", { name: "Team" }));
  const release = within(await screen.findByRole("article", { name: "monthly bills from Finance" }));
  await user.click(release.getByText("Suggest a correction"));
  await user.type(release.getByLabelText("Proposed maximum"), "8");
  await user.click(release.getByRole("button", { name: "Send suggestion" }));
  expect(await release.findByText(/You suggested 8/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "suggest_correction", maximum: 8, team_share: { id: "team-release", version: "reviewed-version" } });
  await user.click(release.getByRole("button", { name: "Open private copy to review update" }));
  const copy = within(await screen.findByRole("article", { name: "local bills" }));
  await user.click(copy.getByText("Manage releases"));
  await user.click(copy.getByRole("button", { name: "Compare releases" }));
  await user.click(await copy.findByRole("button", { name: "Keep local maximum" }));
  expect(await copy.findByText(/Maximum 5 → 5/)).toBeVisible();
  await user.click(copy.getByRole("button", { name: "Update private copy" }));
  expect(requests.at(-1)).toMatchObject({
    action: "apply", name: "local-bills", expected: "reviewed-version", change: { operation: "shared_update", resolution: "local" }, review: "upgrade-proof",
  });
  expect(requests.some(r => ["adopt_team", "activate"].includes(r.action))).toBe(false);
  expect(await screen.findByText(/Suggested maximum 5/)).toBeVisible();
});

it("publishes a teammate correction after the publisher reviews its contents", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", corrections: "publisher" });
  await user.click(screen.getByRole("button", { name: "Team" }));
  const release = within(await screen.findByRole("article", { name: "monthly bills from Finance" }));
  expect(release.getByRole("heading", { name: "Suggested corrections (1)" })).toBeVisible();
  await user.click(release.getByRole("button", { name: "Review correction" }));
  const publish = await release.findByRole("button", { name: "Publish correction" });
  expect(requests.at(-1)).toMatchObject({ action: "review_correction", team_share: { id: "team-release", version: "reviewed-version", correction: "suggestion" } });
  await user.click(publish);
  expect(await screen.findByText(/Finance · Suggested maximum 7/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "publish_correction", review: "correction-proof" });
});

it("reviews a shared standing Blueprint with local bindings and opens its running monitor", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", standing: true, accountPublisher: true });
  await user.click(screen.getByRole("button", { name: "Team" }));
  await user.click(await screen.findByRole("button", { name: "Set up monitoring" }));
  const card = within(await screen.findByRole("article", { name: "Revenue Operations" }));
  expect(await card.findByLabelText("More than this many days overdue")).toHaveValue(45);
  expect(card.getByLabelText("Keep the overdue percentage below")).toHaveValue(8);
  for (const bot of card.getAllByLabelText(/^Bot for /)) await user.selectOptions(bot, team.id);
  for (const skill of card.getAllByLabelText(/^Pinned skill/)) await user.selectOptions(skill, "skill:sales");
  const currency = card.getByLabelText("Reporting currency");
  await user.clear(currency);
  await user.type(currency, "CAD");
  await user.selectOptions(card.getByLabelText("Time-limited schedule"), "clock");
  await user.click(card.getByRole("button", { name: "Review calculation and policy" }));
  expect(await card.findByText(/52.9412% overdue/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "preview", team_share: { id: "team-revenue", version: "standing-v1" }, revenue: { currency: "CAD", watch: "clock", mode: "draft" } });
  await user.click(card.getByRole("button", { name: "Start monitoring" }));
  expect(await screen.findByText(/Owned by you. Next check/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Running" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByText(/Shared release standing-dig/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "activate", review: "revenue-proof", team_share: { id: "team-revenue", version: "standing-v1" } });
  await user.click(screen.getByText("Share Blueprint"));
  await user.selectOptions(screen.getByLabelText("Audience"), "account");
  await user.click(screen.getByRole("button", { name: "Review share" }));
  await user.click(await screen.findByText("Shared definition and changes"));
  expect(screen.getByText(/Suggested limit 8%/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "review_team_share", standing: true, name: "revenue-operations", expected: "standing-digest" });
});

it("uses the shared standing monitor setup for a ticket SLA release", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", ticketSLA: true });
  await user.click(screen.getByRole("button", { name: "Team" }));
  await user.click(await screen.findByRole("button", { name: "Set up monitoring" }));
  const card = within(await screen.findByRole("article", { name: "Ticket SLA" }));
  expect(await card.findByLabelText("Open a case at this many breached tickets")).toHaveValue(2);
  const tickets = card.getByLabelText("Tickets");
  await user.clear(tickets);
  await user.type(tickets, "app.support_east");
  await user.selectOptions(card.getByLabelText("Bot for Support"), team.id);
  await user.selectOptions(card.getByLabelText("Pinned skill"), "skill:sales");
  await user.selectOptions(card.getByLabelText("Time-limited schedule"), "clock");
  await user.click(card.getByRole("button", { name: "Review calculation and policy" }));
  expect(await card.findByText(/2 breached tickets out of 3 unresolved/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "preview", team_share: { id: "team-sla", version: "sla-v1" },
    monitor: { tickets: "app.support_east", minimum: 2, watch: "clock", mode: "draft" } });
  await user.click(card.getByRole("button", { name: "Start monitoring" }));
  const running = within(await screen.findByRole("article", { name: "Ticket SLA" }));
  expect(await running.findByText(/2 tickets awaiting resolution evidence/)).toBeVisible();
  expect(running.getByText(/Shared release sla-release/)).toBeVisible();
});

it("reviews, shares and starts a workflow with a handoff before its delegated goal", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", teamPublisher: true });
  const builder = within(await screen.findByRole("article", { name: "Workflow Blueprint" }));
  await user.click(builder.getByRole("button", { name: "Choose workflow steps" }));
  await user.type(builder.getByLabelText("Workflow name"), "payment-ticket");
  await user.selectOptions(builder.getByLabelText("What happens next?"), "escalate");
  await user.click(builder.getByRole("button", { name: "Review workflow" }));
  const workflow = { name: "payment-ticket", check: "payment", outcome: "escalate" };
  await user.click(await builder.findByText("Workflow steps"));
  expect(builder.getByText("Verify the ticket belongs to this dispatch")).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "review_workflow", workflow });
  await user.click(builder.getByText("Share with a team"));
  await user.click(builder.getByRole("button", { name: "Review team share" }));
  await user.click(await builder.findByRole("button", { name: "Share with Finance" }));
  expect(await builder.findByText(/Shared with Finance/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "share_team", workflow, review: "workflow-proof" });
  await user.click(screen.getByRole("button", { name: "Team" }));
  await user.click(await screen.findByRole("button", { name: "Use workflow" }));
  const dispatch = within(await screen.findByRole("article", { name: "Dispatch checks" }));
  await user.click(dispatch.getByRole("button", { name: "Set up a check" }));
  await user.selectOptions(await dispatch.findByLabelText(/^Bot for Shipping/), team.id);
  await user.selectOptions(dispatch.getByLabelText(/^Pinned skill/), "skill:sales");
  await user.selectOptions(dispatch.getByLabelText("Dispatch source"), "app");
  await user.type(dispatch.getByLabelText("Dispatch number"), "7001");
  expect(dispatch.queryByLabelText("Required check")).toBeNull();
  await user.selectOptions(dispatch.getByLabelText("Team to ask"), "team:fin");
  await user.click(dispatch.getByRole("button", { name: "Review question" }));
  await user.click(await dispatch.findByRole("button", { name: "Send to team" }));
  expect(requests.at(-1)).toMatchObject({
    action: "ask", review: "local", team_share: { id: "team-release", version: "reviewed-version" },
    protocol: { subject: "7001", check: "payment", team: "team:fin" },
  });
  expect(requests.some(request => request.action === "propose_escalation")).toBe(false);
});

it("reviews a published rollback and shows the adopter’s pinned assignment and outcomes", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", history: true });
  await user.click(screen.getByRole("button", { name: "Team" }));
  const release = within(await screen.findByRole("article", { name: "monthly bills from Finance" }));
  await user.click(release.getByText("Release history and adopters"));
  expect(await release.findByText(/Membership 24/)).toBeVisible();
  await user.selectOptions(release.getByLabelText("Shared version"), "earlier-reviewed");
  await user.click(await release.findByRole("button", { name: "Compare with current" }));
  const comparison = await release.findByText("Compare release settings");
  expect(release.getByText("7 → 3")).not.toBeVisible();
  await user.click(comparison);
  expect(release.getByText("7 → 3")).toBeVisible();
  await user.click(release.getByRole("button", { name: "Publish reviewed version" }));
  expect(await screen.findByText(/Finance · Suggested maximum 3/)).toBeVisible();
  expect(requests.at(-1)).toEqual({ action: "rollback_team", team_share: { id: "team-release", version: "reviewed-version" },
    expected: "earlier-reviewed", review: "rollback-proof" });
  await user.click(screen.getByRole("button", { name: "Running" }));
  expect(await screen.findByText(/Shared version earlier-revi/)).toBeVisible();
  expect(screen.getByText("3 recorded checks · 2 within target")).toBeVisible();
  expect(screen.getByText(/1 model call · 120 tokens/)).toBeVisible();
  expect(screen.getByText("1 approval request · 1 verified outcome")).toBeVisible();
});


it("schedules a saved count, rechecks edits and manages its recovery in Running", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  requests.push({ action: "activate" });
  const card = within(await screen.findByRole("article", { name: "overdue invoices" }));
  await user.click(card.getByText("Try here"));
  await user.click(await card.findByText("Set up monitoring"));
  const monitor = within(await card.findByRole("article", { name: "Scheduled count" }));
  expect(await monitor.findByLabelText("Opening threshold")).toHaveValue(5);
  expect(monitor.getByLabelText("When the threshold is breached")).toHaveValue("");
  expect(monitor.queryByText("Reminder policy")).toBeNull();
  await user.click(monitor.getByText("Create a 30-day schedule"));
  await user.selectOptions(monitor.getByLabelText("Frequency"), "0 * * * *");
  await user.click(monitor.getByText("Create schedule in this time zone"));
  expect(requests.at(-1)).toMatchObject({ action: "clock", cron: "0 * * * *", name: "UTC" });
  await user.selectOptions(monitor.getByLabelText("Open a case when the count is"), "below");
  const recovery = monitor.getByLabelText("Recover at or above");
  await user.clear(recovery);
  await user.type(recovery, "7");
  await user.click(monitor.getByText("Review calculation and policy"));
  await monitor.findByText("Start monitoring");
  expect(requests.at(-1).monitor.count.grant).toBeUndefined();
  expect(monitor.queryByLabelText("When the threshold is breached")).toBeNull();
  await user.click(monitor.getByText("Edit settings"));
  await user.selectOptions(monitor.getByLabelText("When the threshold is breached"), "grant-1");
  expect(monitor.getByText("app.queues")).toBeVisible();
  expect(monitor.getByText(/allows one request/)).toBeVisible();
  expect(monitor.queryByText("Start monitoring")).toBeNull();
  const samples = monitor.getByLabelText("Checks required for recovery");
  await user.clear(samples);
  await user.type(samples, "2");
  expect(monitor.queryByText("Start monitoring")).toBeNull();
  await user.click(monitor.getByText("Review calculation and policy"));
  expect(await monitor.findByText("Open invoices")).toBeVisible();
  await user.click(monitor.getByText("Start monitoring"));
  expect(requests.at(-1)).toMatchObject({ action: "activate", review: "count-proof", monitor: {
    mode: "draft", watch: "count-clock", count: { direction: "below", threshold: 5, recovery: 7, checks: 2, grant: { id: "grant-1", authority: 3 } },
  } });
  expect(requests.at(-1).monitor.count.grant).toEqual({ id: "grant-1", authority: 3 });
  await monitor.findByText("Stop monitoring");
  await user.click(screen.getByRole("button", { name: "Running" }));
  const running = within(await screen.findByRole("article", { name: "Scheduled count" }));
  expect(await running.findByText("Open case")).toBeVisible();
  expect(running.getByText("0 of 2 recovery checks")).toBeVisible();
  expect(running.getByRole("link", { name: "Review in Inbox" })).toHaveAttribute("href", "/user/inbox");
  const destination = { room: "finance", version: "members-1" };
  await user.click(running.getByText("Post here"));
  expect(requests.at(-1)).toEqual({ action: "link", expected: "count-1", destination });
  await user.click(await running.findByText("Stop posting"));
  expect(requests.at(-1)).toEqual({ action: "unlink", expected: "linked", destination });
  await running.findByText("Post here");
  await user.click(running.getByText("Stop monitoring"));
  expect(requests.at(-1)).toMatchObject({ action: "stop", expected: "unlinked" });
});

it("reviews a reusable policy and attaches only the permission reference to a count", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  requests.push({ action: "activate" });
  const card = within(await screen.findByRole("article", { name: "overdue invoices" }));
  await user.click(card.getByText("Try here"));
  await user.click(await card.findByText("Set up monitoring"));
  const monitor = within(await card.findByRole("article", { name: "Scheduled count" }));
  await user.selectOptions(await monitor.findByLabelText("Time-limited schedule"), "count-clock");
  await user.selectOptions(monitor.getByLabelText("When the threshold is breached"), "policy-1");
  expect(monitor.getByText("region")).toBeVisible();
  expect(monitor.getByText(/Each record needs your approval/)).toBeVisible();
  await user.click(monitor.getByText("Review calculation and policy"));
  await user.click(await monitor.findByText("Action policy and permission"));
  expect(monitor.getByText("1 of 3")).toBeVisible();
  await user.click(monitor.getByText("Start monitoring"));
  expect(requests.at(-1).monitor.count.grant).toEqual({ id: "policy-1", authority: 2 });
  expect(JSON.stringify(requests.at(-1))).not.toContain("region");
  await user.click(await monitor.findByText("Case outcomes and policy limits"));
  expect(monitor.getByText("3 of 3")).toBeVisible();
  expect(monitor.getByText(/daily limit resets at midnight UTC/)).toBeVisible();
  expect(monitor.getByText("Awaiting approval")).toBeVisible();
  expect(monitor.getByText("Verified")).toBeVisible();
  expect(monitor.getByRole("link", { name: "Review in Inbox" })).toHaveAttribute("href", "/user/inbox");
});

it("reviews ordered steps once and shows interrupted plans separately from verified changes", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  requests.push({ action: "activate" });
  const card = within(await screen.findByRole("article", { name: "overdue invoices" }));
  await user.click(card.getByText("Try here"));
  await user.click(await card.findByText("Set up monitoring"));
  const monitor = within(await card.findByRole("article", { name: "Scheduled count" }));
  await user.selectOptions(await monitor.findByLabelText("Time-limited schedule"), "count-clock");
  await user.selectOptions(monitor.getByLabelText("When the threshold is breached"), "policy-2");
  await user.click(monitor.getByText("Review calculation and policy"));
  expect(await monitor.findByText("Review monitoring")).toBeVisible();
  expect(monitor.getByText("support")).not.toBeVisible();
  expect(monitor.getByRole("button", { name: "Start monitoring" })).toBeEnabled();
  await user.click(monitor.getByText("Action policy and permission"));
  expect(monitor.getByText("support")).toBeVisible();
  expect(monitor.getByText(/Approve one plan per record/)).toBeVisible();
  const steps = monitor.getAllByRole("listitem");
  expect(steps[0]).toHaveTextContent("priority");
  expect(steps[1]).toHaveTextContent("escalated");
  await user.click(monitor.getByText("Start monitoring"));
  expect(requests.at(-1).monitor.count.grant).toEqual({ id: "policy-2", authority: 4 });
  expect(JSON.stringify(requests.at(-1))).not.toMatch(/support|escalated/);
  await user.click(await monitor.findByText("Case outcomes and policy limits"));
  expect(monitor.getByText("Interrupted plans")).toBeVisible();
  expect(monitor.getByText(/Some steps may have committed/)).toBeVisible();
  expect(monitor.getByRole("link", { name: "Review in Inbox" })).toHaveAttribute("href", "/user/inbox");
});

it("reviews both parts from one request and waits for confirmation before starting the monitor", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByText("Try example"));
  const request = agent.getByLabelText(/What should the bot monitor/).value;
  await user.click(agent.getByText("Review Blueprint and policy"));
  await agent.findByText("Save and review monitor");
  expect(requests).toEqual([{ action: "draft_blueprint", draft_kind: "recurring", instruction: request,
    zone: expect.any(String) }]);
  expect(agent.getByText("Finance")).toBeVisible();
  expect(agent.getByText("Sales totals")).toBeVisible();
  expect(agent.getByText("Above 10")).toBeVisible();
  expect(agent.getByText("5 or lower")).toBeVisible();
  expect(agent.getByText("2 consecutive checks")).toBeVisible();
  expect(agent.getByText("Changes in order")).not.toBeVisible();
  await user.click(agent.getByText("Count and action policy"));
  expect(agent.getByText("Changes in order")).toBeVisible();
  await user.click(agent.getByText("Save and review monitor"));
  const start = await agent.findByText("Start monitoring");
  expect(requests.map(r => r.action)).toEqual(["draft_blueprint", "save", "activate", "delegate", "clock", "preview"]);
  expect(requests[1]).toMatchObject({ source: "count-ref", expected: "12", review: "save-proof", maximum: 10 });
  expect(requests[2]).toMatchObject({ mapping: { release: "v1", publication: "published" }, review: "task-proof" });
  expect(requests[3]).toMatchObject({ review: "policy-proof", request_id: "draft-request" });
  expect(requests[4]).toEqual({ action: "clock", name: requests[0].zone, cron: "*/15 * * * *" });
  const monitor = { mode: "draft", zone: requests[0].zone, watch: "count-clock", count: {
    direction: "above", threshold: 10, recovery: 5, checks: 2, grant: { id: "policy-2", authority: 4 },
  } };
  expect(requests[5]).toEqual({ action: "preview", monitor });
  await user.click(start);
  await waitFor(() => expect(screen.getByRole("button", { name: "Running" })).toHaveAttribute("aria-pressed", "true"));
  expect(requests.at(-1)).toMatchObject({ action: "activate", review: "count-proof", monitor });
  await user.click(await screen.findByText("Case outcomes and policy limits"));
  expect(screen.getByText("Interrupted plans")).toBeVisible();
});

it("tests a missing skill and requires private owner approval before saving the pair", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true, bots: [], emptySkills: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByText("Try example"));
  await user.click(agent.getByText("Draft Blueprint and test skill"));
  const trial = within(await agent.findByRole("region", { name: "Private skill review" }));
  expect(trial.getByText("5/5 passed")).toBeVisible();
  expect(trial.getByText(/Verify each change/)).not.toBeVisible();
  await user.click(trial.getByText("Read skill instructions"));
  expect(trial.getByText(/Verify each change/)).toBeVisible();
  await user.click(trial.getByText("Review test results"));
  expect(trial.getByText("Ask for approval")).toBeVisible();
  const save = agent.getByText("Save and review monitor");
  expect(save).toBeDisabled();
  expect(requests).toHaveLength(1);
  expect(requests[0]).toMatchObject({ draft_skill: true, action: "draft_blueprint" });
  const approve = agent.getByRole("checkbox", { name: /I approve saving/ });
  expect(agent.getByText(/Review expires at/)).toBeVisible();
  await user.click(approve);
  expect(save).toBeEnabled();
  expect(requests).toHaveLength(1);
  await user.click(save);
  await agent.findByText("Start monitoring");
  expect(requests[1]).toMatchObject({ action: "save", review: "save-proof", approved_skill: { id: "skill:private", passed: true } });
  expect(requests[2]).toMatchObject({ action: "activate", mapping: { profile: "default", skill: "skill:private" } });
  expect(requests.map(r => r.action)).toEqual(["draft_blueprint", "save", "activate", "delegate", "clock", "preview"]);
});

it("keeps failed tests out of setup and discards approval on revision", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByLabelText(/Draft and test a new skill/));
  const input = agent.getByLabelText(/What should the bot monitor/);
  await user.type(input, "Every 15 minutes, unsafe.");
  await user.click(agent.getByText("Draft Blueprint and test skill"));
  expect(await agent.findByText("4 of 5 tests passed")).toBeVisible();
  expect(agent.getByText("Expected ask for approval")).toBeVisible();
  expect(agent.queryByText("Save and review monitor")).toBeNull();
  expect(agent.queryByLabelText(/I approve saving/)).toBeNull();
  await user.clear(input);
  await user.click(agent.getByText("Try example"));
  await user.click(agent.getByText("Draft Blueprint and test skill"));
  await user.click(await agent.findByLabelText(/I approve saving/));
  await user.click(agent.getByText("Revise request"));
  await user.click(agent.getByText("Draft Blueprint and test skill"));
  expect(await agent.findByLabelText(/I approve saving/)).not.toBeChecked();
  expect(requests.map(r => r.action)).toEqual(Array(3).fill("draft_blueprint"));
});

it("keeps a matched count and lets the owner override the remaining choices before review", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  const input = await agent.findByLabelText(/What should the bot monitor/);
  await user.type(input, "Every 15 minutes, unclear role.");
  await user.click(agent.getByText("Review Blueprint and policy"));
  expect(await agent.findByText("Which bot and skill should I use?")).toBeVisible();
  expect(agent.queryByText("Save and review monitor")).toBeNull();
  expect(agent.getByLabelText("Published count")).toHaveValue("count-ref");
  await user.selectOptions(agent.getByLabelText("Bot for this count"), team.id);
  await user.click(agent.getByText("Review Blueprint and policy"));
  await user.click(await agent.findByText("Change selection"));
  expect(requests.at(-1)).toMatchObject({ source: "count-ref", mapping: { profile: team.id } });
  expect(agent.getByLabelText(/What should the bot monitor/)).toHaveValue("Every 15 minutes, unclear role.");
  expect(agent.getByLabelText("Pinned skill")).toHaveValue("skill:sales");
  await user.selectOptions(agent.getByLabelText("Bot for this count"), "default");
  expect(agent.getByLabelText("Pinned skill")).toHaveValue("");
  await user.selectOptions(agent.getByLabelText("Pinned skill"), "skill:sales");
  await user.click(agent.getByText("Review Blueprint and policy"));
  expect(await agent.findByText("My primary bot")).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ source: "count-ref", mapping: { profile: "default", skill: "skill:sales" } });
  expect(requests.map(r => r.action)).toEqual(Array(3).fill("draft_blueprint"));
});

it("blocks saving a match that no longer names the reviewed skill", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.type(await agent.findByLabelText(/What should the bot monitor/), "Check every 15 minutes, stale.");
  await user.click(agent.getByText("Review Blueprint and policy"));
  expect(await agent.findByRole("alert")).toHaveTextContent("Your count, bot or skill changed");
  expect(agent.queryByText("Save and review monitor")).toBeNull();
  expect(requests).toHaveLength(1);
});

it("preserves the request through clarification and retries only the unfinished setup", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true, failSetup: "preview" });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  const input = await agent.findByLabelText(/What should the bot monitor/);
  await user.type(input, "Watch support.");
  await user.click(agent.getByText("Review Blueprint and policy"));
  expect(await agent.findByText(/How often should I check/)).toBeVisible();
  await user.type(input, " Every 15 minutes.");
  await user.click(agent.getByText("Review Blueprint and policy"));
  await user.click(await agent.findByText("Revise request"));
  expect(agent.getByLabelText(/What should the bot monitor/)).toHaveValue("Watch support. Every 15 minutes.");
  await user.click(agent.getByText("Review Blueprint and policy"));
  await user.click(await agent.findByText("Save and review monitor"));
  expect(await agent.findByRole("alert")).toHaveTextContent("Monitoring has not started");
  expect(agent.queryByText("Start monitoring")).toBeNull();
  await user.click(agent.getByText("Retry setup"));
  await user.click(await agent.findByText("Edit settings"));
  expect(agent.getByLabelText("When the threshold is breached")).toHaveValue("policy-2");
  expect(agent.queryByText("Start monitoring")).toBeNull();
  expect(requests.slice(3).map(r => r.action)).toEqual(["save", "activate", "delegate", "clock", "preview", "preview"]);
});

it("does not repeat a schedule request after an uncertain response", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true, failSetup: "clock" });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByText("Try example"));
  await user.click(agent.getByText("Review Blueprint and policy"));
  await user.click(await agent.findByText("Save and review monitor"));
  expect(await agent.findByRole("alert")).toHaveTextContent("Check Running for the schedule");
  expect(agent.queryByText("Retry setup")).toBeNull();
  expect(requests.map(r => r.action)).toEqual(["draft_blueprint", "save", "activate", "delegate", "clock"]);
});

it("asks for missing details before saving a private policy through My access", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft an action policy"));
  expect(agent.queryByLabelText("Verified check")).toBeNull();
  const request = agent.getByLabelText(/What should happen/);
  await user.type(request, "Escalate west support tickets.");
  await user.click(agent.getByText("Draft policy for review"));
  expect(await agent.findByText(/How long should the policy last/)).toBeVisible();
  expect(agent.queryByText("Save policy")).toBeNull();
  await user.type(request, " For 7 days.");
  await user.click(agent.getByText("Draft policy for review"));
  const save = await agent.findByRole("button", { name: "Save policy" });
  expect(requests.at(-1)).toEqual({ action: "draft_blueprint", draft_kind: "action_policy", instruction: "Escalate west support tickets. For 7 days." });
  expect(agent.getByText("Match all conditions")).not.toBeVisible();
  await user.click(agent.getByText("Record changes, approval and limits"));
  expect(agent.getByText("Match all conditions")).toBeVisible();
  expect(agent.getByText("Changes in order")).toBeVisible();
  expect(agent.getByText(/Approve one plan per record/)).toBeVisible();
  expect(requests.some(r => r.action === "delegate")).toBe(false);
  await user.click(save);
  expect(await agent.findByText(/saved in My access/)).toBeVisible();
  expect(requests.at(-1)).toMatchObject({ action: "delegate", review: "policy-proof", request_id: "draft-request", limit: 20 });
  expect(requests.at(-1).instruction).toBeUndefined();
  expect(requests.some(r => ["activate", "save", "share_team"].includes(r.action))).toBe(false);
  await user.click(agent.getByText("Open Running"));
  expect(screen.getByRole("button", { name: "Running" })).toHaveAttribute("aria-pressed", "true");
});

it("drops the model proposal after editing and saves only a fresh policy review", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft an action policy"));
  await user.type(agent.getByLabelText(/What should happen/), "Support escalations for 7 days");
  await user.click(agent.getByText("Draft policy for review"));
  await user.click(await agent.findByText("Revise request"));
  expect(agent.getByLabelText(/What should happen/)).toHaveValue("Support escalations for 7 days");
  await user.click(agent.getByText("Draft policy for review"));
  await user.click(await agent.findByText("Edit policy"));
  expect(agent.queryByText("Save policy")).toBeNull();
  expect(agent.queryByLabelText("What can this task do?")).toBeNull();
  expect(agent.queryByLabelText("Data source")).toBeNull();
  expect(agent.getByText(/Default database/)).toHaveTextContent("app");
  expect(agent.getByLabelText("Filter field 2")).toHaveValue("queue");
  expect(agent.getByLabelText("Proposed value 2")).toHaveValue("escalated");
  expect(agent.getByLabelText("Hours of access")).toHaveValue(168);
  const name = agent.getByLabelText("Policy name");
  await user.clear(name);
  await user.type(name, "Weekend support");
  await user.click(agent.getByText("Review policy"));
  await user.click(await agent.findByText("Save policy"));
  expect(requests.at(-1)).toMatchObject({ action: "delegate", name: "Weekend support", review: "new-proof",
    action_policy: { automatic: false, and: [{ field: "queue", equals: "support" }], then: [{ field: "status", from: "open", to: "escalated" }] } });
  expect(requests.at(-1).request_id).not.toBe("draft-request");
  expect(await agent.findByText("Weekend support")).toBeVisible();
});

it("keeps count drafting available when personal action policies are unavailable", async () => {
  directory({ route: "/user/blueprints" });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  expect(agent.getByText("Draft from a check or count")).toBeVisible();
  expect(agent.queryByText("Draft an action policy")).toBeNull();
  expect(agent.queryByText("Draft a recurring Blueprint")).toBeNull();
});

it("sends a tested skill to a shared bot owner without saving or starting work", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true, bots: [{ ...team, skill_ids: [] }] });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByLabelText(/Draft and test a new skill/));
  await user.selectOptions(agent.getByLabelText("Bot for the new skill"), team.id);
  await user.click(agent.getByText("Try example"));
  await user.click(agent.getByText("Draft Blueprint and test skill"));
  const send = await agent.findByText("Request owner approval");
  expect(send).toBeDisabled();
  expect(agent.getByRole("region", { name: "Shared skill review" })).toBeVisible();
  const local = agent.getByText("Your private count, schedule and policy");
  expect(local.closest("details")).not.toHaveAttribute("open");
  await user.click(local);
  expect(agent.getByText("Change selection")).toBeVisible();
  expect(agent.queryByText("Save and review monitor")).toBeNull();
  await user.click(agent.getByLabelText(/ready to share/));
  await user.click(send);
  expect(await agent.findByText(/Sent to the owner/)).toBeVisible();
  expect(requests.map(r => r.action)).toEqual(["draft_blueprint", "request_skill"]);
  expect(requests[1]).toMatchObject({ review: "policy-proof", approved_skill: { shared: { profile: team.id } } });
});

it("reopens an approved shared skill with fresh setup proofs and no automatic saves", async () => {
  const { user, requests } = directory({ route: "/user/blueprints?skill_request=question_shared", recurring: true });
  expect(await screen.findByText("Shared skill approved")).toBeVisible();
  expect(screen.getByText("Save and review monitor")).toBeEnabled();
  await user.click(screen.getByText("Close draft"));
  await user.click(await screen.findByText("Draft a recurring Blueprint"));
  expect(await screen.findByText("Try example")).toBeVisible();
  expect(requests).toEqual([{ action: "draft_blueprint", draft_kind: "recurring", skill_request: "question_shared" }]);
});

it("compares an existing skill before requesting a revision with no setup writes", async () => {
  const { user, requests } = directory({ route: "/user/blueprints", recurring: true });
  const agent = within(await screen.findByRole("region", { name: "Blueprint Agent" }));
  await user.click(agent.getByText("Draft a recurring Blueprint"));
  await user.click(await agent.findByLabelText("Test and improve an existing skill"));
  await user.click(agent.getByText("Try example"));
  await user.click(agent.getByText("Test current skill"));
  expect(await agent.findByText("Stay closed → Ask for approval")).toBeVisible();
  await user.click(agent.getByText("Compare instructions"));
  expect(agent.getByText("Open above 20 tickets.")).toBeVisible();
  const send = agent.getByText("Request owner approval");
  expect(send).toBeEnabled();
  await user.click(send);
  expect(await agent.findByText("Sent to the skill owner")).toBeVisible();
  expect(requests.map(r => r.action)).toEqual(["draft_blueprint", "request_skill"]);
  expect(requests[0].improve_skill).toBe(true);
  expect(requests[1].approved_skill.previous.revision).toBe(2);
});
