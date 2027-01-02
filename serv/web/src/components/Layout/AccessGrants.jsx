import React from "react";
import { useInfiniteQuery, useMutation, useQueryClient, useQuery } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Button } from "@/components/ui/button";
import { CopyLine } from "@/components/ui/copy-button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchApproval } from "@/services/agent";
import { PermissionReview } from "../PermissionReview";
import { PolicyFields, RecordActionPolicy, RecordActionPolicySummary } from "../RecordActionPolicy";
import PermissionBatch from "./PermissionBatch";
import { usePrivateResult } from "./usePrivateResult";

const Approval = React.lazy(() => import("../ApprovalCard").then((module) => ({ default: module.ApprovalCard })));

const post = (url, body) => fetchJSON(url, {
  method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
});
const time = (seconds) => new Date(seconds * 1000).toLocaleString();
const now = () => Math.floor(Date.now() / 1000);
const actions = { respond: "Send response", delegate: "Delegate task", define: "Publish report", issue: "Grant access", renew: "Extend access", revoke: "Revoke access", review: "Save review" };
const decisions = { keep: "Keep until the next check", ask: "Ask whether access is still needed", prepare: "Prepare removal",
  dismiss: "Dismiss", needed: "Still needed", finished: "No longer needed" };
const states = { active: "Active", expired: "Expired", revoked: "Revoked", exhausted: "All uses claimed",
  changed: "Stopped after a policy change", withdrawn: "Report withdrawn", scheduled: "Starts later" };

export default function AccessGrants(props) {
  const [open, setOpen] = React.useState(Boolean(props.expanded));
  const panel = React.useRef(null);
  React.useEffect(() => {
    if (!props.record) return;
    panel.current.open = true;
    panel.current.scrollIntoView?.({ block: "start" });
  }, [props.record]);
  return <details ref={panel} open={props.expanded || undefined} className="access-section min-w-0 text-sm" onToggle={(e) => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer font-semibold">{props.manage ? "Temporary access and usage" : "Delegated tasks and temporary access"}</summary>
    {open && <Permissions key={props.url} {...props} />}
  </details>;
}

function refreshPermissions(client, manage) {
  void client.invalidateQueries({ queryKey: ["access-grants"] });
  void client.invalidateQueries({ queryKey: ["account-access-history"] });
  if (!manage) void client.invalidateQueries({ queryKey: ["standing-blueprint"] });
}

function Permissions({ url, manage, record, onStart, members = [], teams = [], roles = [], sources = [], clocks = [] }) {
  const client = useQueryClient();
  const [editor, setEditor] = React.useState();
  const { result, begin, close } = usePrivateResult(url);
  React.useEffect(() => {
    if (record) {
      close();
      setEditor({ action: "delegate", initial: record });
      onStart(null);
    }
  }, [record, onStart, close]);
  const [notice, setNotice] = React.useState("");
  const grants = useInfiniteQuery({
    queryKey: ["access-grants", url],
    queryFn: ({ signal, pageParam }) => fetchJSON(url + (pageParam ? "?after=" + pageParam : ""), { signal }),
    getNextPageParam: (page) => page.next_after || undefined,
    gcTime: 0, refetchOnMount: "always", refetchOnWindowFocus: "always", retry: false,
  });
  const refresh = () => refreshPermissions(client, manage);
  const first = grants.data?.pages[0];
  const rows = grants.data?.pages.flatMap((page) => page.grants || []) || [];
  const reports = rows.filter((p) => p.kind === "report" && p.state === "active");
  const activeTeams = teams.filter(t => !t.archived && Object.keys(t.members || {}).length);
  const person = (id) => members.find((m) => m.membership_id === id)?.email || (id === first?.membership_id ? "You" : "Membership " + id);
  const edit = (action, grant, initial) => { close(); setEditor({ action, grant, initial }); setNotice(""); };
  const use = useMutation({ mutationFn: (command) => post(url + "/use", command), onSettled: refresh });
  const reset = use.reset;
  React.useLayoutEffect(() => {
    if (result && (grants.error || !rows.some(p => p.id === result.id &&
      p.authority === result.authority && ["active", "exhausted"].includes(p.state)))) close();
  }, [result, rows, grants.error, close]);
  function perform(p, action) {
    setNotice("");
    const reveal = begin(p);
    use.mutate({ action, id: p.id, authority: p.authority, request_id: crypto.randomUUID() }, {
      onSuccess: (response) => {
        if (response.data) reveal(response.data);
        else if (!response.data) setNotice(response.duplicate ? "Already recorded. Open again for a fresh result." : "Sent to the owner for approval.");
        reset();
      },
    });
  }
  if (grants.error) return <p role="alert">{grants.error.message}</p>;
  if (!first) return <p role="status">Loading permissions…</p>;
  if (editor?.action === "batch") return <PermissionBatch url={url} teams={activeTeams} reports={reports} person={person} batch={editor.grant?.batch_id}
    done={message => { setNotice(message); setEditor(null); refresh(); }} cancel={() => setEditor(null)} />;
  if (editor?.action === "request_section") return <SectionRequest account={url.split("/")[4]} grant={editor.grant} cancel={()=>setEditor(null)} />;
  if (editor) return <GrantEditor key={editor.initial?.request || editor.action} url={url} {...editor} members={members.filter((m) => m.membership_id !== first.membership_id)}
    roles={roles} sources={sources} clocks={clocks} reports={reports} person={person} cancel={() => setEditor(null)}
    saved={(message) => { setNotice(message); setEditor(null); refresh(); }} refresh={refresh} />;
  return <div className="mt-3 grid min-w-0 gap-3">
    <p className="text-muted-foreground">{manage
      ? "Give someone a private report for a limited time. Their usual access profile stays in place."
      : "Delegate a task for one record, or create a reusable action policy for your recurring Blueprints."}</p>
    <div className="flex flex-wrap gap-2">
      {!manage && sources.length > 0 && <Button size="sm" onClick={() => edit("delegate")}>Delegate a task</Button>}
      {!manage && sources.length > 0 && <Button size="sm" variant="outline" onClick={() => edit("delegate", undefined, { mode: "policy" })}>Create action policy</Button>}
      {first.can_issue && reports.length > 0 && <Button size="sm" onClick={() => edit("issue")}>Give temporary access</Button>}
      {first.can_issue && first.workflows?.team_reports && reports.length > 0 && activeTeams.length > 0 && <Button size="sm" onClick={() => edit("batch")}>Give a team temporary access</Button>}
      {first.can_define && <Button size="sm" variant="outline" onClick={() => edit("define")}>Define a report</Button>}
      <Button size="sm" variant="ghost" onClick={() => { close(); void grants.refetch(); }}>Refresh</Button>
    </div>
    {notice && <p role="status">{notice}</p>}
    {use.error && <p role="alert">{use.error.message}</p>}
    {manage && !reports.length && !grants.hasNextPage && <p>An installation admin can define a report for this account.</p>}
    {manage && !first.can_issue && <p>An active account admin issues temporary access.</p>}
    {!rows.length && !manage && <p>You have no delegated tasks or temporary reports here.</p>}
    <ul className="grid min-w-0 gap-2">
      {rows.map((p) => <li key={p.id} className="access-list-row grid min-w-0 gap-2 break-words">
        <div className="flex flex-wrap justify-between gap-1">
          <strong>{p.name}</strong><span className="text-muted-foreground">{states[p.state] || p.state}</span>
        </div>
        <Scope grant={p} person={person} clocks={clocks} />
        {p.purpose && <p>Purpose · {p.purpose}</p>}
        {manage && p.kind === "report" && p.state === "active" && first.can_issue && first.membership_id &&
          <details className="min-w-0">
            <summary className="cursor-pointer">Let a teammate request this report</summary>
            <p className="my-2 text-muted-foreground">Share this text with a teammate to use in a private chat in this account. You’ll review their request in Inbox.</p>
            <CopyLine label="report request" text={`I need temporary access to report ${p.id}. Ask account admin ${first.membership_id} to review. Ask me for the purpose, end time and number of opens.`} />
          </details>}
        {p.kind !== "report" && <Evidence grant={p} />}
        {p.proposal && <OwnerDecision id={p.proposal} account={url.split("/")[4]} active={["active", "exhausted"].includes(p.state)} />}
        {p.decision && <ReviewDetail decision={p.decision} />}
        <div className="flex flex-wrap gap-2">
          {p.review_requested && <Button size="sm" onClick={() => edit("respond", p)}>Do you still need access?</Button>}
          {p.can_use && <Button size="sm" disabled={use.isPending} onClick={() => perform(p, "open")}>{({temporary:"Open report",team_report:"Open report",section_preview_v1:"Open preview",section_read_v1:"Open section"})[p.kind] || "Run check"}</Button>}
          {!manage && p.kind === "section_preview_v1" && p.recipient_id === first.membership_id && ["active","exhausted"].includes(p.state) &&
            <Button size="sm" variant="outline" onClick={() => edit("request_section", p)}>Request section access</Button>}
          {p.can_propose && <Button size="sm" disabled={use.isPending} onClick={() => perform(p, "propose")}>Ask owner to approve</Button>}
          {p.can_edit && !p.revoked && <>
            {manage && ["temporary","team_report"].includes(p.kind) && p.state === "active" && <Button size="sm" variant="outline" onClick={() => edit("review", p)}>Review usage</Button>}
            {p.state === "active" && ["record","temporary"].includes(p.kind) && !p.proposal && first.membership_id === p.issuer_id &&
              <Button size="sm" variant="outline" disabled={p.trigger && (!clocks.some((c) => c.id === p.trigger && Date.parse(c.expires_at) >= 1000 * (p.expires_at + 1)))} onClick={() => edit("renew", p)}>Extend</Button>}
            <Button size="sm" variant="outline" onClick={() => edit("revoke", p)}>{["prepare", "finished"].includes(p.decision?.choice) ? "Preview removal" : "Revoke"}</Button>
            {manage && p.batch_id && <Button size="sm" variant="outline" onClick={() => edit("batch", p)}>Revoke this batch</Button>}
          </>}
        </div>
        {result?.id === p.id && result.authority === p.authority && ["active","exhausted"].includes(p.state) &&
          <section aria-label="Private result" className="grid gap-2 rounded-md bg-muted p-3">
            <h4 className="font-medium">Private result · closes in one minute</h4>
            <dl>{Object.entries(result.data).map(([field, value]) => <div key={field}>
              <dt className="text-muted-foreground">{field}</dt><dd className="break-all">{String(value ?? "—")}</dd>
            </div>)}</dl>
            <Button size="sm" className="justify-self-start" variant="outline" onClick={close}>Close result</Button>
          </section>}
      </li>)}
    </ul>
    {grants.hasNextPage && <Button size="sm" disabled={grants.isFetching} variant="outline" onClick={grants.fetchNextPage}>Show more</Button>}
  </div>;
}

function SectionRequest({ account, grant, cancel }) {
  const [clock, setClock] = React.useState(now);
  const secondsLeft = grant.expires_at - clock;
  const maxMinutes = Math.min(30, Math.floor(secondsLeft / 60));
  const [throughEnd, setThroughEnd] = React.useState(secondsLeft <= 15 * 60);
  const [minutes, setMinutes] = React.useState(Math.max(1, Math.min(15, maxMinutes)));
  const [purpose, setPurpose] = React.useState("");
  React.useEffect(() => {
    const timer = setInterval(() => setClock(now()), 1000);
    return () => clearInterval(timer);
  }, []);
  const draft = useMutation({
    mutationFn: (request) => post("/api/v1/accounts/" + account + "/access/requests/preview", { draft: request }),
    retry: false,
  });
  const ended = secondsLeft <= 0 || Date.parse(draft.data?.draft?.expires_at) <= clock * 1000;
  return <section className="grid gap-3" aria-label="Request access to the report section">
    {ended && <p role="alert">This access window has ended.</p>}
    {draft.data ? <PermissionReview review={draft.data} account={account} disabled={ended} /> : !ended && <form onSubmit={e => {
      e.preventDefault();
      const at = now();
      const end = throughEnd ? grant.expires_at : at + Number(minutes) * 60;
      if (end <= at || end > grant.expires_at || end > at + 1800) {
        setClock(at);
        return;
      }
      const deadline = new Date(end * 1000);
      draft.mutate({ kind: "section", grant: grant.id, nonce: crypto.randomUUID(), purpose: purpose.trim(), limit: 1, expires_at: deadline.toISOString() });
    }}>
      <fieldset className="grid gap-2" disabled={draft.isPending}>
        <p>Request one private view. Access ends by {time(grant.expires_at)}, even if approval comes later.</p>
        {secondsLeft <= 1800 && <label className="flex items-center gap-2">
          <Input type="checkbox" checked={throughEnd} onChange={e => setThroughEnd(e.target.checked)} />
          Until the preview ends at {time(grant.expires_at)}
        </label>}
        {!throughEnd && maxMinutes > 0 && <label>Minutes to open once<Input type="number" min="1" max={maxMinutes} required value={minutes} onChange={e => setMinutes(e.target.value)} /></label>}
        {!throughEnd && minutes > maxMinutes && <p role="alert">Choose a shorter time or request access until the preview ends.</p>}
        <label>Why you need the section<Input maxLength={500} required value={purpose} onChange={e => setPurpose(e.target.value)} /></label>
        <Button size="sm" type="submit" disabled={!throughEnd && (maxMinutes < 1 || minutes > maxMinutes)}>Preview request</Button>
      </fieldset>
    </form>}
    {draft.error && <p role="alert">{draft.error.message}</p>}
    <Button size="sm" variant="ghost" onClick={cancel}>Back to access</Button>
  </section>;
}

function OwnerDecision({ id, account, active }) {
  const query = useQuery({
    queryKey: ["delegation-approval", account, id], queryFn: () => fetchApproval(id, account),
    retry: false, refetchOnMount: "always", gcTime: 0,
  });
  if (query.error) return <p role="alert">Could not confirm the approval. Check your Inbox before trying again.</p>;
  const row = query.data;
  if (!row) return <p role="status">Checking approval…</p>;
  if (!active && row.status === "pending") return <p>Approval stopped with this permission.</p>;
  return <React.Suspense fallback={<p>Loading approval…</p>}>
    <Approval approval={{ ...row, summary: row.summary?.text }} account={account} onDecided={query.refetch} />
  </React.Suspense>;
}

function Scope({ grant: p, person, clocks }) {
  const scope = p.scope;
  if (p.action_policy) return <div className="grid gap-2">
    <RecordActionPolicy policy={p.action_policy} scope={scope} limit={p.limit} expires={p.expires_at} />
    {p.used > 0 && <p>{p.day_used || 0} used today · {p.used} used in total</p>}
  </div>;
  return <div>
    {p.kind !== "report" && <p>{p.recipient_id === p.issuer_id ? "Your task" : person(p.issuer_id) + " → " + person(p.recipient_id)} · {p.used} of {p.limit} uses claimed</p>}
    {p.trigger && <p>Schedule · {clocks.find((c) => c.id === p.trigger)?.name || "Time-limited watch"}. Pausing or editing it stops this task. Results stay out of chat.</p>}
    {scope?.table && <p>{scope.source} / {scope.table} · Record {scope.record} · {scope.fields.join(", ")}</p>}
    {p.role && p.kind !== "record" && <p>Report role · {p.role}</p>}
    {scope?.to ? <p>Owner approval required · {scope.from} → {scope.to}</p> :
      <p>{p.can_propose ? "May ask the owner to approve one update" : "Read only"}</p>}
    {p.kind === "report" ? <p>Maximum duration · {p.max_hours} hours</p> : <p>Ends {time(p.expires_at)}</p>}
  </div>;
}

function ReviewDetail({ decision }) {
  return <p>{decisions[decision.choice]} · {decision.reason}
    {!!decision.until && (decision.until <= now() ? " · Review due" : " · Check again " + time(decision.until))}
  </p>;
}

function Evidence({ grant: p }) {
  const days = p.window_days || 90;
  if (p.observation === "ended") return <p>{p.last_used ? "Last claimed " + time(p.last_used) : "No recorded use before access ended."}</p>;
  if (p.observation === "unused" && p.coverage === "complete") return <p>No uses claimed through this permission in {days} days. Check with the owner before removing it.</p>;
  if (p.last_used) return <p>Last claimed {time(p.last_used)}</p>;
  return <p className="text-muted-foreground">No use recorded since {time(p.starts_at)}. A full {days} days of current access is needed to assess inactivity.</p>;
}

const grantsURL = account => "/api/v1/accounts/" + account + "/access/grants";

export async function saveSuggestedPolicy(client, account, proposal) {
  const result = await post(grantsURL(account), { ...proposal.policy, review: proposal.review });
  refreshPermissions(client, false);
  return result.grant;
}

// Natural-language drafts join the same owner review as a hand-written
// policy. The first save submits the exact server-reviewed command.
export function SuggestedPolicy({ account, proposal, cancel, saved }) {
  const client = useQueryClient();
  const c = proposal.policy;
  const rule = c.action_policy;
  const initial = {
    mode: "policy", name: c.name, source: c.scope.source, table: c.scope.table,
    fields: c.scope.fields[0], from: c.scope.from, to: c.scope.to,
    matchField: rule.field, equals: rule.equals, and: rule.and || [], then: rule.then || [],
    daily: String(rule.daily), limit: String(c.limit), hours: String(proposal.hours),
  };
  const refresh = () => refreshPermissions(client, false);
  return <GrantEditor action="delegate" url={grantsURL(account)}
    initial={initial} suggestion={proposal} sources={[{ name: c.scope.source }]} cancel={cancel}
    refresh={refresh} saved={(_, name) => { refresh(); saved(name); }} />;
}

function GrantEditor({ url, action, initial, suggestion, grant: p, members, roles = [], sources, clocks = [], reports = [], person, cancel, saved, refresh }) {
  const [proposed, setProposed] = React.useState(suggestion);
  const [draft, setDraft] = React.useState({ source: sources[0]?.name || "", role: roles[0] || "", table: "", record: "", fields: "",
    trigger: "", name: "", recipient: "", report: reports[0]?.id || "", limit: "5", hours: "24", mode: "read", from: "", to: "", choice: action === "respond" ? "" : "keep", reason: "",
    and: [], then: [], matchField: "", equals: "", daily: "1", approval: "ask", ...initial });
  const policy = action === "delegate" && draft.mode === "policy";
  const review = useMutation({ mutationFn: (body) => post(url + "/preview", body) });
  function resetReview() {
    setProposed(null);
    review.reset();
  }
  const commit = useMutation({ mutationFn: (body) => post(url, body),
    onSuccess: (_, command) => saved(({ respond: "Response recorded. Access is unchanged.", revoke: "Access revoked.", review: "Review saved. Access is unchanged.", define: "Report published.",
      renew: "End time updated.", issue: "Temporary access granted.", delegate: policy ? "Action policy saved." : "Task delegated." })[action], command.name),
    onError: (err) => { if (err.status === 409) { resetReview(); refresh(); } },
  });
  const selected = reports.find((report) => report.id === draft.report);
  const clock = !policy && clocks.find((c) => c.id === (p?.trigger || draft.trigger));
  const maxHours = selected && action === "issue" ? selected.max_hours : p?.max_hours || 2160;
  const hours = Math.min(Number(draft.hours), maxHours);
  function update(values) {
    setDraft(d => ({ ...d, ...values }));
    review.reset();
    commit.reset();
  }
  function field(key) {
    return { value: draft[key], onChange: event => update({ [key]: event.target.value }) };
  }
  function submit(e) {
    e.preventDefault();
    const cmd = { action, request_id: crypto.randomUUID() };
    if (p) Object.assign(cmd, { id: p.id, revision: p.revision });
    if (action === "delegate" || action === "define") {
      cmd.name = draft.name.trim();
      cmd.scope = { source: draft.source, table: draft.table.trim(), record: policy ? "" : draft.record.trim(), fields: draft.fields.split(",").map((s) => s.trim()) };
      if (draft.mode === "ask" || policy) Object.assign(cmd.scope, { from: draft.from, to: draft.to });
      if (policy) {
        const terms = rows => rows.map(row => ({ ...row, field: row.field.trim() }));
        cmd.action_policy = { field: draft.matchField.trim(), equals: draft.equals, daily: Number(draft.daily),
          automatic: !draft.then.length && draft.approval === "auto",
          ...(draft.and.length && { and: terms(draft.and) }),
          ...(draft.then.length && { then: terms(draft.then) }) };
      }
      if (action === "define") Object.assign(cmd, { role: draft.role, max_hours: hours });
    }
    if (action === "issue") cmd.report_id = draft.report;
    if (action === "delegate" || action === "issue") Object.assign(cmd, { recipient_id: policy ? "" : draft.recipient.trim(), limit: Number(draft.limit) });
    if (["delegate", "issue", "renew"].includes(action)) cmd.expires_at = (action === "renew" ? p.expires_at : now()) + hours * 3600;
    if (action === "renew") cmd.expires_at = Math.min(cmd.expires_at, now() + maxHours * 3600);
    if (clock && ["delegate", "renew"].includes(action)) {
      if (action === "delegate") Object.assign(cmd, { trigger: clock.id, recipient_id: "" });
      cmd.expires_at = Math.min(cmd.expires_at, Math.floor(Date.parse(clock.expires_at) / 1000));
    }
    if (action === "respond") cmd.decision = { choice: draft.choice };
    if (action === "review") cmd.decision = { choice: draft.choice, reason: draft.reason.trim(),
      ...(draft.choice === "keep" ? { until: Math.min(p.expires_at, now() + 3600 * hours) } : {}) };
    review.mutate(cmd);
  }
  const preview = proposed ? { grant: proposed.policy, review: proposed.review } : review.data;
  return <fieldset disabled={commit.isPending || review.isPending} className="mt-3 grid min-w-0 gap-3 @container">
    <h3 className="text-base font-semibold text-heading">{policy ? (preview ? "Review action policy" : suggestion ? "Edit action policy" : "Create an action policy") : actions[action]}{p && " · " + p.name}</h3>
    {!preview && <form className={policy ? "access-form text-sm [&_label]:grid [&_label]:min-w-0 [&_label]:gap-1 [&_label]:text-[0.8125rem] [&_label]:font-medium" : "access-form"} onSubmit={submit}>
      {p && <Scope grant={p} person={person} clocks={clocks} />}
      {action === "issue" && <>
        <label>Report<Select {...field("report")}>{reports.map((r) => <option value={r.id} key={r.id}>{r.name}</option>)}</Select></label>
        <label>Give access to<Select required {...field("recipient")}><option value="">Choose a person</option>
          {members.map((m) => <option value={m.membership_id} key={m.membership_id}>{m.email || "User " + m.user_id}</option>)}</Select></label>
      </>}
      {(action === "delegate" || action === "define") && <>
        <div className={policy ? "grid min-w-0 gap-3 @md:grid-cols-2" : "contents"}>
        <label>{policy ? "Policy name" : action === "delegate" ? "Task name" : "Report name"}<Input required maxLength={120} {...field("name")} /></label>
        {action === "delegate" && !suggestion && <label>What can this task do?<Select {...field("mode")}><option value="read">Read selected fields</option><option value="ask">Read one field and ask before changing it</option><option value="policy">Blueprint action policy</option></Select></label>}
        {policy ? null : action === "delegate" ? <>
          {!!clocks.length && <label>Run this task<Select {...field("trigger")}>
            <option value="">On demand</option>
            {clocks.map((c) => <option key={c.id} value={c.id}>With {c.name}</option>)}
          </Select></label>}
          {clock ? <p>Runs privately for you until {new Date(clock.expires_at).toLocaleString()} at the latest. It can notify you of changes or request one approval. The schedule keeps its own access.</p>
            : <label>Teammate email or membership ID<Input placeholder="Leave blank for my own task" {...field("recipient")} /></label>}
        </>
          : <label>Report role<Select required {...field("role")}>{roles.map((role) => <option key={role}>{role}</option>)}</Select></label>}
        {!suggestion && <label>Data source<Select required {...field("source")}>{sources.map((s) => <option key={s.name}>{s.name}</option>)}</Select></label>}
        <label>Table name<Input required {...field("table")} /></label>
        {suggestion && <p className="text-sm text-muted-foreground @md:col-span-2">Default database · <strong className="text-heading [overflow-wrap:anywhere]">{draft.source}</strong></p>}
        </div>
        {policy ? <PolicyFields draft={draft} field={field} update={update} hours={hours} maxHours={maxHours} /> : <>
          <label>Record key<Input required {...field("record")} /></label>
          <label>{draft.mode === "ask" ? "Field to change" : "Fields to read, separated by commas"}<Input required {...field("fields")} /></label>
          {draft.mode === "ask" && <>
            <label>Current value<Input required {...field("from")} /></label>
            <label>Proposed value<Input required {...field("to")} /></label>
          </>}
        </>}
      </>}
      {action === "respond" && <label>Do you still need this report?<Select required {...field("choice")}>
        <option value="">Choose a response</option>
        <option value="needed">I still need access</option>
        <option value="finished">I no longer need access</option>
      </Select></label>}
      {action === "review" && <>
        <Evidence grant={p} />
        <label>Review decision<Select {...field("choice")}>
          <option value="keep">Keep until the next check</option>
          {p.state === "active" && <option value="ask">Ask the recipient if they still need it</option>}
          <option value="prepare">Prepare removal for review</option>
          <option value="dismiss">Dismiss with a reason</option>
        </Select></label>
        <label>Reason<Input required maxLength={500} {...field("reason")} /></label>
      </>}
      {!policy && !["revoke","respond"].includes(action) && (action !== "review" || draft.choice === "keep") &&
        <label>{{ define: "Maximum hours", renew: "Additional hours", review: "Check again in hours" }[action] || "Hours of access"}
          <Input type="number" min="1" required max={maxHours} {...field("hours")} value={draft.hours && String(hours)} /></label>}
      {!policy && ["issue","delegate"].includes(action) && <label>Maximum uses<Input type="number" min="1" max="1000" required {...field("limit")} /></label>}
      <div className={policy ? "flex flex-wrap items-center gap-2 border-t pt-3" : "contents"}>
        <Button size={policy ? "default" : "sm"} type="submit" className="justify-self-start">{policy ? "Review policy" : action === "review" ? "Review decision" : "Preview access"}</Button>
        {policy && <Button type="button" variant="ghost" onClick={cancel}>{suggestion ? "Revise request" : "Cancel"}</Button>}
      </div>
    </form>}
    {preview && <section aria-label="Permission preview" className={policy ? "grid min-w-0 gap-4" : "grid gap-2 rounded-md bg-muted p-3"}>
      <h4 className="font-semibold [overflow-wrap:anywhere]">{preview.grant.name}</h4>
      {policy && preview.grant.action_policy && <RecordActionPolicySummary policy={preview.grant.action_policy}
        scope={preview.grant.scope} limit={preview.grant.limit} />}
      {!policy && <Scope grant={preview.grant} person={person} clocks={clocks} />}
      {action === "respond" && <p>{draft.choice === "needed" ? "I still need access." : "I no longer need access."} An account admin can see your answer. Access stays unchanged.</p>}
      {action === "review" && <>
        <ReviewDetail decision={preview.grant.decision} />
        <p>This records the decision only. Access stays unchanged.</p>
      </>}
      {action === "define" && <p>Account admins can give another member this private, fixed report.</p>}
      {action === "issue" && <p>This report can read outside the usual profile. All other access stays the same.</p>}
      {action === "delegate" && !policy && draft.recipient && !clock && <p>Recipient · {draft.recipient}</p>}
      {action === "delegate" && !policy && <p>Each check or proposal uses one allowance. There can be only one proposal. Normal access stays the same.</p>}
      {action === "renew" && <p>Previous uses still count. The new end time stays within the report or schedule limit.</p>}
      {action === "revoke" && <p>{p.kind === "report" ? "All permissions for this report will stop." : "Future uses and pending approvals will stop."} Previous results and independent access remain.</p>}
      {!policy && <p>This access ends if a required permission is withdrawn or the underlying data rules change.</p>}
      <BlueprintDecision effect={policy && "Save this policy in My access. You choose which monitor can use it."}>
        <Button size={policy ? "default" : "sm"} onClick={() => commit.mutate({ ...(proposed?.policy || review.variables), review: preview.review })}>{policy ? "Save policy" : actions[action]}</Button>
        <Button size={policy ? "default" : "sm"} variant="outline" onClick={() => { resetReview(); commit.reset(); }}>{policy ? "Edit policy" : "Back"}</Button>
        {policy && <Button variant="ghost" onClick={cancel}>{suggestion ? "Revise request" : "Cancel"}</Button>}
      </BlueprintDecision>
      {policy && <BlueprintDetails label="Record changes, approval and limits">
        <Scope grant={preview.grant} person={person} clocks={clocks} />
      </BlueprintDetails>}
    </section>}
    {(review.error || commit.error) && <p role="alert">{(review.error || commit.error).message}</p>}
    {!policy && <Button variant="ghost" size="sm" className="justify-self-start" onClick={cancel}>Cancel</Button>}
  </fieldset>;
}
