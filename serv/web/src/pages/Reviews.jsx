import { Card } from "@/components/ui/card";
import { useConsole } from "@/components/Layout/console-context";
import { Textarea } from "@/components/ui/textarea";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { chatArtifactLink } from "@/lib/chat-artifacts";
import AccountLink from "@/components/Layout/AccountLink";
import { inboxMemberships, inboxRows } from "@/services/accounts";
import BusinessDefinitions from "./BusinessDefinitions";
import { Link } from "@/app/router";
import { ArrowUpRight, ArrowRightLeft, Sparkles, Users } from "@/components/icons";
import { ApprovalCard } from "../components/ApprovalCard";
import { Button } from "../components/ui/button";
import { MarkdownContent } from "../components/ui/markdown-content";
import { agentStatus, changeReview, listReviews } from "../services/agent";
import { weekDays } from "../services/mission";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import SkillTrial from "./BlueprintSkillTrial";
import { BlueprintDecision } from "@/components/BlueprintDecision";
import { ProtocolReview } from "./BlueprintProtocol";
import { WorkMetricForm } from "./WorkMetric";
import { Review as MetricReview } from "./TeamMetrics";

const note = "text-xs leading-5 text-muted-foreground";
const byteLength = (text) => new TextEncoder().encode(text).length;
const states = {
  draft: "Private draft",
  needs_review: "Waiting for an answer", needs_context: "More context requested",
  queued: "Queued for background continuation", ready: "Ready to continue", running: "Continuing in chat", completed: "Completed in chat",
  expired: "Expired", cancelled: "Cancelled", failed: "Couldn’t finish in chat",
};
const date = (time) => new Date(time).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

export function useReviews(identity, thread = "", enabled = true, accounts) {
  return useQuery({
    queryKey: ["reviews", identity, thread, inboxMemberships(accounts)],
    queryFn: () => inboxRows(accounts, (account) => listReviews(thread, account)), enabled, retry: false, staleTime: 0, gcTime: 0,
    refetchOnWindowFocus: "always",
  });
}

export function useDecision(row) {
  const client = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (input) => changeReview({ id: row.id, expected_version: row.version, ...input }, row.workspace_id),
    onSettled: async (result, error, { action }) => {
      if (!error && ["preview_review", "recommend", "compare", "match", "assist_rule", "assist_organization", "validate_organization"].includes(action)) return;
      await client.invalidateQueries({ queryKey: ["reviews"] });
      await client.invalidateQueries({ queryKey: ["pulse"] });
      if (row.kind === "blueprint_skill") {
        for (const key of ["bot-directory", "agent-skills", "skill-management", "bot-management", "notifications", "notifications-count"]) {
          client.invalidateQueries({ queryKey: [key] });
        }
      }
      if (row.task_id || row.detail?.task_id) await client.invalidateQueries({ queryKey: ["mission"] });
      if (row.kind === "work_metric" && error) await client.invalidateQueries({ queryKey: ["personal-metrics"] });
      if (row.kind === "metric" || row.kind === "rule" || row.kind === "consensus") await client.invalidateQueries({ queryKey: ["personal-metrics"] });
      if (row.kind === "write" || row.kind === "configuration") {
        await client.invalidateQueries({ queryKey: ["notifications"] });
        await client.invalidateQueries({ queryKey: ["notifications-count"] });
      }
    },
  });
}

function Failure({ error }) {
  return error ? <p role="alert" className="text-sm text-destructive">{error.message || "Couldn’t update this review. Refresh and try again."}</p> : null;
}

function RoutePicker({ names, route, setRoute, labels }) {
  const { bootstrap } = useConsole();
  const display = labels || bootstrap?.team_names;
  return <label className="grid gap-1.5">Send to
    <Select value={route} onChange={(e) => setRoute(e.target.value)}>
      <option value="">Choose a team</option>
      {names.map((name) => <option key={name} value={name}>{display?.[name] || name}</option>)}
    </Select>
  </label>;
}

function WorkLinks({ work }) {
  if (!work?.task_id && !work?.watch_id && !work?.source_unavailable) return null;
  return <div className={"grid gap-1 " + note}>
    <div className="flex flex-wrap gap-3">
      {work.task_id && <AccountLink account={work.workspace_id} className="underline" to={"/user/tasks?task_id=" + encodeURIComponent(work.task_id)}>Open task</AccountLink>}
      {work.watch_id && <AccountLink account={work.workspace_id} className="underline" to={"/user/watches?watch_id=" + encodeURIComponent(work.watch_id)}>{work.workflow ? "Open watch" : "Open routine"}</AccountLink>}
    </div>
    {work.source_unavailable && <p role="alert">This work changed or is no longer available. The decision can’t be used.</p>}
  </div>;
}

export function LinkedReviews({ reviews, taskID, watchID }) {
  const rows = reviews?.filter((item) => item.kind === "question" && item.direction === "outgoing" &&
    (taskID ? item.detail?.task_id === taskID : watchID && item.detail?.watch_id === watchID));
  if (!rows?.length) return null;
  return <div className="grid gap-1 py-1">{rows.map((row) =>
    <Link key={row.id} className="block truncate text-xs text-primary underline underline-offset-2"
      to={"/user/agent?thread=" + encodeURIComponent(row.thread_id)}>
      {row.detail.source_unavailable ? "Work changed" : states[row.status]} · {row.detail.question}
    </Link>)}</div>;
}

export function ChatReview({ proposal, messageID, routes, routeNames, rankings = [], query, pending, inbox = false, account }) {
  const [open, setOpen] = React.useState(Boolean(proposal.question));
  const [knowledge, setKnowledge] = React.useState(!!proposal.knowledge);
  const eligible = routes.filter(name => proposal.knowledge_routes?.includes(name));
  if (knowledge) routes = eligible;
  const [selected, setRoute] = React.useState(null);
  const [teammate, setTeammate] = React.useState("");
  const suggest = useDecision({ ...proposal, workspace_id: account });
  const [question, setQuestion] = React.useState(proposal.question || "");
  const [choices, setChoices] = React.useState((proposal.options || []).join("\n"));
  const [preset, setPreset] = React.useState(false);
  const request = useDecision({ ...proposal, workspace_id: account });
  const options = choices.split("\n").map((s) => s.trim()).filter(Boolean);
  const matches = (item) => !!item?.knowledge === knowledge && item?.question === question.trim() && JSON.stringify(item.options || []) === JSON.stringify(options);
  const hint = matches(suggest.data?.detail) ? suggest.data.detail : matches(proposal) ? proposal : null;
  const suggested = routes.includes(hint?.route) ? hint.route : "";
  // A late suggestion must never replace a team the requester picked.
  const route = selected ?? suggested;
  const chooseMember = !knowledge && proposal.choose_teammate === true;
  const memberSelected = chooseMember && route === "";
  const canSend = memberSelected ? teammate.trim().includes("@") : routes.includes(route);
  const title = chooseMember ? "Ask for a review" : "Ask a team";
  const ranking = rankings.find((item) => item.route === route);
  const valid = question.trim() && byteLength(question.trim()) <= 600 && !/[\r\n]/.test(question.trim()) &&
    options.length !== 1 && options.length <= 6 && options.every((v) => byteLength(v) <= 140) &&
    new Set(options.map((v) => v.toLowerCase())).size === options.length;
  if (query.error) return <Failure error={query.error} />;
  if (!query.data) return null;
  const row = query.data.find((item) => item.id === proposal.id && (!account || item.workspace_id === account));
  if (row?.detail?.workflow) return <Question key={row.version} row={row} routes={routes} pending={pending} inbox={inbox} />;
  if (proposal.linked) return <Link className={note + " underline"} to="/user/inbox">{states[row?.status] || "View decision"} · Inbox</Link>;
  if (row && (row.status !== "draft" || row.detail?.source_unavailable || (!routes.length && !chooseMember))) {
    return <Question key={row.version} row={row} routes={routes} pending={pending} inbox={inbox} />;
  }
  if (knowledge && !routes.length && !row) return <p className={note}>No other reviewer is available for this knowledge question on your label. The draft stays private.</p>;
  if ((!routes.length && !chooseMember && !knowledge) || (proposal.watch_id && !row)) return null;
  if (!open) return <Button size="sm" variant="ghost" className="justify-self-start" onClick={() => setOpen(true)}><Users aria-hidden="true" />{title}</Button>;
  return <Card as="form" compact onSubmit={(e) => {
    e.preventDefault();
    if (valid && canSend && !request.isPending) request.mutate({
      action: "send", question: question.trim(), options, message_id: messageID,
      ...(memberSelected ? { reviewer: teammate.trim() } : { route }),
      ...(preset ? { target: "ranking" } : knowledge ? { target: "knowledge" } : {}),
    });
  }}>
    <h3 className="font-semibold text-heading">{proposal.watch_id ? "Review a private routine question" : title}</h3>
    <WorkLinks work={{ ...proposal, workspace_id: account }} />
    {proposal.watch_id && <p className={note}>Your watch keeps monitoring. This routine waits for the decision or for you to dismiss the draft. Future runs won’t inherit the answer.</p>}
    <p className={note}>The reviewer can see the question and choices below. Your conversation stays private. Leave out sensitive details.</p>
    {!preset && !!eligible.length && <label className="flex items-start gap-2">
      <Input type="checkbox" checked={knowledge} disabled={!!choices.trim()} onChange={e => { setKnowledge(e.target.checked); setRoute(null); }} />
      <span>Ask about shared knowledge<span className={"block " + note}>Ask a reviewer on this label for a fact or practice. They can redirect the question to another eligible team. Sharing an answer requires a separate publication review.</span></span>
    </label>}
    {routes.length > 0 && <RoutePicker names={routes} route={route} labels={routeNames} setRoute={(name) => {
      if (preset) { setQuestion(""); setChoices(""); setPreset(false); }
      setRoute(name);
    }} />}
    {chooseMember && routes.length > 0 && !memberSelected &&
      <Button type="button" variant="ghost" size="sm" className="justify-self-start" onClick={() => { setRoute(""); setPreset(false); }}>Choose a teammate</Button>}
    {memberSelected && <label className="grid gap-1.5">Teammate’s email in this account
      <Input type="email" value={teammate} onChange={(e) => setTeammate(e.target.value)} required />
    </label>}
    {!preset && <div className="grid gap-2">
      {hint?.reason && (!hint.route || suggested) && <div role="status" className="grid gap-1 rounded-lg bg-muted p-3">
        {suggested && <strong>Suggested team · {suggested}</strong>}
        <p>{hint.reason}</p>
        {hint.alternatives?.some((name) => routes.includes(name)) && <p className={note}>
          {suggested ? "Also relevant" : "Possible teams"} · {hint.alternatives.filter((name) => routes.includes(name)).join(", ")}
        </p>}
        {suggested && suggested !== route && <Button type="button" variant="secondary" size="sm" className="justify-self-start" onClick={() => setRoute(suggested)}>Use {suggested}</Button>}
      </div>}
      {routes.length > 1 && <Button type="button" variant="ghost" size="sm" className="justify-self-start" disabled={!valid || suggest.isPending || request.isPending}
        onClick={() => suggest.mutate({ action: "recommend", ...(knowledge && { target: "knowledge" }), message_id: messageID, question: question.trim(), options })}>
        <Sparkles aria-hidden="true" />{suggest.isPending ? "Checking teams…" : "Suggest a team"}
      </Button>}
      <Failure error={suggest.error} />
    </div>}
    {!knowledge && ranking && <label className="flex items-start gap-2 rounded-lg bg-muted p-3">
      <Input type="checkbox" className="mt-1" checked={preset} onChange={(e) => {
        setRoute(route);
        setPreset(e.target.checked);
        setQuestion(e.target.checked ? ranking.question : proposal.question || "");
        setChoices(((e.target.checked ? ranking.options : proposal.options) || []).join("\n"));
      }} />
      <span>Use the saved ranking question<span className={"block " + note}>{ranking.question} DeepORG will read the current list and apply the chosen order.</span></span>
    </label>}
    <label className="grid gap-1.5">Question<Input readOnly={preset} value={question} maxLength={600} onChange={(e) => setQuestion(e.target.value)} /></label>
    {!knowledge && <label className="grid gap-1.5">Answer choices<Textarea rows={2} readOnly={preset} value={choices} onChange={(e) => setChoices(e.target.value)} />
      {!preset && <span className={note}>Enter two to six choices, one per line. Leave blank for a short written answer.</span>}
    </label>}
    <p className={note}>The answer applies only to this request. After sending, you can allow a single background read if your account is eligible.</p>
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={!valid || !canSend || request.isPending}>Send question</Button>
      {row?.actions?.includes("cancel")
        ? <Button type="button" size="sm" variant="ghost" disabled={request.isPending} onClick={() => request.mutate({ action: "cancel", expected_version: row.version })}>Dismiss draft</Button>
        : <Button type="button" size="sm" variant="ghost" onClick={() => setOpen(false)}>Keep private</Button>}
      {inbox && row?.thread_id && <AccountLink account={row.workspace_id} className="self-center text-xs underline" to={"/user/agent?thread=" + encodeURIComponent(row.thread_id)}>Open chat</AccountLink>}
    </div>
    <Failure error={request.error} />
  </Card>;
}

function ReviewerHelp({ row, disabled, onChoose }) {
  const [draft, setDraft] = React.useState("");
  const compare = useDecision(row);
  const match = useDecision(row);
  const options = row.detail.options || [];
  const preview = compare.data?.detail;
  const result = match.variables?.value === draft.trim() ? match.data?.detail : null;
  return <section aria-label="Private reviewer assistance" className="grid gap-2 rounded-lg bg-muted/60 p-3">
    <p className={note}>Only you see this analysis. The requester receives the answer you send.</p>
    {row.actions.includes("compare") && <>
      <Button size="sm" variant="secondary" className="justify-self-start" disabled={disabled || compare.isPending}
        onClick={() => compare.mutate({ action: "compare" })}>
        <ArrowRightLeft aria-hidden="true" />{compare.isPending ? "Checking current data…" : options.length ? "Ask DeepORG to compare" : "Ask DeepORG to investigate"}
      </Button>
      <div role="status" className="grid min-w-0 gap-2">
        {preview?.text && <MarkdownContent value={preview.text} className="min-w-0" />}
        {preview?.source && <p className={note}>Saved query · {preview.source}</p>}
      </div>
      <Failure error={compare.error} />
    </>}
    {row.actions.includes("match") && <details>
      <summary className="cursor-pointer font-medium">Match my notes to a choice</summary>
      <div className="mt-2 grid gap-2">
        <label className="grid gap-1">Private notes
          <Input maxLength={600} value={draft} onChange={(e) => setDraft(e.target.value)} />
        </label>
        <Button size="sm" variant="secondary" className="justify-self-start"
          disabled={disabled || match.isPending || !draft.trim() || byteLength(draft.trim()) > 600}
          onClick={() => match.mutate({ action: "match", value: draft.trim() })}>
          {match.isPending ? "Matching…" : "Suggest a choice"}
        </Button>
        {result?.text && <p role="status">{result.text}</p>}
        {options.includes(result?.choice) && <Button className="h-auto min-h-9 whitespace-normal text-left" size="sm" variant="outline"
          disabled={disabled} onClick={() => onChoose(result.choice)}>Use {result.choice}</Button>}
        <Failure error={match.error} />
      </div>
    </details>}
  </section>;
}

function BackgroundRead({ detail, allowed, status, busy, send }) {
  const service = detail.background_as === "service";
  const identity = service ? "the routine’s service account" : "your account";
  const enabled = detail.background_enabled;
  const canGrant = allowed("delegate") && detail.background_offer;
  if (!enabled && !canGrant) {
    if (detail.manual_only && status === "ready") return <p role="status" className={note}>
      Background access is off. The answer is saved. {allowed("continue") ? "Continue in chat to use your current access." : "Check your access before continuing."}
    </p>;
    if (status === "needs_review") return <p className={note}>{detail.manual_only
      ? "After the team answers, you can continue in chat using your own access."
      : "DeepORG will continue with your current access when you have chat or Inbox open."}</p>;
    return null;
  }
  return <div className="grid gap-2 rounded-lg bg-muted/50 p-3">
    <p className="flex flex-wrap items-center gap-2 font-medium text-heading">
      <span aria-hidden="true" className={"size-2 rounded-full " + (enabled ? "bg-primary" : "bg-muted-foreground")} />
      {enabled ? "Background read enabled" : "Finish while I’m away"}
    </p>
    <p className={note}>{detail.workflow
      ? <>DeepORG {enabled ? "will" : "can"} run <strong>{detail.workflow.next}</strong> once as you after the team answers, even if you close the console. It uses the saved input and posts the result in this chat.</>
      : enabled ? <>DeepORG will use {identity} for one read-only follow-up and save the result in this chat.</>
      : <>Allow DeepORG to use {identity} once after the team answers, even if you close the console. It can read fresh data and post the result in this chat.</>}</p>
    {allowed("revoke") && <Button type="button" size="sm" className="justify-self-start" variant="secondary" disabled={busy} onClick={() => send("revoke")}>Turn off background access</Button>}
    {canGrant && <Button type="button" size="sm" className="justify-self-start" variant="secondary" disabled={busy}
      onClick={() => send("delegate", { target: detail.background_offer })}>{service ? "Allow one service read" : "Allow one background read"}</Button>}
  </div>;
}

function WorkflowReceipts({ workflow, status }) {
  const { name, next, receipts, receipts_unavailable } = workflow;
  const attempted = receipts?.some((receipt) => receipt.step === "resume");
  return <section aria-label="Workflow steps" className="grid min-w-0 gap-2 border-t pt-3">
    <p className="break-words font-medium">{name} <span aria-hidden="true">→</span> {next}</p>
    {status === "draft" && <p className={note}>Only the question and choices go to the team. Their choice determines the next step. It can’t approve a write.</p>}
    {receipts?.map((receipt) => <details key={receipt.id} className={note}>
      <summary className="cursor-pointer break-words">
        {receipt.step === "prepare" ? name : next} · {receipt.state} · {date(receipt.finished_at || receipt.started_at)}
      </summary>
      <dl className="mt-2 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1">
        {[["Receipt", receipt.id], ["Source", receipt.source_hash], ["Result", receipt.result_hash]].map(([label, hash]) =>
          hash && <React.Fragment key={label}><dt>{label}</dt><dd className="break-all font-mono">{hash}</dd></React.Fragment>)}
      </dl>
    </details>)}
    {receipts_unavailable && <p role="alert">Couldn’t load all execution receipts.</p>}
    {status === "failed" && attempted && <p role="alert">The next step already started. Check its receipt and the chat before starting a new run. DeepORG won’t repeat it.</p>}
  </section>;
}

export function RoutinePlan({ plan }) {
  const repeats = plan.cadence === "weekly" ? `Every ${weekDays[Number(plan.day)]}` : "Every day";
  return <div className="grid min-w-0 gap-2 border-t pt-3 text-sm">
    <p className="font-medium text-heading">{plan.name}</p>
    <p className="break-words">{plan.goal}</p>
    <p>{repeats} at {plan.time} ({plan.timezone})</p>
    <details>
      <summary className="cursor-pointer">View GraphQL calculation</summary>
      <pre className="mt-2 overflow-x-auto whitespace-pre-wrap break-words rounded-md bg-muted p-3 text-xs"><code>{plan.query}</code></pre>
    </details>
  </div>;
}

function Question({ row, routes, pending, inbox, autoContinue = true }) {
  const { detail, actions, status, direction } = row;
  const [sharing, setSharing] = React.useState(false);
  routes = detail.routes || routes;
  const [value, setValue] = React.useState("");
  const [route, setRoute] = React.useState("");
  const [mode, setMode] = React.useState("");
  const decision = useDecision(row);
  const allowed = (action) => actions?.includes(action);
  const busy = decision.isPending || pending;
  const send = (action, extra = {}) => decision.mutate({ action, ...extra });
  const continued = React.useRef(false);
  React.useEffect(() => {
    if (autoContinue && !detail.knowledge && status === "ready" && direction === "outgoing" && !detail.manual_only && actions?.includes("continue") && !pending && !continued.current) {
      continued.current = true;
      decision.mutate({ action: "continue" });
    }
  }, [autoContinue, status, direction, detail.knowledge, detail.manual_only, actions, pending, decision.mutate]);
  const outgoing = direction === "outgoing";
  const writing = mode === "ask_context" || allowed("context");
  const options = detail.options || [];
  const routine = detail.routine_setup;
  return <Card as="article" compact>
    <div className="flex flex-wrap items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
      <span className="inline-flex items-center gap-1.5"><Users className="size-4" aria-hidden="true" />{detail.route_label || detail.route}</span>
      <span>{routine && status === "ready" ? "Review answered" : routine && status === "running" ? "Scheduling" : states[status]}</span>
    </div>
    <h3 className="break-words font-semibold text-heading">{detail.question}</h3>
    {detail.knowledge && <p className={note}>Knowledge question · The answer applies to this request. Only reviewed publications guide future runs.</p>}
    {routine && <RoutinePlan plan={routine} />}
    {outgoing && <WorkLinks work={{ ...detail, workspace_id: row.workspace_id }} />}
    {outgoing && detail.workflow && <WorkflowReceipts workflow={detail.workflow} status={status} />}
    {outgoing && !routine && !detail.source_unavailable && <BackgroundRead detail={detail} allowed={allowed} status={status} busy={busy} send={send} />}
    {outgoing && !routine && detail.watch_id && !detail.workflow && !detail.source_unavailable && ["needs_review", "needs_context", "queued", "ready", "failed"].includes(status) &&
      <p className={note}>Your watch keeps monitoring. This routine waits here until the review finishes, expires or is cancelled.</p>}
    {detail.context && <p>{detail.context}</p>}
    {detail.followup && <p>They asked “{detail.followup}”</p>}
    {detail.answer && <p>Answer from {detail.route_label || detail.route} · <strong>{detail.answer}</strong></p>}
    {outgoing && detail.suggest_knowledge && (sharing ?
      <BusinessDefinitions community account={row.workspace_id} identity={[row.workspace_id, row.id, row.version]}
        accessRevision={detail.access_revision} seed={{ category: "Local practice", meaning: detail.answer }}
        question={{ id: row.id, version: row.version }} onClose={() => setSharing(false)} /> :
      <Button variant="outline" disabled={busy} onClick={() => setSharing(true)}>Suggest as shared knowledge</Button>)}
    {outgoing && !routine && status === "completed" && <DecisionConsent row={row} busy={busy} send={send} />}
    {!outgoing && detail.guidance && <aside className="rounded-lg bg-muted/40 p-3">
      <p>Team guidance · <strong>{detail.guidance}</strong></p>
      <p className={note}>Choose the answer that fits this request. You can make a different decision.</p>
    </aside>}
    {outgoing && !detail.answer && !!options.length && <p className={note}>{options.join(" · ")}</p>}
    {detail.route_unavailable && <p role="alert">This destination is no longer available.</p>}
    {detail.claimed_until && <p className={note}>Claimed until {date(detail.claimed_until)}</p>}
    {["needs_review", "needs_context"].includes(status) && <p className={note}>Expires {date(row.expires_at)} · One answer applies to this request only.</p>}
    {!mode && allowed("answer") && (allowed("compare") || allowed("match")) &&
      <ReviewerHelp row={row} disabled={busy} onChoose={setValue} />}
    {mode === "redirect" ? <>
      <RoutePicker names={routes.filter((name) => name !== detail.route)} route={route} labels={detail.route_names} setRoute={setRoute} />
      <p className={note}>The new team receives the original question and choices. Extra context stays behind.</p>
      <Button size="sm" disabled={busy || !route} onClick={() => send("redirect", { route })}>Send to new team</Button>
    </> : writing || (allowed("answer") && !options.length) ? <>
      <label className="grid gap-1.5">{writing ? (mode ? "What do you need to know?" : "Context to share with this team") : "Your answer"}
        <Input maxLength={allowed("context") ? 600 : 400} value={value} onChange={(e) => setValue(e.target.value)} />
      </label>
      <Button className="justify-self-start" size="sm" disabled={busy || !value.trim()} onClick={() => send(mode || (writing ? "context" : "answer"), { value: value.trim() })}>
        {mode ? "Send request" : writing ? "Share context" : "Send answer"}
      </Button>
    </> : allowed("answer") && <div className="grid gap-2">
      {options.map((option) => <Button className="h-auto justify-start whitespace-normal break-words text-left aria-pressed:ring-2 aria-pressed:ring-primary" variant="secondary"
        key={option} aria-pressed={value === option} disabled={busy} onClick={() => setValue(option)}>{value === option && <span aria-hidden="true">✓</span>}{option}</Button>)}
      <Button className="justify-self-start" size="sm" disabled={busy || !value} onClick={() => send("answer", { value })}>Send answer</Button>
    </div>}
    <div className="flex flex-wrap items-center gap-2">
      {mode ? <Button size="sm" variant="ghost" onClick={() => { setMode(""); setValue(""); }}>Back</Button> : <>
        {allowed("send_workflow") && <Button type="button" size="sm" disabled={busy} onClick={() => send("send_workflow")}>Send question</Button>}
        {allowed("continue") && <Button size="sm" disabled={busy} onClick={() => send("continue")}>{busy ? "Continuing…" : "Continue in chat"}</Button>}
        {allowed("claim") && <Button size="sm" variant="secondary" disabled={busy} onClick={() => send("claim")}>Claim</Button>}
        {allowed("ask_context") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => { setMode("ask_context"); setValue(""); }}>Ask for context</Button>}
        {allowed("pass") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("pass")}>Pass</Button>}
        {allowed("redirect") && routes.some((name) => name !== detail.route) && <Button size="sm" variant="secondary" disabled={busy} onClick={() => setMode("redirect")}>Redirect</Button>}
        {allowed("cancel") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("cancel")}>{detail.workflow && status === "draft" ? "Dismiss draft" : "Cancel request"}</Button>}
      </>}
      {inbox && row.thread_id && <AccountLink account={row.workspace_id} className="inline-flex items-center gap-1 text-xs underline" to={"/user/agent?thread=" + encodeURIComponent(row.thread_id)}>Open chat <ArrowUpRight className="size-3" /></AccountLink>}
      {outgoing && routine && <AccountLink account={row.workspace_id} className="inline-flex items-center gap-1 text-xs underline" to={"/user/routines/setup?review=" + encodeURIComponent(row.id)}>Open routine setup <ArrowUpRight className="size-3" /></AccountLink>}
    </div>
    {detail.history?.length > 0 && <details className={note}>
      <summary className="cursor-pointer">Review history</summary>
      <ol className="mt-1">{detail.history.map((event, i) => <li key={i}>{date(event.at)} · {event.action.replaceAll("_", " ")} {event.by && "· " + event.by}</li>)}</ol>
    </details>}
    <Failure error={decision.error} />
  </Card>;
}

function ExistingReview({ row }) {
  const decision = useDecision(row);
  const d = row.detail;
  const [samples, setSamples] = React.useState("");
  const [error, setError] = React.useState("");
  if (row.kind === "write" || row.kind === "configuration") {
    return <ApprovalCard approval={{ ...d, summary: d.summary?.text || row.title, expect: d.expect?.text }}
      account={row.workspace_id} showReplacement={false}
      onDecision={async (action, reason) => (await decision.mutateAsync(reason ? { action, value: reason } : { action }))?.detail} />;
  }
  if (row.kind === "work_metric") return <Card as="article" compact><WorkMetricForm row={row} inbox /></Card>;
  if (row.kind === "metric") {
    const preview = decision.data?.detail?.preview;
    return <Card as="div" compact>
      <ul><MetricReview queueOnly review={d} busy={decision.isPending}
        act={({ action, id }) => decision.mutate({ action, target: id })}
        preview={preview ? { id: decision.variables.target, value: preview } : null} /></ul>
      <Failure error={decision.error} />
    </Card>;
  }
  const preview = () => {
    setError("");
    if (samples.trim()) {
      try {
        const values = JSON.parse(samples);
        if (!Array.isArray(values) || !values.length) throw new Error();
      } catch {
        setError("Enter a JSON array of sample events.");
        return;
      }
    }
    decision.mutate({ action: "preview", value: samples.trim() });
  };
  return <Card as="article" compact>
    <span className={note}>Watch {d.part}</span>
    <h3 className="font-semibold text-heading">{row.title}</h3>
    <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-muted p-3 text-xs">{d.query || d.saved_query_name}{"\n"}{JSON.stringify({ variables: d.variables, condition: d.condition || undefined, schedule: d.schedule, absence: d.absence, enrichment: d.enrichment, delivery: d.delivery }, null, 2)}</pre>
    {row.actions?.includes("preview") && <>
      <label className="grid gap-1">Sample events (optional)
        <Textarea rows={2} value={samples} onChange={(e) => setSamples(e.target.value)} placeholder="Leave blank to use previous watch events" />
      </label>
      {error && <p role="alert">{error}</p>}
      {d.preview && <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-all text-xs">{JSON.stringify(d.preview, null, 2)}</pre>}
    </>}
    <div className="flex flex-wrap gap-2">
      {row.actions?.includes("preview") && <Button size="sm" variant="secondary" disabled={decision.isPending} onClick={preview}>Preview flow</Button>}
      <Button size="sm" disabled={decision.isPending} onClick={() => decision.mutate({ action: "approve" })}>Approve {d.part}</Button>
      <Button size="sm" variant="ghost" disabled={decision.isPending} onClick={() => decision.mutate({ action: "reject" })}>Reject</Button>
    </div>
    <Failure error={decision.error} />
  </Card>;
}

function SharedSkillReview({ row }) {
  const decision = useDecision(row);
  const [consent, setConsent] = React.useState(false);
  const effectID = React.useId();
  const { skill, bot, audience, owner_approved, unavailable, revision, scheduled, private: personal } = row.detail;
  const { chat_thread: chatThread, chat_seq: chatSeq } = row.detail;
  const resumeURL = chatThread && chatSeq
    ? chatArtifactLink(chatThread, chatSeq)
    : "/user/blueprints?skill_request=" + encodeURIComponent(row.id);
  const can = action => row.actions?.includes(action);
  const publish = can("publish_skill") || can("approve_publish_skill");
  const approve = ["share_skill", "approve_private_skill", "publish_skill", "approve_publish_skill", "approve_skill"].find(can);
  const act = action => decision.mutate({ action });
  const busy = decision.isPending || decision.isSuccess;
  const decline = can("decline_skill") && <Button type="button" variant="outline" disabled={busy}
    onClick={() => act("decline_skill")}>Decline</Button>;
  if (skill?.previous && approve) {
    const nextVersion = skill.previous.revision + 1;
    const nextAudience = audience ? audience.toLowerCase() : "the current audience";
    let label;
    let effect;
    switch (approve) {
      case "share_skill":
        label = "Send to skill owner";
        effect = "Share the proposed instructions, thresholds, policy details and test results with the skill owner.";
        break;
      case "approve_private_skill":
        label = "Save private version " + nextVersion;
        effect = "Use version " + nextVersion + " for your new assignments.";
        break;
      case "approve_skill":
        label = "Approve for publication";
        effect = "A publisher can then release version " + nextVersion + " to " + nextAudience + " for new assignments.";
        break;
      default:
        label = (approve === "approve_publish_skill" ? "Approve and publish version " : "Publish version ") + nextVersion;
        effect = "Make this version available to " + nextAudience + " for new assignments.";
        break;
    }
    const controls = <div className="grid gap-2 py-1">
      <p id={effectID}>{effect}</p>
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" aria-describedby={effectID} disabled={busy} onClick={() => act(approve)}>{label}</Button>
        {decline}
      </div>
      <Failure error={decision.error} />
    </div>;
    return <article aria-label={"Skill request for " + skill.name} className="grid min-w-0 gap-3 rounded-xl border bg-raised p-4 text-sm [overflow-wrap:anywhere]">
      <header className="grid gap-1">
        <p className={note}>{owner_approved ? "Owner approved" : "Skill update"} · Review by {date(row.expires_at)}</p>
        <h3 className="text-lg font-semibold text-heading">{skill.name}</h3>
      </header>
      <SkillTrial shared={!personal} skill={skill} scheduled={scheduled} decision={controls} />
    </article>;
  }
  const ready = row.status === "ready";
  const title = revision ? bot + " · Version " + (revision + 1) : bot + " · Shared skill";
  const status = ready ? personal ? "Saved privately" : "Published"
    : owner_approved ? "Owner approved" : "Awaiting owner approval";
  const deadline = ready ? "Finish setup by" : owner_approved ? "Publish by" : "Review by";
  return <article aria-label={"Skill request for " + bot} className="grid min-w-0 gap-3 rounded-xl border p-4 text-sm [overflow-wrap:anywhere]">
    <header className="grid gap-1">
      <h3 className="text-lg font-semibold text-heading">{title}</h3>
      <p className={note}>{row.status === "expired" ? "Expired" : ready && scheduled
        ? status + " for new assignments. Running assignments keep their current version."
        : status + " · " + deadline + " " + date(row.expires_at)}</p>
    </header>
    {skill && <SkillTrial shared={!personal} skill={skill} scheduled={scheduled} decision={
      <div className="grid gap-2">
        <p>{publish ? <>Attach <strong>{skill.name}</strong> to {bot} for {audience.toLowerCase()}. Tasks using the prior bot version may pause.</> :
          <>Approve <strong>{skill.name}</strong> for {bot} and send it to a publisher.</>}</p>
        <label className="flex items-start gap-2 font-medium">
          <Input type="checkbox" disabled={busy} checked={consent} onChange={e => setConsent(e.target.checked)} className="mt-0.5" />
          {publish ? "I approve publishing this skill and attaching it to this bot." : "I approve this skill for the bot and want to send it to a publisher."}
        </label>
        <BlueprintDecision>
          {approve && <Button type="button" disabled={busy || !consent} onClick={() => act(approve)}>
            {publish ? "Publish and attach" : "Approve and send for publication"}
          </Button>}
          {decline}
        </BlueprintDecision>
      </div>
    } />}
    {unavailable && <p role="status">{scheduled ? "This suggestion is no longer available. Check the assignment and your access in Blueprints." : (revision ? "The skill, bot or your access changed." : "This bot or your access changed.") + " Start a new request from Blueprints."}</p>}
    <div className="flex flex-wrap items-center gap-2">
      {can("withdraw_skill") && <Button variant="outline" disabled={busy} onClick={() => act("withdraw_skill")}>Withdraw request</Button>}
      {can("resume_skill") && <AccountLink className="font-medium underline" account={row.workspace_id}
        to={resumeURL}>Finish Blueprint setup</AccountLink>}
      {can("dismiss_skill") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => act("dismiss_skill")}>Dismiss</Button>}
    </div>
    <Failure error={decision.error} />
  </article>;
}

export function ReviewInbox({ query, autoContinue = true }) {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const status = useQuery({
    queryKey: ["agent-status", identityKey], queryFn: agentStatus,
    enabled: Boolean(query.data?.some((row) => row.status === "draft" || row.actions?.includes("redirect"))),
  });
  if (query.error) return <p role="alert">Couldn’t load reviews. <Button size="inline" variant="quiet" type="button" onClick={() => query.refetch()}>Try again</Button></p>;
  if (query.isLoading) return <p role="status" className={note}>Checking for reviews…</p>;
  return <>
    {[["draft", "Private drafts"], ["incoming", "Needs my input"], ["outgoing", "My requests"]].map(([direction, heading]) => {
      const rows = (query.data || []).filter((item) => (item.status === "draft" ? "draft" : item.direction) === direction);
      // The same request and version can be visible to two different people.
      // Remount the private form even when both already have a cached Inbox.
      return rows.length > 0 && <section key={identityKey + ":" + direction} className="grid gap-3" aria-label={heading}>
        <h2 className="font-semibold text-heading">{heading} <span className={note}>{rows.length}</span></h2>
        {rows.map((row) => <div key={row.workspace_id + ":" + row.id + ":" + row.version} className="grid gap-1">
          {row.workspace_name && <p className={note}>{row.workspace_name}</p>}
          {row.status === "draft" && row.detail.draft && row.detail.message_id
            ? <ChatReview inbox query={query} account={row.workspace_id} proposal={row.detail.draft} messageID={row.detail.message_id}
                rankings={status.data?.review_rankings || []} routes={row.detail?.routes || status.data?.review_routes || []} routeNames={row.detail?.route_names} />
            : row.kind === "blueprint_skill"
            ? <SharedSkillReview row={row} />
            : row.kind === "blueprint"
            ? <ProtocolReview row={row} />
            : row.kind === "knowledge"
            ? <BusinessDefinitions community={!row.detail.card_id} card={row.detail.card_id ? { id: row.detail.card_id } : undefined}
                reviewVersion={row.version} identity={[identityKey, row.workspace_id, row.id]} account={row.workspace_id} accessRevision={row.detail.access_revision} />
            : row.kind === "question"
            ? <Question inbox autoContinue={autoContinue} row={row} routes={row.detail?.routes || status.data?.review_routes || []} />
            : <ExistingReview row={row} />}
        </div>)}
      </section>;
    })}
  </>;
}

export function DecisionConsent({ row, busy, send }) {
  const { detail: d, actions } = row;
  const can = (action) => actions?.includes(action);
  if (!d.shared && !d.case_only && !can("share_decision")) return null;
  return <div className="grid min-w-0 gap-2">
    {d.shared ? <p className={note}>Shared for review{d.rule_team && ` with ${d.rule_team}`}. Withdrawing removes this case from future proposals. Published rules stay in place.</p>
      : d.case_only ? <p className={note}>Kept for this case only.</p>
      : <div className={note}>
        <p>Share the question, choices and answer with {d.rule_team} experts to help them propose a rule. Your chat stays private.</p>
        <p>Choices · {d.options.join(" · ")}</p>
      </div>}
    <div className="flex flex-wrap gap-2">
      {can("share_decision") && <Button size="sm" variant="secondary" disabled={busy} onClick={() => send("share_decision", { target: d.consent })}>Share for review</Button>}
      {can("keep_case") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("keep_case")}>{d.shared ? "Withdraw contribution" : "Keep case-specific"}</Button>}
      {can("reconsider") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("reconsider")}>Reconsider sharing</Button>}
    </div>
  </div>;
}
