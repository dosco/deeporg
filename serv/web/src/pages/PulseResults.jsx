import React from "react";
import { Link } from "@/app/router";
import { chatArtifactLink } from "@/lib/chat-artifacts";
import { ArrowRight, CircleAlert, CircleCheck, CircleDashed, Search } from "@/components/icons";
import { FilterChips, LoadingState } from "@/components/ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { amount, elapsed } from "./PulseDecision";
import { PulseActivity } from "./PulseActivity";
import { pulseReviewLink, pulseResultLink, usePulse } from "../services/pulse";

const labels = {
  activity: "Activity", decisions: "Decisions", tasks: "Task checks", cases: "Cases", runs: "Agent runs",
  done: "Run finished", answered: "Answered", blocked: "Blocked", cancelled: "Stopped",
  needs_clarification: "Asked for clarification", needs_approval: "Requested approval",
  run_failed: "Run failed", reply_error: "Returned an error",
  approved: "Approved", automatic: "Allowed by policy", rejected: "Declined", expired: "Expired",
  executed: "Change applied", in_progress: "Execution in progress", uncertain: "Commit unconfirmed",
  failed: "Execution failed", partial: "Partly applied", pending: "Check scheduled", checking: "Checking",
  hit: "Target met", miss: "Target missed", error: "Check failed", unknown: "Result unavailable",
  verified: "Check passed", unverified: "Check didn’t pass", unchecked: "Closed without verification",
  open: "Task open", recovered: "Recovery confirmed", monitoring: "Awaiting recovery",
};

const explanations = {
  rejected: "The request ended here. The original issue may still be open.",
  failed: "The change did not finish. Check the original work before trying again.",
  uncertain: "Check the existing operation before taking further action.",
  partial: "Earlier steps took effect. The full plan did not finish.",
  executed: "No later outcome check is recorded.",
  pending: "The scheduled check will measure the result.",
  checking: "The check is in progress.",
  error: "The check couldn’t run. Whether the target was met is unknown.",
  unknown: "Pulse couldn’t verify the result with your current access.",
  monitoring: "The case stays open until its recovery rule is satisfied.",
  recovered: "The monitor confirmed recovery at the recorded check.",
  unverified: "The task remains open. Its trail shows the last attempt.",
};

const successful = ["executed", "approved", "automatic", "hit", "verified", "recovered"];
const warnings = ["uncertain", "failed", "partial", "miss", "error", "unverified", "unknown", "run_failed", "reply_error", "blocked"];
const stamp = (value, timeZone) => new Date(value).toLocaleString(undefined, { timeZone, month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZoneName: "short" });
const count = (n, singular, plural = singular + "s") => n + " " + (n === 1 ? singular : plural);
const taskLink = id => "/user/tasks?task_id=" + encodeURIComponent(id);
const casesLink = "/user/blueprints?view=running";
const chatLink = id => "/user/agent?thread=" + encodeURIComponent(id);
const sections = {
  decisions: { heading: "Change", action: "Open Inbox", to: "/user/inbox", link: (row, account, page) => pulseResultLink(row.id, account, page) },
  tasks: { heading: "Task", action: "View tasks", to: "/user/tasks", link: row => taskLink(row.id) },
  cases: { heading: "Monitor", action: "View running Blueprints", to: casesLink, link: () => casesLink },
  runs: { heading: "Conversation", action: "Open Agent", to: "/user/agent",
    link: row => row.message_seq ? chatArtifactLink(row.thread_id, row.message_seq) : chatLink(row.thread_id) },
};
const runStates = { failed: "run_failed", error: "reply_error" };
// Monetary amounts and identifiers may exceed JavaScript's safe integers.

function Status({ state }) {
  return <Badge className="max-w-full whitespace-normal" variant={successful.includes(state) ? "success" : warnings.includes(state) ? "warning" : "muted"}>
    {labels[state] || labels.unknown}
  </Badge>;
}

function coverage({ section, records, from, zone, day }) {
  const total = state => records.filter(row => row.state === state).length;
  if (section === "tasks" || section === "runs") {
    const since = new Date(from).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: zone });
    const period = day ? since + " · " + zone : "Since " + since;
    if (section === "runs") {
      const workers = records.filter(row => row.delegations);
      const sum = key => workers.reduce((n, row) => n + row.delegations[key], 0);
      const settled = records.length - total("cancelled");
      const runs = count(settled, "run");
      return <>{period}{settled > 0 && <> · {total("failed") ? `${total("failed")} of ${runs} failed` : runs}</>}
        {total("error") > 0 && <> · {total("error")} returned an error</>}
        {total("cancelled") > 0 && <> · {total("cancelled")} stopped</>}
        {workers.length > 0 && <span className="block">{sum("errors")} of {count(sum("total"), "recorded worker request")} failed across {count(workers.length, "run")}.</span>}
      </>;
    }
    const closed = `${period} · ${total("verified")} verified · ${total("unchecked")} closed without verification`;
    return day ? closed : closed + ` · ${records.length - total("verified") - total("unchecked")} still open`;
  }
  if (section === "cases") return `${records.length - total("recovered")} open · ${total("recovered")} recovered · Up to 20 cases per active monitor`;
  const checked = total("hit") + total("miss");
  return [count(records.length, "decision"), checked > 0 && `${total("hit")} of ${checked} measured changes met their targets`,
    total("error") > 0 && `${count(total("error"), "check")} failed`].filter(Boolean).join(" · ");
}

function CaseProgress({ item }) {
  return <div className="grid gap-1 text-sm text-muted-foreground">
    {item.opened && <span>Opened {stamp(item.opened)}</span>}
    {item.required > 0 && <span>{item.checks || 0} of {item.required} recovery checks passed</span>}
    {item.due && <span>Next check due {stamp(item.due)}</span>}
  </div>;
}

export function PulseExplore(props) {
  const { data, setParams } = props;
  const { section } = data.explore;
  return <>
    {data.sections.length > 1 && <FilterChips label="Explore results" value={section}
      options={data.sections.map(value => ({ value, label: labels[value] }))}
      onChange={section => setParams({ view: "explore", section })} />}
    {section === "activity" ? <PulseActivity data={data} /> : <PulseRecords {...props} />}
  </>;
}

function PulseRecords({ data, page, setParams, account }) {
  const { section, records, day } = data.explore;
  const decisions = section === "decisions";
  const runs = section === "runs";
  const view = sections[section];
  const size = 10;
  const pages = Math.max(1, Math.ceil(records.length / size));
  const current = Number.isInteger(page) && page > 0 && page <= pages ? page : 1;
  const go = page => setParams({ view: "explore", section, ...(day && { day }), page });
  return <>
    <Card aria-label={labels[section]} className="grid min-w-0 gap-4">
      {data.partial ? <p role="status" className="text-sm text-muted-foreground">{day && day + " · "}Showing a limited selection. Some results may be missing.</p>
        : (day || records.length > 0) && <p className="text-sm text-muted-foreground">{coverage(data.explore)}</p>}
      {records.length ? <Table aria-label={labels[section]}>
        <TableHeader><TableRow>
          <TableHead>{view.heading}</TableHead>
          <TableHead>{runs ? "Run status" : "Result"}</TableHead>
        </TableRow></TableHeader>
        <TableBody>{records.slice((current - 1) * size, current * size).map(row =>
          <TableRow key={row.id}>
            <TableCell className="w-3/5 whitespace-normal [overflow-wrap:anywhere]">
              <Link className="font-medium text-heading underline decoration-border underline-offset-4 hover:text-brand"
                to={view.link(row, account, current)}>
                {runs ? (row.message_seq ? "View turn" : "Open chat") : row.title || view.heading + " " + row.id.slice(-6)}
                {(runs || decisions && row.title) && <span className="ml-2 font-mono text-xs text-muted-foreground">#{row.id.slice(-6)}</span>}
              </Link>
              {row.at && <time className="mt-1 block text-xs text-muted-foreground" dateTime={row.at}>{stamp(row.at, data.explore.zone)}</time>}
            </TableCell>
            <TableCell className="whitespace-normal [overflow-wrap:anywhere]">
              <Status state={runs ? runStates[row.state] || row.state : row.state} />
              {runs && row.delegations && <div className="mt-1 text-xs text-muted-foreground">
                {count(row.delegations.total, "worker request")}{row.delegations.errors > 0 && <span className="text-amber"> · {row.delegations.errors} failed</span>}
              </div>}
              {!decisions && !runs && <CaseProgress item={row} />}
            </TableCell>
          </TableRow>)}</TableBody>
      </Table> : !data.partial && <p role="status" className="text-sm">No {labels[section].toLowerCase()} to show yet.</p>}
      {pages > 1 && <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
        <Button variant="outline" size="sm" disabled={current === 1} onClick={() => go(current - 1)}>Previous</Button>
        <span>Page {current} of {pages}</span>
        <Button variant="outline" size="sm" disabled={current === pages} onClick={() => go(current + 1)}>Next</Button>
      </div>}
    </Card>
    <div className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
      <Button as={Link} variant="quiet" size="inline" to={view.to}>
        {view.action} <ArrowRight />
      </Button>
      <span>Checked {stamp(data.as_of)}</span>
    </div>
  </>;
}

function Step({ state, title, at, children }) {
  const good = successful.includes(state);
  const alert = warnings.includes(state);
  const Icon = good ? CircleCheck : alert ? CircleAlert : CircleDashed;
  return <li className="relative flex gap-3 pb-5 last:pb-0">
    <Icon className={"mt-0.5 size-5 shrink-0 " + (good ? "text-teal" : alert ? "text-amber" : "text-muted-foreground")} />
    <div className="grid min-w-0 grow gap-1">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="font-medium text-heading">{title || labels[state]}</h3>
        {at && <time className="text-xs text-muted-foreground" dateTime={at}>{stamp(at)}</time>}
      </div>
      {children}
    </div>
  </li>;
}

function Measure({ measure, multiple }) {
  const { name, unit, target, before, projected, actual, gap } = measure;
  return <div className="mt-2 grid gap-2 rounded-lg bg-muted/60 p-3">
    <p className="text-sm">{multiple && <strong>{name} · </strong>}Target {measure.comparison} {amount(target)} {unit}</p>
    <dl className="flex flex-wrap gap-x-8 gap-y-2">
      {[["Before", before], ["Projected", projected], ["Observed", actual], ["Gap", gap !== "0" && gap]].map(([label, value]) =>
        value && <div key={label}>
          <dt className="text-xs text-muted-foreground">{label}</dt>
          <dd className={"text-lg font-medium tabular-nums " + (label === "Observed" ? "text-heading" : "")}>{amount(value)}</dd>
        </div>)}
    </dl>
  </div>;
}

function Investigation({ id, unit }) {
  const query = usePulse("?" + new URLSearchParams({ view: "explore", section: "decisions", result: id, investigate: "1" }));
  const data = query.data;
  const current = data?.result?.id === id && data.result.investigation;
  if (query.isLoading) return <LoadingState label="Checking the current measure" />;
  if (query.error || !current) return <p role="status">A current breakdown isn’t available.</p>;
  return <section className="grid min-w-0 gap-2 border-t pt-4" aria-label="Private investigation">
    <h3 className="font-medium text-heading">Current reading · {stamp(data.as_of)}</h3>
    <p>{amount(current.total)} {unit} across {count(current.rows, "row")} · {current.gap === "0" ? "Within target" : `Gap of ${amount(current.gap)} ${unit || ""}`}</p>
    {current.contributors?.length > 0 && <ul className="ui-list">
      {current.contributors.map(item => <li key={item.id} className="flex flex-wrap justify-between gap-2">
        <span>Record {item.id}</span><strong className="tabular-nums text-heading">{amount(item.value)}</strong>
      </li>)}
    </ul>}
    {current.rows > (current.contributors?.length || 0) && <p>Showing {current.contributors?.length || 0} of {current.rows} rows.</p>}
    <p className="text-xs text-muted-foreground">Only you see this breakdown. It leaves the recorded check unchanged.</p>
  </section>;
}

export function PulseResult({ result: r, account, inbox }) {
  const wait = elapsed(r.requested_at, r.decision_at);
  const [investigate, setInvestigate] = React.useState(false);
  const review = r.review_id;
  return <Card aria-label="Decision outcome" className="grid min-w-0 gap-5 text-sm text-muted-foreground [overflow-wrap:anywhere]">
    <header className="flex flex-wrap items-center justify-between gap-2">
      <h2 className="font-display text-2xl leading-tight text-heading">{r.title || "Change " + r.id.slice(-6)}
        {r.title && <span className="ml-2 font-mono text-xs text-muted-foreground">#{r.id.slice(-6)}</span>}
      </h2>
      <Status state={r.state} />
    </header>
    <ol aria-label="What happened">
      <Step state={r.decision} at={r.decision_at || (!r.execution && r.at)}>
        {wait && <p>Waited {wait} for review.</p>}
        {r.decision === "rejected" && <p>{explanations.rejected}</p>}
      </Step>
      {r.execution && <Step state={r.execution} at={r.at}>
        {r.steps > 0 && <p>{count(r.steps, "step")} confirmed{r.verified && " · Requested state verified"}</p>}
        {(!r.outcome && !r.task && !r.case || r.execution !== "executed") && explanations[r.execution] && <p>{explanations[r.execution]}</p>}
      </Step>}
      {r.task && <Step state={r.task.state} title={r.task.state === "open" ? labels.open : "Task · " + labels[r.task.state]} at={r.task.at}>
        <Link className="w-fit underline" to={taskLink(r.task.id)}>{r.task.title || "Open task trail"}</Link>
        {r.task.due && <p>Check due {stamp(r.task.due)}</p>}
      </Step>}
      {r.outcome && <Step state={r.outcome} at={r.checked}>
        {r.due ? <p>Due {stamp(r.due)}</p> : explanations[r.outcome] && <p>{explanations[r.outcome]}</p>}
        {r.required > 0 && <p>{r.checks || 0} of {r.required} scheduled checks recorded</p>}
        {r.measures?.map((measure, i) => <Measure key={i} measure={measure} multiple={r.measures.length > 1} />)}
      </Step>}
      {r.case && <Step state={r.case.state} at={r.case.at}>
        <p>{explanations[r.case.state]}</p>
        <CaseProgress item={r.case} />
      </Step>}
      {r.recovery && <Step state={r.recovery.state} title={"Recovery · " + labels[r.recovery.state]} at={r.recovery.at}>
        {r.recovery.id && <Link className="w-fit underline" to={pulseResultLink(r.recovery.id, account)}>View recovery result</Link>}
      </Step>}
    </ol>
    <div className="flex flex-wrap items-center gap-3">
      {review && <Button as={Link} to={pulseReviewLink(review, account, false)}>{review === r.id ? "Review next steps" : "Review recovery"} <ArrowRight /></Button>}
      {r.thread && <Button as={Link} to={chatLink(r.thread)} variant="outline">Open follow-up <ArrowRight /></Button>}
      {r.case && <Button as={Link} to={casesLink} variant="outline">View monitor <ArrowRight /></Button>}
      {r.can_investigate && <Button variant="outline" aria-expanded={investigate} onClick={() => setInvestigate(open => !open)}>
        <Search /> {investigate ? "Hide breakdown" : "Investigate privately"}
      </Button>}
      {inbox && <Button as={Link} to={pulseResultLink(r.id, account)} variant="quiet" size="inline">Follow in Pulse <ArrowRight /></Button>}
    </div>
    {r.can_investigate && investigate && <Investigation id={r.id} unit={r.measures?.[0]?.unit} />}
  </Card>;
}
