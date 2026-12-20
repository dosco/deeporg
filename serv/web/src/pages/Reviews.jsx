import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { ArrowUpRight, Users } from "lucide-react";
import { ApprovalCard } from "../components/ApprovalCard";
import { Button } from "../components/ui/button";
import { agentStatus, changeReview, listReviews } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { Review as MetricReview } from "./TeamMetrics";

const field = "w-full min-w-0 rounded-lg border border-border bg-background p-2 text-sm text-foreground";
const card = "soft-card grid min-w-0 gap-3 p-4 text-sm leading-5 sm:p-5";
const note = "text-xs leading-5 text-muted-foreground";
const states = {
  needs_review: "Waiting for an answer", needs_context: "More context requested",
  ready: "Ready to continue", running: "Continuing in chat", completed: "Completed in chat",
  expired: "Expired", cancelled: "Cancelled", failed: "Couldn’t finish in chat",
};
const date = (time) => new Date(time).toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

export function useReviews(identity, thread = "", enabled = true) {
  return useQuery({
    queryKey: ["reviews", identity, thread],
    queryFn: () => listReviews(thread), enabled, retry: false, staleTime: 0, gcTime: 0,
    refetchOnWindowFocus: "always",
    refetchInterval: (query) => {
      if (query.state.data?.some((item) => ["ready", "running", "needs_review", "needs_context"].includes(item.status))) return 5000;
      return thread ? false : 30000;
    },
  });
}

function useDecision(row) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input) => changeReview({ id: row.id, expected_version: row.version, ...input }),
    onSettled: async (result, error, { action }) => {
      if (!error && action === "preview_review") return;
      await client.invalidateQueries({ queryKey: ["reviews"] });
      if (row.kind === "metric") await client.invalidateQueries({ queryKey: ["personal-metrics"] });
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

function RoutePicker({ names, route, setRoute }) {
  return <label className="grid gap-1.5">Send to
    <select className={field} value={route} onChange={(e) => setRoute(e.target.value)}>
      <option value="">Choose a team</option>
      {names.map((name) => <option key={name}>{name}</option>)}
    </select>
  </label>;
}

export function ChatReview({ proposal, messageID, routes, rankings = [], query, pending }) {
  const [open, setOpen] = React.useState(Boolean(proposal.question));
  const [route, setRoute] = React.useState(proposal.route || "");
  const [question, setQuestion] = React.useState(proposal.question || "");
  const [choices, setChoices] = React.useState((proposal.options || []).join("\n"));
  const [preset, setPreset] = React.useState(false);
  const ranking = rankings.find((item) => item.route === route);
  const request = useDecision(proposal);
  const options = choices.split("\n").map((s) => s.trim()).filter(Boolean);
  const valid = routes.includes(route) && question.trim() && !/[\r\n]/.test(question.trim()) &&
    options.length !== 1 && options.length <= 6 && options.every((v) => v.length <= 140) &&
    new Set(options.map((v) => v.toLowerCase())).size === options.length;
  if (query.error) return <Failure error={query.error} />;
  if (!query.data) return null;
  const row = query.data.find((item) => item.id === proposal.id);
  if (row) return <Question key={row.version} row={row} routes={routes} pending={pending} />;
  if (!routes.length) return null;
  if (!open) return <Button size="sm" variant="ghost" className="justify-self-start" onClick={() => setOpen(true)}><Users aria-hidden="true" />Ask a team</Button>;
  return <form className={card} onSubmit={(e) => {
    e.preventDefault();
    if (valid) request.mutate({ action: "send", route, question: question.trim(), options, message_id: messageID, ...(preset ? { target: "ranking" } : {}) });
  }}>
    <h3 className="font-semibold text-heading">Ask a team</h3>
    <p className={note}>Members of the selected group can see the question and choices below. Your conversation stays private. Leave out sensitive details.</p>
    <RoutePicker names={routes} route={route} setRoute={(name) => {
      if (preset) { setQuestion(""); setChoices(""); setPreset(false); }
      setRoute(name);
    }} />
    {ranking && <label className="flex items-start gap-2 rounded-lg bg-muted p-3">
      <input type="checkbox" className="mt-1" checked={preset} onChange={(e) => {
        setPreset(e.target.checked);
        setQuestion(e.target.checked ? ranking.question : proposal.question || "");
        setChoices(((e.target.checked ? ranking.options : proposal.options) || []).join("\n"));
      }} />
      <span>Use the saved ranking question<span className={"block " + note}>{ranking.question} DeepORG will read the current list and apply the chosen order.</span></span>
    </label>}
    <label className="grid gap-1.5">Question<input className={field} readOnly={preset} value={question} maxLength={600} onChange={(e) => setQuestion(e.target.value)} /></label>
    <label className="grid gap-1.5">Answer choices<textarea className={field} rows={2} readOnly={preset} value={choices} onChange={(e) => setChoices(e.target.value)} />
      {!preset && <span className={note}>Enter two to six choices, one per line. Leave blank for a short written answer.</span>}
    </label>
    <p className={note}>The first answer applies only here. DeepORG will continue this request with read-only access when you have chat or Inbox open.</p>
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={!valid || request.isPending}>Send question</Button>
      <Button type="button" size="sm" variant="ghost" onClick={() => setOpen(false)}>Keep private</Button>
    </div>
    <Failure error={request.error} />
  </form>;
}

function Question({ row, routes, pending, inbox }) {
  const { detail, actions, status, direction } = row;
  const [value, setValue] = React.useState("");
  const [route, setRoute] = React.useState("");
  const [mode, setMode] = React.useState("");
  const decision = useDecision(row);
  const allowed = (action) => actions?.includes(action);
  const busy = decision.isPending || pending;
  const send = (action, extra = {}) => decision.mutate({ action, ...extra });
  const continued = React.useRef(false);
  React.useEffect(() => {
    if (status === "ready" && direction === "outgoing" && actions?.includes("continue") && !pending && !continued.current) {
      continued.current = true;
      decision.mutate({ action: "continue" });
    }
  }, [status, direction, actions, pending, decision.mutate]);
  const outgoing = direction === "outgoing";
  const writing = mode === "ask_context" || allowed("context");
  const options = detail.options || [];
  return <article className={card}>
    <div className="flex flex-wrap items-center justify-between gap-2 text-xs font-medium text-muted-foreground">
      <span className="inline-flex items-center gap-1.5"><Users className="size-4" aria-hidden="true" />{detail.route}</span>
      <span>{states[status]}</span>
    </div>
    <h3 className="break-words font-semibold text-heading">{detail.question}</h3>
    {detail.context && <p>{detail.context}</p>}
    {detail.followup && <p>They asked “{detail.followup}”</p>}
    {detail.answer && <p>Answer from {detail.route} · <strong>{detail.answer}</strong></p>}
    {outgoing && !detail.answer && !!options.length && <p className={note}>{options.join(" · ")}</p>}
    {detail.route_unavailable && <p role="alert">This destination is no longer available.</p>}
    {detail.claimed_until && <p className={note}>Claimed until {date(detail.claimed_until)}</p>}
    {["needs_review", "needs_context"].includes(status) && <p className={note}>Expires {date(row.expires_at)} · One answer applies to this request only.</p>}
    {mode === "redirect" ? <>
      <RoutePicker names={routes.filter((name) => name !== detail.route)} route={route} setRoute={setRoute} />
      <p className={note}>The new team receives the original question and choices. Extra context stays behind.</p>
      <Button size="sm" disabled={busy || !route} onClick={() => send("redirect", { route })}>Send to new team</Button>
    </> : writing || (allowed("answer") && !options.length) ? <>
      <label className="grid gap-1.5">{writing ? (mode ? "What do you need to know?" : "Context to share with this team") : "Your answer"}
        <input className={field} maxLength={allowed("context") ? 600 : 400} value={value} onChange={(e) => setValue(e.target.value)} />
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
        {allowed("continue") && <Button size="sm" disabled={busy} onClick={() => send("continue")}>{busy ? "Continuing…" : "Continue in chat"}</Button>}
        {allowed("claim") && <Button size="sm" variant="secondary" disabled={busy} onClick={() => send("claim")}>Claim</Button>}
        {allowed("ask_context") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => { setMode("ask_context"); setValue(""); }}>Ask for context</Button>}
        {allowed("pass") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("pass")}>Pass</Button>}
        {allowed("redirect") && routes.some((name) => name !== detail.route) && <Button size="sm" variant="secondary" disabled={busy} onClick={() => setMode("redirect")}>Redirect</Button>}
        {allowed("cancel") && <Button size="sm" variant="ghost" disabled={busy} onClick={() => send("cancel")}>Cancel request</Button>}
      </>}
      {inbox && row.thread_id && <Link className="inline-flex items-center gap-1 text-xs underline" to={"/user/agent?thread=" + encodeURIComponent(row.thread_id)}>Open chat <ArrowUpRight className="size-3" /></Link>}
    </div>
    {detail.history?.length > 0 && <details className={note}>
      <summary className="cursor-pointer">Review history</summary>
      <ol className="mt-1">{detail.history.map((event, i) => <li key={i}>{date(event.at)} · {event.action.replaceAll("_", " ")} {event.by && "· " + event.by}</li>)}</ol>
    </details>}
    <Failure error={decision.error} />
  </article>;
}

function ExistingReview({ row }) {
  const decision = useDecision(row);
  const d = row.detail;
  const [samples, setSamples] = React.useState("");
  const [error, setError] = React.useState("");
  if (row.kind === "write" || row.kind === "configuration") {
    return <ApprovalCard approval={{ ...d, summary: d.summary?.text || row.title, expect: d.expect?.text }}
      onDecision={async (action) => (await decision.mutateAsync({ action }))?.detail} />;
  }
  if (row.kind === "metric") {
    const preview = decision.data?.detail?.preview;
    return <div className={card}>
      <ul><MetricReview queueOnly review={d} busy={decision.isPending}
        act={({ action, id }) => decision.mutate({ action, target: id })}
        preview={preview ? { id: decision.variables.target, value: preview } : null} /></ul>
      <Failure error={decision.error} />
    </div>;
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
  return <article className={card}>
    <span className={note}>Watch {d.part}</span>
    <h3 className="font-semibold text-heading">{row.title}</h3>
    <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-muted p-3 text-xs">{d.query || d.saved_query_name}{"\n"}{JSON.stringify({ variables: d.variables, condition: d.condition || undefined, schedule: d.schedule, absence: d.absence, enrichment: d.enrichment, delivery: d.delivery }, null, 2)}</pre>
    {row.actions?.includes("preview") && <>
      <label className="grid gap-1">Sample events (optional)
        <textarea className={field} rows={2} value={samples} onChange={(e) => setSamples(e.target.value)} placeholder="Leave blank to use previous watch events" />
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
  </article>;
}

export function ReviewInbox({ query }) {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const status = useQuery({
    queryKey: ["agent-status", identityKey], queryFn: agentStatus,
    enabled: Boolean(query.data?.some((row) => row.actions?.includes("redirect"))),
  });
  if (query.error) return <p role="alert">Couldn’t load reviews. <button className="underline" onClick={() => query.refetch()}>Try again</button></p>;
  if (query.isLoading) return <p role="status" className={note}>Checking for reviews…</p>;
  return <>
    {[["incoming", "Needs my input"], ["outgoing", "Waiting on others"]].map(([direction, heading]) => {
      const rows = (query.data || []).filter((item) => item.direction === direction);
      return rows.length > 0 && <section key={direction} className="grid gap-3" aria-label={heading}>
        <h2 className="font-semibold text-heading">{heading} <span className={note}>{rows.length}</span></h2>
        {rows.map((row) => row.kind === "question"
          ? <Question inbox key={row.id + row.version} row={row} routes={status.data?.review_routes || []} />
          : <ExistingReview key={row.id + row.version} row={row} />)}
      </section>;
    })}
  </>;
}
