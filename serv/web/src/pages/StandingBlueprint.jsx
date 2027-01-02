import React from "react";
import { useQuery, useMutation, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { CalendarClock, Inbox, ListTodo, RefreshCw, ShieldCheck, Gauge } from "@/components/icons";
import { RecordActionPolicy, RecordActionPolicySummary, PolicySection, policyDate } from "@/components/RecordActionPolicy";
import { CADENCES } from "@/lib/watchCadences";
import { Link } from "@/app/router";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { fetchJSON } from "../services/graphql";
import { blueprintEndpoint } from "./BlueprintFiles";
import { Actor, Choice } from "./BlueprintProtocol";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { BlueprintTeamShare } from "./BlueprintTeam";

const stack = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";
export const revenueWorkflow = "revenue-operations/1";
export const standingTemplates = {
  [revenueWorkflow]: {
    title: "Revenue Operations",
    scope: "The check covers up to 500 visible rows per input.",
    description: "Track the share of unpaid balances that are overdue. Review reminders privately and check whether customers paid.",
    open: "Open portfolio", hide: "Hide portfolio", schedule: "Create a 30-day watch at 9 AM in this zone",
    active: "Monitoring receivables", evidence: "payment evidence", record: "invoice", outcome: "payment",
    check: "Check balances now", policy: "Reminder policy", approve: "Approve each reminder in Inbox",
    connector: "Approved billing connector", drafts: "No reminders will be sent. Drafts stay private.",
    unavailable: "A required input or exchange rate could not be verified.", reviewStatus: "Reminder review",
    defaults: {
      billing: {}, accounts: {}, collections: {}, percent: 5, days: 30, currency: "USD",
      invoices: "app.invoices", customers: "app.customer_checks", rates: "app.rates", payments: "app.payments",
    },
    settings: [
      { key: "currency", label: "Reporting currency", pattern: "[A-Z]{3}" },
      { key: "days", label: "More than this many days overdue", type: "number", min: 1, max: 365 },
      { key: "percent", label: "Keep the overdue percentage below", type: "number", min: 1, max: 100 },
    ],
    targets: ["days", "percent"],
    goal: m => "Keep balances over " + m.days + " days past due below " + m.percent + "% of outstanding receivables.",
  },
  "ticket-sla/1": {
    title: "Ticket SLA",
    scope: "The check covers up to 500 unresolved tickets and tickets still tracked for evidence, combined.",
    description: "Find unresolved tickets past their SLA deadlines. Review escalations and check for recorded resolutions.",
    open: "Open monitor", hide: "Hide monitor", schedule: "Create a 30-day watch every 15 minutes",
    active: "Monitoring ticket deadlines", evidence: "resolution evidence", record: "ticket", outcome: "resolution",
    check: "Check ticket deadlines now", policy: "Escalation policy", approve: "Approve each escalation in Inbox",
    connector: "Approved support connector", drafts: "Escalation drafts stay private.",
    unavailable: "The ticket records or deadline evidence could not be verified.", reviewStatus: "Escalation review",
    defaults: { support: {}, minimum: 1, tickets: "app.support_tickets" },
    settings: [{ key: "minimum", label: "Open a case at this many breached tickets", type: "number", min: 1, max: 500 }],
    targets: ["minimum"],
    goal: m => "Open a case when " + m.minimum + " or more unresolved tickets reach their SLA deadlines.",
  },
};

// Use the same review, schedule, and case controls for every saved count.
const reportTemplate = {
  title: "Scheduled count", open: "Set up monitoring", hide: "Hide monitoring",
  description: "Use the saved report’s calculation, bot and skill. Only you receive case updates in Inbox.",
  active: "Monitoring the saved count", outcome: "recovery", check: "Check count now",
  unavailable: "The saved count could not be verified.", drafts: "The monitor checks the count and updates your Inbox.",
  goal: ({ count: c }) => {
    const high = c.direction === "above";
    const target = c.recovery + (high ? " or lower" : " or higher");
    const duration = c.checks === 1 ? "one check" : c.checks + " consecutive scheduled checks";
    return "Open a case " + c.direction + " " + c.threshold + ". Close it after " + duration + " at " + target + ".";
  },
};

function CountRules({ rule, change, locked }) {
  const high = rule.direction === "above";
  const field = (key, label, min, max) => <label>{label}
    <Input type="number" required min={min} max={max} step="1" value={rule[key]}
      onChange={e => change({ ...rule, [key]: e.target.value === "" ? "" : Number(e.target.value) })} />
  </label>;
  return <>
    {locked && <p>The open case keeps its original targets. Choose a schedule to resume checking it.</p>}
    <fieldset className={stack + " @lg:grid-cols-2"} disabled={locked}>
      <label>Open a case when the count is
        <Select value={rule.direction} onChange={e => change({ ...rule, direction: e.target.value })}>
          <option value="above">Above the threshold</option>
          <option value="below">Below the threshold</option>
        </Select>
      </label>
      {field("threshold", "Opening threshold", high ? 0 : 1, 1000000000)}
      {field("recovery", high ? "Recover at or below" : "Recover at or above", high ? 0 : rule.threshold, high ? rule.threshold : 1000000000)}
      {field("checks", "Checks required for recovery", 1, 30)}
      <p className="text-sm text-muted-foreground @lg:col-span-2">Recovery checks must be consecutive. A missed target or an unverified count resets progress.</p>
    </fieldset>
  </>;
}

function CountAction({ rule, actions, change }) {
  const selected = rule.grant && actions?.find(item => item.id === rule.grant.id && item.authority === rule.grant.authority);
  if (!actions?.length && !rule.grant) return <p>This monitor will notify you. To take action, you need a fixed data role and a count in the default database. In My access, choose Create action policy or delegate a single change to yourself without a schedule.</p>;
  return <>
    <label>When the threshold is breached
      <Select value={selected?.id || (rule.grant ? "unavailable" : "")} onChange={event => {
        const action = actions?.find(item => item.id === event.target.value);
        change({ ...rule, grant: action && { id: action.id, authority: action.authority } });
      }}>
        <option value="">Notify me only</option>
        {rule.grant && !selected && <option value="unavailable" disabled>Permission unavailable</option>}
        {actions?.map(item => <option key={item.id} value={item.id}>{item.action_policy ? "Action policy" : "Request approval"} · {item.name} · {item.scope.table} {item.scope.record}</option>)}
      </Select>
    </label>
    {selected?.action_policy ? <div className="rounded-xl bg-muted/60 p-4">
      <RecordActionPolicy policy={selected.action_policy} scope={selected.scope} limit={selected.limit} expires={selected.expires} />
    </div> : selected ? <FixedChange selected={selected} /> : rule.grant && <p role="alert">This permission changed. Choose another action or select Notify me only.</p>}
  </>;
}

function FixedChange({ selected }) {
  return <div className={stack + " rounded-xl bg-muted p-3 text-sm"}>
      <p>Change <strong>{selected.scope.source}.{selected.scope.table}</strong> record <strong>{selected.scope.record}</strong>, field <strong>{selected.scope.fields[0]}</strong> from “{selected.scope.from}” to “{selected.scope.to}”.</p>
      <p>If the count breaches the threshold, even on the first check, DeepORG asks for your approval in Inbox. This permission allows one request and expires {new Date(selected.expires * 1000).toLocaleString()}. DeepORG checks the count again before making the change.</p>
  </div>;
}

const when = date => new Date(date).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

function scheduleLabel(clock) {
  if (!clock?.cron) return clock?.name;
  const frequency = CADENCES.find(item => item.cron === clock.cron)?.label || clock.cron;
  return frequency + " · " + clock.zone;
}

function Budget({ policy, status }) {
  return <div className="grid gap-2">
    <div className="grid grid-cols-2 items-end gap-5">
      {[[policy.today, policy.daily, "Today (UTC)"], [policy.used, policy.limit, "Total"]].map(([used, limit, label]) =>
        <div key={label} className="grid gap-1.5">
          <div className="grid gap-x-1 text-[0.8125rem] @xs:flex @xs:items-baseline @xs:justify-between">
            <span className="text-muted-foreground">{label}</span><strong className="tabular-nums">{used} of {limit}</strong>
          </div>
          <div className="h-1.5 overflow-hidden rounded-full bg-foreground/10" aria-hidden="true">
            <div className={"h-full rounded-full " + (used >= limit ? "bg-warning" : "bg-brand")} style={{ width: Math.min(100, used * 100 / limit) + "%" }} />
          </div>
        </div>)}
    </div>
    {status === "daily_limit" && <p className="text-xs text-muted-foreground">The daily limit resets at midnight UTC. Monitoring continues.</p>}
    {status === "exhausted" && <p className="text-xs text-muted-foreground">All uses claimed. Monitoring continues.</p>}
  </div>;
}

export function CountTargets({ rule: c, clock, zone, progress }) {
  const above = c.direction === "above";
  return <dl className="grid grid-cols-2 gap-3 border-t pt-3 @lg:grid-cols-3">
    <div><dt className="text-xs text-muted-foreground">Open a case</dt><dd className="mt-1 font-semibold">{above ? "Above" : "Below"} {c.threshold}</dd></div>
    <div><dt className="text-xs text-muted-foreground">Recover</dt><dd className="mt-1 font-semibold">{c.recovery} or {above ? "lower" : "higher"}</dd>
      <dd className="mt-0.5 text-xs">{progress != null ? progress + " of " + c.checks + " recovery checks" : c.checks === 1 ? "One check" : c.checks + " consecutive checks"}</dd></div>
    <div className="col-span-2 @lg:col-span-1"><dt className="text-xs text-muted-foreground">Schedule</dt><dd className="mt-1 font-semibold">{scheduleLabel(clock) || zone}</dd>
      {clock?.expires_at && <dd className="mt-0.5 text-xs">Until {when(clock.expires_at)}</dd>}
      {clock?.next && <dd className="mt-0.5 text-xs">Next possible check {when(clock.next)} local time</dd>}</div>
  </dl>;
}

function CountSummary({ view, mapping, current, actions, clock, preview, check, decision }) {
  const c = mapping.count;
  const selected = c.grant && actions?.find(a => a.id === c.grant.id && a.authority === c.grant.authority);
  const { policy, action_status: status } = preview ? view : current;
  const { reading, state } = view;
  const open = state === "investigating";
  const attention = open || reading?.breach;
  const statusLabel = preview ? (reading?.breach ? "Threshold crossed" : "Within threshold") :
    open ? "Open case" : state === "unknown" ? "Check unavailable" : "Monitoring";
  return <div className="grid min-w-0 gap-4 text-sm">
    <div className="grid min-w-0 gap-3 rounded-xl border border-border bg-raised p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="font-semibold text-heading">{preview ? "Review monitoring" : "Monitor status"}</span>
        <Badge role="status" variant={attention || state === "unknown" ? "warning" : "success"}>{statusLabel}</Badge>
      </div>
      {reading?.count != null && <div className="flex flex-wrap items-baseline gap-x-3">
        <strong className="text-3xl tracking-tight tabular-nums text-heading">{reading.count}</strong>
        <span className="font-medium">{reading.calculation || "Current count"}</span>
      </div>}
      {state === "unknown" && <p>DeepORG could not verify the latest count.</p>}
      <CountTargets rule={c} clock={clock} zone={mapping.zone} progress={open ? view.recovery_checks || 0 : null} />
      {!preview && <div className="grid gap-1 text-xs text-muted-foreground @lg:flex @lg:flex-wrap @lg:gap-x-4 [&_time]:inline-block">
        <span>Last checked <time>{when(view.checked)}</time></span>
        {current.next_check && <span>Next check <time>{when(current.next_check)}</time></span>}
      </div>}
    </div>
    {preview ? <>
      {selected?.action_policy && <RecordActionPolicySummary policy={selected.action_policy} scope={selected.scope} limit={selected.limit} />}
      {selected && !selected.action_policy && <p>Ask for approval to change {selected.scope.table} record {selected.scope.record}. Set {selected.scope.fields[0]} from {selected.scope.from} to {selected.scope.to}.</p>}
      {!selected && <p>{c.grant ? "Permission unavailable. Edit settings to choose another action." : "Notify me only. No records will change."}</p>}
      {decision}
      {selected && <BlueprintDetails label="Action policy and permission">
        <h4 className="font-medium text-heading">{selected.name}</h4>
        {selected.action_policy ? <RecordActionPolicy policy={selected.action_policy} scope={selected.scope} limit={selected.limit} expires={selected.expires} /> :
          <FixedChange selected={selected} />}
        {policy && <Budget policy={policy} status={status} />}
      </BlueprintDetails>}
    </> : <>
      {(policy?.pending > 0 || policy?.interrupted > 0 || policy?.unconfirmed > 0) &&
        <BlueprintDecision effect={policy?.interrupted > 0 ? "Some steps may have committed. Check the original plan." :
          policy?.pending > 0 ? "This monitor has changes awaiting approval." : "A change is awaiting verification."}>
          <Button as={Link} to="/user/inbox"><Inbox aria-hidden="true" />Review in Inbox</Button>
        </BlueprintDecision>}
      {policy ? <BlueprintDetails label="Case outcomes and policy limits">
        <div className="grid gap-3 @2xl:grid-cols-[2fr_3fr] @2xl:gap-6">
          <PolicySection title="Latest case" icon={ListTodo} className="rounded-xl border bg-raised p-4">
            <dl className="grid gap-2">
              {[[policy.pending, "Awaiting approval"], [policy.verified, "Verified"], [policy.interrupted, "Interrupted plans"], [policy.unconfirmed, "Awaiting verification"], [policy.other, "Other outcomes"]].map(([n, label], i) =>
                (i < 2 || n > 0) && <div key={label} className="flex items-baseline justify-between gap-3"><dt>{label}</dt><dd className="font-semibold tabular-nums">{n}</dd></div>)}
            </dl>
          </PolicySection>
          <PolicySection title={policy.name} icon={ShieldCheck} className="rounded-xl border bg-raised p-4">
            <p className="text-[0.8125rem] text-muted-foreground">{policy.automatic ? "Automatic when permitted" : "Inbox approval"} · Shared limits</p>
            <Budget policy={policy} status={status} />
            {policy.expires && <span className="text-xs text-muted-foreground">Expires {policyDate(policy.expires)}</span>}
          </PolicySection>
        </div>
      </BlueprintDetails> : c.grant ? <CountActionStatus status={status} /> : <p>Notifications only</p>}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-3">
        <p className="text-xs text-muted-foreground">{view.checks} {plural(view.checks, "check")} · {view.cases} {plural(view.cases, "case")} · {view.recovered} recovered</p>
        <Button variant="outline" type="button" onClick={check}><RefreshCw aria-hidden="true" />Check count now</Button>
      </div>
    </>}
  </div>;
}

function CountActionStatus({ status }) {
  const message = {
    ready: "On a breach, DeepORG will ask you to approve one delegated change.",
    blocked: "DeepORG could not request the change. Check the record and permission. The next breach check can retry.",
    waiting: "The latest count is within the opening threshold. The change can only run during a breach.",
    pending: "A delegated change is waiting for your approval.",
    approved: "Approved. The result is still unconfirmed.",
    executed: "DeepORG verified the record change. The count has its own recovery checks.",
    rejected: "You rejected the change.",
    expired: "The approval expired.",
    failed: "DeepORG could not verify the change. Check the record before trying again.",
    unavailable: "The change is unavailable. Check the case and your delegated permission.",
  }[status];
  return <div className={stack}>
    <p>{message || "Check the delegated change in Inbox."} {status === "pending" && <Link className="underline underline-offset-4" to="/user/inbox">Review in Inbox</Link>}</p>
    {["executed", "rejected", "expired", "failed", "unavailable"].includes(status) && <p>Monitoring continues. To request another change, stop monitoring and review a new permission.</p>}
  </div>;
}

function monitorSetup(mapping) {
  // Starting a new schedule never silently reuses an earlier delegation.
  return mapping?.count ? { ...mapping, count: { ...mapping.count, grant: undefined } } : mapping;
}

export const reportMonitorURL = task => blueprintEndpoint + "?view=standing&task=" + encodeURIComponent(task);

export function postMonitor(url, account, body) {
  return fetchJSON(url, { account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
}

export function ReportMonitor({ task, maximum = 0, monitoring = false, setup, onRunning, onStop }) {
  return <StandingBlueprint workflow={task} report={{ maximum, monitoring, setup, onStop }} onRunning={onRunning} />;
}

export default function StandingBlueprint({ workflow = revenueWorkflow, report, shared, running, sharing, onClearShared, onRunning, ...props }) {
  const template = report ? reportTemplate : standingTemplates[workflow];
  const url = report ? reportMonitorURL(workflow) : blueprintEndpoint + (workflow === revenueWorkflow ? "?view=revenue" : "?view=standing&workflow=" + encodeURIComponent(workflow));
  const identity = useOperatorIdentity();
  const [open, setOpen] = React.useState(Boolean(shared) || Boolean(running) || Boolean(report?.monitoring || report?.setup));
  const options = useQuery({
    queryKey: ["standing-blueprint", workflow, operatorIdentityKey(identity)], enabled: open, retry: false,
    refetchInterval: running || report ? 30000 : undefined,
    queryFn: () => fetchJSON(url, { account: identity.accountId }),
  });
  const { monitor, shareable } = options.data || {};
  return <article aria-label={template.title} className={stack + " rounded-xl border border-border p-4"}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="font-semibold">{template.title}</h3>
      {!running && <Button size="sm" variant={open ? "outline" : "default"} aria-expanded={open} onClick={() => setOpen(!open)}>{open ? template.hide : report?.monitoring ? "Show monitoring" : template.open}</Button>}
    </div>
    {!running && !monitor?.active && !(report && open) && <p>{template.description}</p>}
    {open && (options.error ? <p role="alert">{options.error.message}</p> : options.data
      ? running && !monitor.active ? <p>You have no running {template.title} monitor.</p> :
        shared && monitor.active ? <div className={stack}>
          <p>You already have a {template.title} monitor. Stop it in Running before setting up another release.</p>
          <Button type="button" variant="outline" className="justify-self-start" onClick={onRunning}>Open running monitor</Button>
        </div> : <Monitor {...props} report={report} url={url} template={template} mappingField={workflow === revenueWorkflow ? "revenue" : "monitor"} options={options.data} shared={shared} onRunning={onRunning} refresh={options.refetch} account={identity.accountId} />
      : <p role="status">Loading your schedules…</p>)}
    {shared && !monitor?.active && <Button type="button" variant="ghost" className="justify-self-start" onClick={onClearShared}>Use the bundled definition</Button>}
    {open && shareable && !shared && (sharing?.canShare || sharing?.teams?.length > 0) &&
      <BlueprintTeamShare draft={{ blueprint: { name: shareable.name }, digest: shareable.digest }} standing {...sharing} />}
  </article>;
}

function Monitor({ bots, skills, options, report, shared, onRunning, refresh, account, url, template, mappingField }) {
  const client = useQueryClient();
  const [cadence, setCadence] = React.useState("0 9 * * *");
  const scheduleDetails = React.useRef(null);
  const [customCron, setCustomCron] = React.useState("");
  const [prepared, setPrepared] = React.useState(report?.setup?.preview);
  const [config, setConfig] = React.useState(() => ({
    zone: "UTC", mode: "draft", limit: 0, ...template.defaults,
    ...(report && { count: { direction: "above", threshold: report.maximum, recovery: report.maximum, checks: 1 } }),
    ...monitorSetup(options.monitor.mapping),
    ...report?.setup?.monitor,
    ...(shared && !options.monitor.incident && Object.fromEntries(template.targets.map(key => [key, shared.standing[key]]))),
  }));
  const command = useMutation({
    mutationFn: body => postMonitor(url, account, body),
    async onSuccess(data, body) {
      if (body.action === "stop") {
        if (data.mapping) setConfig(monitorSetup(data.mapping));
        report?.onStop?.();
      }
      if (data.clock) {
        setConfig(c => ({ ...c, watch: data.clock }));
        if (scheduleDetails.current) scheduleDetails.current.open = false;
      }
      if (body.action !== "preview") {
        if (body.action === "activate" && (shared || report?.setup) && data.active) onRunning?.();
        await refresh();
        for (const key of ["reviews", "mission", "watches", "blueprint-running"]) client.invalidateQueries({ queryKey: [key] });
      }
    },
  });
  const edit = changes => { setPrepared(null); command.reset(); setConfig(c => ({ ...c, ...changes })); };
  const result = command.data || (!options.monitor.active && prepared?.revision === options.monitor.revision ? prepared : null);
  const view = result && (result.state === "preview" || result.revision === options.monitor.revision && options.monitor.state !== "paused") ? result : options.monitor;
  const { active, reading, revision, review, state } = view;
  const preview = state === "preview";
  const m = active ? view.mapping : config;
  const unknownReason = {
    no_balance: "There is no outstanding balance to measure.",
    evidence_unavailable: template.unavailable,
  }[view.block_reason] || template.unavailable;
  const send = (action, extra) => command.mutate({ action, expected: revision, ...extra });
  const entry = (key, label, attrs = {}) => <label key={key}>{label}
    <Input required {...attrs} value={config[key] ?? ""} onChange={event => edit({ [key]: attrs.type === "number" ? Number(event.target.value) : event.target.value })} />
  </label>;
  const number = { type: "number", min: 1, max: 100 };
  const roles = options.roles || [];
  const tables = options.inputs || [];
  const clock = options.watches?.find(item => item.id === m?.watch);
  const schedules = options.watches?.map(w => w.cron ? { ...w, name: w.name + " · " + scheduleLabel(w) } : w);
  const cron = cadence === "custom" ? customCron.trim() : cadence;
  const countSummary = report && m && (active || preview);
  const unavailable = report && preview && (!clock || (m.count.grant && !options.actions?.some(a => a.id === m.count.grant.id && a.authority === m.count.grant.authority)));
  const disabled = unavailable || (!report && !roles.length) || roles.some(({ id }) => !config[id]?.skill) || !config.watch;
  const start = <BlueprintDecision effect={preview && (report
    ? "Run the first check now and continue on this schedule."
    : config.mode === "approval"
      ? "Start scheduled checks. Proposed changes go to Inbox for your approval."
      : "Start scheduled checks and keep any suggested changes as private drafts.")}>
    <Button type="submit" disabled={disabled}>{preview ? "Start monitoring" : "Review calculation and policy"}</Button>
    {preview && <Button variant="outline" type="button" onClick={() => edit({})}>Edit settings</Button>}
  </BlueprintDecision>;
  return <form className={report ? stack + " @container" : stack} onSubmit={e => {
    e.preventDefault();
    if (!active && !unavailable) {
      setPrepared(null);
      send(preview ? "activate" : "preview", {
        [mappingField]: config, review, ...(shared && { team_share: { id: shared.id, version: shared.version } }),
      });
    }
  }}>
    <fieldset className={report ? stack + " gap-4 text-sm [&_label]:grid [&_label]:min-w-0 [&_label]:gap-1 [&_label]:font-medium" : stack} disabled={command.isPending}>
      {report && preview && !clock && <p role="alert">This schedule is unavailable. Edit settings to choose a new one.</p>}
      {countSummary && <CountSummary view={view} current={options.monitor} mapping={m} actions={options.actions} clock={clock} preview={preview} decision={start} check={() => send("check")} />}
      {report && active && options.rooms?.length > 0 && <section className="grid gap-2">
        <h4 className="font-medium">Post counts to conversations</h4>
        <p>Each check posts the published name and count. Decisions stay in your Inbox. Review the link again if the participants change.</p>
        {options.rooms.map(({ room, version, title, linked }) => <div key={room} className="flex items-center justify-between gap-2">
          <span>{title}</span>
          <Button type="button" variant="outline" onClick={() => send(linked ? "unlink" : "link", { destination: { room, version } })}>
            {linked ? "Stop posting" : "Post here"}
          </Button>
        </div>)}
      </section>}
      {active && !countSummary && <>
        <p role="status">{state === "paused" ? "Access, the schedule or a pinned dependency changed. Stop and review the setup again." :
          state === "investigating" ? "Open case · " + view.unpaid + " " + plural(view.unpaid, template.record) + " awaiting " + template.evidence :
          state === "unknown" ? unknownReason : template.active}</p>
        <p>Owned by you. {options.monitor.next_check && "Next check " + new Date(options.monitor.next_check).toLocaleString() + "."}</p>
        {view.blueprint?.origin && <p>Shared release {view.blueprint.origin.digest.slice(0, 12)}</p>}
        {view.blocked > 0 && !reading && <p>{view.blocked} {plural(view.blocked, template.record)} need review.</p>}
        {m && <>
          <p>{template.goal(m)} Last checked {new Date(view.checked).toLocaleString()}.</p>
          <p>{m.mode === "draft" ? template.drafts : view.used + " of " + m.limit + " requests used today. Each action needs your approval in Inbox."}</p>
          <Button className="sm:justify-self-start" type="button" onClick={() => send("check")}>{template.check}</Button>
        </>}
        <p>{view.checks || 0} recorded {plural(view.checks || 0, "check")} · {view.cases} {view.cases === 1 ? "case" : "cases"} · {view.recovered} recovered {!report && <>· {view.verified} {plural(view.verified, template.outcome)} verified</>}</p>
      </>}
      {active && !!view.outcomes?.length && <details className="text-sm"><summary>Recent outcomes and model cost</summary>
          {view.outcomes.map(o => <p key={o.number}>Case {o.number} · {o.closed ? "Recovered" : "Open"} · {report ? new Date(o.opened).toLocaleString() : <>{o.payments} verified {plural(o.payments, template.outcome)}</>} · {o.requests} {plural(o.requests, "request")} · ${o.model_cost_usd} model cost</p>)}
          <p>These checks and templates use no model calls. A schedule or provider may have separate costs.</p>
        </details>}
      {!active && !preview && <>
        {shared && <p>Set up the {template.title} Blueprint shared by {shared.team_name}. Use the suggested targets or choose your own.</p>}
        {roles.length > 1 && <p>Use your access for all {roles.length} roles. You can assign one bot to several roles.</p>}
        {roles.map(({ id, name }) => <div className={stack} key={id}>
          <Actor role={name} fields={config[id] || {}} edit={change => edit({ [id]: { ...config[id], ...change } })} bots={bots} skills={skills} />
        </div>)}
        {report ? <>
          <PolicySection title="When to open and close a case" icon={Gauge}>
            <CountRules rule={config.count} change={count => edit({ count })} locked={Boolean(view.incident)} />
          </PolicySection>
          <h4 className="flex items-center gap-2 border-t pt-4 font-semibold"><CalendarClock aria-hidden="true" className="size-4 text-brand" />Schedule</h4>
        </> : <>
        <p>Enter each source and table as source.table. Each table needs an id key and the listed columns. {template.scope}</p>
        {tables.map(({ id, name, fields }) => <div key={id}>{entry(id, name)}<p className="text-xs text-muted-foreground">{fields.split(" ").join(", ")}</p></div>)}
        {template.settings.map(({ key, label, ...attributes }) => entry(key, label, attributes))}
        </>}
        <div className={stack + " sm:grid-cols-2"}>
          {entry("zone", "Reporting time zone")}
          <Choice label="Time-limited schedule" value={config.watch} options={schedules} onChange={watch => edit({ watch })} />
        </div>
        {report && clock?.expires_at && <p className="text-sm text-muted-foreground">This schedule ends {when(clock.expires_at)}.</p>}
        {options.can_create && (report ? <details ref={scheduleDetails} className="min-w-0">
          <summary>Create a 30-day schedule</summary>
          <div className={stack + " pt-3"}>
            <label>Frequency
              <Select value={cadence} onChange={e => setCadence(e.target.value)}>
                {CADENCES.map(item => <option key={item.cron} value={item.cron}>{item.label}</option>)}
                <option value="custom">Custom cron</option>
              </Select>
            </label>
            {cadence === "custom" && <label>Five-field cron expression<Input value={customCron} placeholder="0 8 * * 1-5" onChange={e => setCustomCron(e.target.value)} /></label>}
            <Button type="button" variant="outline" disabled={!cron || !config.zone} onClick={() => send("clock", { name: config.zone, cron })}>Create schedule in this time zone</Button>
          </div>
        </details> : <Button type="button" variant="outline" onClick={() => send("clock", { name: config.zone })}>{template.schedule}</Button>)}
        {report ? <PolicySection title="What happens on a breach" icon={ShieldCheck} className="border-t pt-4">
          <CountAction rule={config.count} actions={options.actions} change={count => edit({ count })} />
        </PolicySection> : <p>The schedule triggers fresh checks. Stopping this monitor leaves the watch in place.</p>}
        {!report && <>
        <label>{template.policy}<Select value={config.mode} onChange={e => edit({ mode: e.target.value, connector: "", limit: e.target.value === "approval" ? 1 : 0 })}>
          <option value="draft">Drafts only</option>
          {!!options.connectors?.length && <option value="approval">{template.approve}</option>}
        </Select></label>
        {config.mode === "approval" ? <>
          <Choice label={template.connector} value={config.connector} options={options.connectors} onChange={connector => edit({ connector })} />
          {entry("limit", "Daily approval requests", { ...number, max: 50 })}
        </> : <p>{template.drafts}</p>}
        </>}
      </>}
      {!report && preview && reading && <div className="grid gap-1">
        <p className="font-medium">{reading.percent ? reading.percent + "% overdue" : reading.tickets ? reading.tickets.breached + " breached tickets out of " + reading.tickets.open + " unresolved" : "Latest count " + (reading.count ?? "unavailable")}</p>
        <p>{template.goal(m)}</p>
      </div>}
      {!active && !countSummary && start}
      {!!view.requirements?.length && <BlueprintDetails label="Access this monitor needs">
        <ul className="grid gap-2 py-2">
          {view.requirements.map(item => <li key={item.operation + item.target}>
            <strong>{item.target.replaceAll("_", " ")}</strong> · {({
              available: "Available now", needs_information: "Needs information",
              needs_approval: "Needs your approval in Inbox", automatic: "Automatic when permitted by installation rules", checked_at_run: "Checked at each run",
            })[item.status] || "Unavailable"}
            {!!item.fields?.length && <p className="break-words text-sm">Reads {item.fields.join(", ")}</p>}
            {item.daily_limit > 0 && <p className="text-sm">Up to {item.daily_limit} approval requests per day.</p>}
          </li>)}
        </ul>
      </BlueprintDetails>}
      {!report && active && m.mode === "approval" && reading?.drafts?.map(d => (!d.status || ["rejected", "expired", "reserved"].includes(d.status)) &&
        <BlueprintDecision key={d.ticket || d.invoice} effect={d.message}>
          <Button type="button" disabled={d.status !== "reserved" && view.used >= m.limit}
            onClick={() => send("request", { name: d.ticket || d.invoice, review })}>Request approval for {template.record} {d.ticket || d.invoice}</Button>
        </BlueprintDecision>)}
      {!report && active && reading?.drafts?.some(d => d.status === "pending") &&
        <BlueprintDecision effect="This monitor has requests awaiting approval."><Button as={Link} to="/user/inbox">Review in Inbox</Button></BlueprintDecision>}
      {!report && reading && <BlueprintDetails label={active ? "Latest results and requests" : "Latest calculation"}>
        <h4 className="font-semibold">{reading.day} · {reading.count != null ? "Count of " + reading.count : reading.tickets ? reading.tickets.breached + " breached / " + reading.tickets.open + " unresolved" : reading.percent ? reading.percent + "% of balances overdue" : "No outstanding balance to measure"}</h4>
        {reading.calculation && <p>{reading.calculation}</p>}
        {reading.percent && <p>{m.currency} {reading.overdue} overdue out of {reading.total} outstanding. {reading.breach ? "The threshold was reached." : "Below the threshold."}</p>}
        {reading.blocked > 0 && <p>{reading.blocked} {plural(reading.blocked, template.record)} need review. {reading.tickets ? "Resolution evidence is missing or incomplete." : "We skip disputes, open cases and uncertain matches."}</p>}
        {reading.drafts?.map(d => <div key={d.ticket || d.invoice} className={stack}>
          <p>{d.message}</p>
          {d.status && <p>{template.reviewStatus} · {d.status}</p>}
        </div>)}
      </BlueprintDetails>}
      {active && <Button className="sm:justify-self-start" type="button" variant={report ? "ghost" : "outline"} onClick={() => send("stop")}>Stop monitoring</Button>}
      {command.error && <div role="alert">{command.error.message} <Button type="button" variant="outline" onClick={() => { command.reset(); refresh(); }}>Refresh monitor</Button></div>}
    </fieldset>
  </form>;
}


function plural(count, singular) {
  return count === 1 ? singular : singular + "s";
}
