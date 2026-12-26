import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, CalendarClock, Check, Sparkles } from "lucide-react";
import { Link, useSearchParams } from "react-router-dom";
import { useConsole } from "@/components/Layout/console-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { PageHeader } from "@/components/ui";
import { errorText, fetchJSON } from "@/services/graphql";
import { RoutinePlan, useDecision } from "./Reviews";
import { weekDays } from "@/services/mission";

const endpoint = "/api/v1/routines/setup";
const field = "h-10 min-w-0 rounded-md border border-input bg-background px-3";
const freshPlan = () => ({
  name: "", goal: "", query: "", cadence: "weekly", time: "09:00", day: "1",
  timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC",
});
const newRequestID = () => Array.from(window.crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");

function submitSetup(account, action, plan, extra = {}) {
  return fetchJSON(endpoint, {
    account,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ action, plan, ...extra }),
  });
}

export default function FirstRoutine() {
  const { bootstrap, isLoading } = useConsole();
  const [params, setParams] = useSearchParams();
  const id = params.get("review");
  const account = bootstrap?.identity?.user_ref;
  const workspace = bootstrap?.account?.id;
  const enabled = Boolean(bootstrap?.first_routine);
  const client = useQueryClient();
  const [carry, setCarry] = React.useState(null);
  const options = useQuery({
    queryKey: ["routine-setup-options", account], queryFn: () => fetchJSON(endpoint, { account: workspace }),
    retry: false, enabled: enabled && !id,
  });
  const review = useQuery({
    queryKey: ["routine-setup-review", account, id], enabled: enabled && Boolean(id), retry: false, staleTime: 0,
    queryFn: () => fetchJSON(endpoint + "?review=" + encodeURIComponent(id), { account: workspace }),
    refetchOnMount: "always",
    refetchInterval: ({ state }) => ["needs_review", "needs_context", "running"].includes(state.data?.status) ? 5000 : false,
  });

  function opened(row) {
    client.setQueryData(["routine-setup-review", account, row.id], row);
    void client.invalidateQueries({ queryKey: ["reviews"] });
    setParams({ review: row.id });
  }

  return <div className="mx-auto grid w-full max-w-4xl gap-5 pb-8">
    <PageHeader title="Set up a routine" description="Choose one number to report from your data. Preview the calculation, ask for review and schedule it." />
    {!enabled && !isLoading && <section className="soft-card grid gap-3 p-5">
      <p>Open the guide on an agent server with a connected database, Reviews and Watches. Sign in with a local account or use a configured review team.</p>
      {bootstrap?.manage && <Link to="/admin/setup" className="text-primary underline">Open database and account setup</Link>}
      <Link to="/user/watches" className="text-primary underline">Back to Watches</Link>
    </section>}
    {(isLoading || options.isLoading || review.isLoading) && <p role="status">Opening routine setup…</p>}
    {(options.error || review.error) && <div className="grid gap-2" role="alert">
      <p>{errorText(options.error || review.error, "Routine setup is unavailable.")}</p>
      <Button variant="outline" className="justify-self-start" onClick={() => (id ? review : options).refetch()}>Try again</Button>
    </div>}
    {enabled && id && review.data && <ReviewProgress key={account + ":" + id + ":" + review.data.version}
      row={{ ...review.data, workspace_id: workspace }} refresh={() => review.refetch()} startAgain={(plan) => { setCarry(plan); setParams({}); }} />}
    {enabled && !id && options.data && <RoutineDraft key={account} workspace={workspace} initial={carry} options={options.data} teamNames={bootstrap?.team_names}
      invitedByAdmin={Boolean(bootstrap?.manage)} onSent={opened} />}
  </div>;
}

function RoutineDraft({ workspace, initial, options, teamNames, invitedByAdmin, onSent }) {
  const [plan, setPlan] = React.useState(() => initial || freshPlan());
  const [reviewer, setReviewer] = React.useState("");
  const [destination, setDestination] = React.useState(options.local_reviewers ? "person" : "team");
  const [route, setRoute] = React.useState("");
  const [preview, setPreview] = React.useState(null);
  const [requestID, setRequestID] = React.useState(newRequestID);
  const [error, setError] = React.useState(null);
  const run = useMutation({ mutationFn: ({ action, plan, extra }) => submitSetup(workspace, action, plan, extra) });
  const busy = run.isPending;
  const teams = options.routes || [];

  function edit(key, value) {
    setPlan((current) => ({ ...current, [key]: value }));
    if (preview) setPreview(null);
    setError(null);
  }

  async function submit(action) {
    setError(null);
    if (action === "preview") setPreview(null);
    try {
      const extra = action === "send" ? { request_id: requestID, ...(destination === "person" ? { reviewer: reviewer.trim() } : { route }) } : {};
      const data = await run.mutateAsync({ action, plan: action === "send" ? preview.plan : plan, extra });
      if (action === "draft") edit("query", data.query);
      if (action === "preview") {
        setPlan(data.plan);
        setPreview(data);
      }
      if (action === "send") onSent(data);
    } catch (err) {
      if (err.status === 409) setRequestID(newRequestID());
      setError(errorText(err, "Couldn’t complete this step."));
    }
  }

  return <>
    <section aria-labelledby="plan-heading" className="soft-card grid min-w-0 gap-5 p-5 sm:p-6">
      <h2 id="plan-heading" className="text-xl font-semibold text-heading">1. Draft and preview the calculation</h2>
      <fieldset className="grid min-w-0 gap-4" disabled={busy}>
        <label className="grid gap-1.5 text-sm font-medium">Routine name
          <Input maxLength={100} value={plan.name} onChange={(e) => edit("name", e.target.value)} placeholder="Open invoices" />
        </label>
        <label className="grid gap-1.5 text-sm font-medium">What should it report?
          <Input maxLength={400} value={plan.goal} onChange={(e) => edit("goal", e.target.value)} placeholder="Count invoices whose payment status is overdue" />
        </label>
        <div className="flex">
          <Button type="button" variant="outline" disabled={!plan.goal.trim() || busy} onClick={() => submit("draft")}>
            <Sparkles aria-hidden="true" /> {busy && run.variables?.action === "draft" ? "Drafting from your data…" : "Draft with DeepORG"}
          </Button>
        </div>
        <label className="grid gap-1.5 text-sm font-medium">GraphQL calculation
          <Textarea className="font-mono text-xs" rows={5} maxLength={4096} value={plan.query} onChange={(e) => edit("query", e.target.value)} />
          <span className="text-xs font-normal text-muted-foreground">Use one table and a count, sum or other aggregate. A filter can narrow which records count.</span>
        </label>
        <div className="grid min-w-0 grid-cols-2 gap-3 sm:grid-cols-4">
          <label className="grid gap-1.5 text-sm font-medium">Repeats
            <select className={field} value={plan.cadence} onChange={(e) => edit("cadence", e.target.value)}>
              <option value="weekly">Weekly</option><option value="daily">Daily</option>
            </select>
          </label>
          {plan.cadence === "weekly" && <label className="grid gap-1.5 text-sm font-medium">Day
            <select className={field} value={plan.day || "1"} onChange={(e) => edit("day", e.target.value)}>
              {weekDays.map((day, index) => <option key={day} value={index}>{day}</option>)}
            </select>
          </label>}
          <label className="grid gap-1.5 text-sm font-medium">Time
            <Input type="time" value={plan.time} onChange={(e) => edit("time", e.target.value)} />
          </label>
          <label className="grid gap-1.5 text-sm font-medium">Time zone
            <Input maxLength={64} value={plan.timezone} onChange={(e) => edit("timezone", e.target.value)} />
          </label>
        </div>
        <Button type="button" className="justify-self-start" disabled={busy || !plan.name.trim() || !plan.goal.trim() || !plan.query.trim() || !plan.time || !plan.timezone.trim()}
          onClick={() => submit("preview")}>
          {busy && run.variables?.action === "preview" ? "Reading database…" : "Preview calculation"} <ArrowRight aria-hidden="true" />
        </Button>
      </fieldset>
      {preview && <output className="grid gap-1 rounded-lg bg-muted p-4" aria-label="Database preview">
        <span className="text-sm font-medium">Current database value</span>
        <strong className="break-all text-2xl tabular-nums">{preview.value ?? "No value"}</strong>
        <span className="text-xs text-muted-foreground">Next scheduled time in your browser’s time zone <time dateTime={preview.next}>{new Date(preview.next).toLocaleString()}</time></span>
      </output>}
      {error && run.variables?.action !== "send" && <p role="alert" className="text-sm text-destructive">{error}</p>}
    </section>
    <section aria-labelledby="review-heading" className="soft-card grid min-w-0 gap-4 p-5 sm:p-6">
      <h2 id="review-heading" className="text-xl font-semibold text-heading">2. Ask for review</h2>
      <p className="text-sm text-muted-foreground">Ask someone who owns the calculation. They’ll see the query and schedule in Inbox. The database preview stays with you.</p>
      <fieldset className="grid min-w-0 gap-3" disabled={busy}>
        {options.local_reviewers && teams.length > 0 && <label className="grid gap-1.5 text-sm font-medium">Review destination
          <select className={field} value={destination} onChange={(e) => setDestination(e.target.value)}>
            <option value="person">Teammate</option><option value="team">Review team</option>
          </select>
        </label>}
        {destination === "person" ? <label className="grid gap-1.5 text-sm font-medium">Teammate’s email in this account
          <Input type="email" value={reviewer} onChange={(e) => setReviewer(e.target.value)} />
        </label> : <label className="grid gap-1.5 text-sm font-medium">Review team
          <select className={field} value={route} onChange={(e) => setRoute(e.target.value)}>
            <option value="">Choose a team</option>{teams.map((team) => <option key={team} value={team}>{teamNames?.[team] || team}</option>)}
          </select>
        </label>}
        {destination === "person" && invitedByAdmin && <Link to="/admin/setup" className="justify-self-start text-sm text-primary underline">Invite a teammate in Setup</Link>}
        <Button type="button" className="justify-self-start"
          disabled={busy || !preview || !(destination === "person" ? reviewer.includes("@") : route)} onClick={() => submit("send")}>
          {busy && run.variables?.action === "send" ? "Sending…" : "Send for review"}
        </Button>
      </fieldset>
      {!preview && <p className="text-xs text-muted-foreground">Preview the current calculation before sending it.</p>}
      {error && run.variables?.action === "send" && <p role="alert" className="text-sm text-destructive">{error}</p>}
    </section>
  </>;
}

function ReviewProgress({ row, refresh, startAgain }) {
  const { detail, status } = row;
  const plan = detail.routine_setup;
  const decision = useDecision(row);
  const client = useQueryClient();
  const [context, setContext] = React.useState("");
  const can = (action) => row.actions?.includes(action);
  const done = status === "completed" && detail.watch_id;
  const restart = ["expired", "cancelled"].includes(status) || (status === "ready" && !can("schedule_routine"));

  async function perform(action, values) {
    try {
      await decision.mutateAsync({ action, ...values });
      if (action === "schedule_routine") void client.invalidateQueries({ queryKey: ["mission", "watches"] });
    } catch {
      // useDecision exposes the error in the step.
    } finally {
      void refresh();
    }
  }

  return <section className="soft-card grid min-w-0 gap-4 p-5 sm:p-6">
    <div className="flex items-center gap-2">
      {done ? <Check className="size-5 text-primary" aria-hidden="true" /> : <CalendarClock className="size-5 text-primary" aria-hidden="true" />}
      <h2 className="text-xl font-semibold text-heading">{done ? "Routine scheduled" : "3. Schedule the reviewed routine"}</h2>
    </div>
    <RoutinePlan plan={plan} />
    <p className="text-sm text-muted-foreground">Reviewer {detail.route}</p>
    {detail.followup && <p className="text-sm">The reviewer asked “{detail.followup}”</p>}
    {can("context") && <div className="grid gap-2">
      <label className="grid gap-1.5 text-sm">Context for the reviewer
        <Input maxLength={600} value={context} onChange={(e) => setContext(e.target.value)} />
      </label>
      <Button className="justify-self-start" variant="outline" disabled={decision.isPending || !context.trim()}
        onClick={() => perform("context", { value: context.trim() })}>Share context</Button>
    </div>}
    {status === "needs_review" && <p role="status">Waiting for the reviewer to answer in Inbox.</p>}
    {status === "expired" && <p>This request has expired.</p>}
    {status === "cancelled" && <p>This request was cancelled.</p>}
    {detail.answer && <p className="text-sm">Decision <strong>{detail.answer}</strong></p>}
    {detail.route_unavailable && !done && <p role="alert">This reviewer is no longer available.</p>}
    {decision.error && <p role="alert" className="text-sm text-destructive">{decision.error.message}</p>}
    <div className="flex flex-wrap gap-2">
      {can("schedule_routine") && <Button type="button" disabled={decision.isPending}
        onClick={() => perform("schedule_routine")}>{decision.isPending ? "Scheduling…" : status === "running" ? "Finish scheduling" : "Schedule routine"}</Button>}
      {done && <Button asChild><Link to={"/user/watches?watch_id=" + encodeURIComponent(detail.watch_id)}>Open routine</Link></Button>}
      {can("cancel") && <Button variant="ghost" disabled={decision.isPending} onClick={() => perform("cancel")}>Cancel request</Button>}
      {restart && <Button variant="outline" onClick={() => startAgain(plan)}>Revise the plan</Button>}
      {!done && <Button variant="ghost" asChild><Link to="/user/inbox">Open Inbox</Link></Button>}
    </div>
  </section>;
}
