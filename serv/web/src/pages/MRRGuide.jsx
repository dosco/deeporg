import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowRight, CheckCircle2, CirclePause } from "lucide-react";
import { Link } from "react-router-dom";
import { useConsole } from "@/components/Layout/console-context";
import { Button } from "@/components/ui/button";
import { MarkdownContent } from "@/components/ui/markdown-content";
import { Textarea } from "@/components/ui/textarea";
import { errorText, fetchJSON } from "@/services/graphql";
import { signInAsDemo, signInForMRRGuide } from "@/services/session";

const endpoint = "/api/v1/demo/mrr";
const stateKey = ["mrr-walkthrough"];
const comparisonQuestion = "Compare the sum of mrr_cents in cents under each rule, excluding cancelled subscriptions";

const steps = [
  { title: "Compare the two MRR totals", states: ["start", "draft"] },
  { title: "Ask Finance to decide", states: ["send", "authorize", "answer", "waiting", "retry"] },
  { title: "Publish the shared definition", states: ["align", "finance_endorse", "sales_endorse", "publish"] },
  { title: "Schedule the weekly report", states: ["schedule", "preview", "delivering"] },
  { title: "See what happens when Sales changes its formula", states: ["change", "preview_change", "done"] },
];

const actions = {
  start: ["Compare published totals", "Open the Finance and Sales definitions and calculate both totals from the demo database."],
  draft: ["Draft a question for Finance", "Finance counts active subscriptions. Sales includes past-due subscriptions. Ask Finance which calculation to use in the weekly report."],
  send: ["Send to Finance", "Send Finance a checked comparison of the two choices. DeepORG can run the same calculation after the reviewer decides."],
  authorize: ["Allow one background continuation", "Let DeepORG finish this report after Finance answers. It will read fresh data with the requester’s access."],
  answer: ["Answer as Finance · Use active only", "You’re acting as the Finance reviewer. Confirm that this report should count only active subscriptions."],
  waiting: ["", "Finance answered. DeepORG is picking up the original request in the same conversation."],
  retry: ["Continue from the decision", "Finance’s answer is saved. Continue the report from that decision."],
  align: ["Approve Sales using active only", "Sales still uses a different formula. Act as the Sales publisher to validate and publish the active-only calculation for Sales."],
  finance_endorse: ["Endorse as Finance", "The formulas now agree. As the Finance publisher, endorse the shared calculation."],
  sales_endorse: ["Endorse as Sales", "As the Sales publisher, give the second endorsement."],
  publish: ["Publish organization default", "Both teams have endorsed the calculation. Publish it for the organization."],
  schedule: ["Schedule weekly MRR", "Create a Monday 9 a.m. UTC routine and link it to the organization’s published definition."],
  preview: ["Run the next Monday report now", "Advance this demo routine to its next scheduled run and open the report."],
  delivering: ["", "DeepORG is processing the scheduled run."],
  change: ["Restore Sales’ previous formula", "Act as the Sales publisher and restore the formula that includes past-due subscriptions."],
  preview_change: ["Run the next scheduled check", "The team formulas now differ. See what the linked routine does on its next run."],
  done: ["", "The routine is paused. Open Inbox to review its linked definition."],
};

function runGuideAction(action, question) {
  return fetchJSON(endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ action, question }),
  });
}

export default function MRRGuide() {
  const { bootstrap } = useConsole();
  const enabled = Boolean(bootstrap?.mrr_guide);
  const client = useQueryClient();
  const state = useQuery({
    queryKey: stateKey,
    queryFn: () => fetchJSON(endpoint),
    enabled,
    retry: false,
    refetchInterval: ({ state }) => ["waiting", "delivering"].includes(state.data?.step) ? 2000 : false,
    refetchOnMount: "always",
  });
  const [question, setQuestion] = React.useState(null);
  const guide = state.data;
  const editableQuestion = question ?? comparisonQuestion;
  React.useEffect(() => { setQuestion(null); }, [guide?.request]);

  const run = useMutation({
    mutationFn: async (action) => {
      if (action === "join" || action === "leave") {
        await (action === "join" ? signInForMRRGuide() : signInAsDemo());
        // Drop all cached console data when switching the signed demo identity.
        window.location.assign(action === "join" ? "/user/demo" : "/user/agent");
        return undefined;
      }
      if (action === "draft") {
        const result = await fetchJSON("/api/v1/agent", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ instruction: guide.prompt, thread_id: guide.thread }),
        });
        if (!result?.review?.id) throw new Error("DeepORG couldn’t open the draft. Try again.");
        return fetchJSON(endpoint);
      }
      return runGuideAction(action, action === "send" ? editableQuestion.trim() : undefined);
    },
    onSuccess: (result) => {
      if (result) client.setQueryData(stateKey, result);
    },
    onError: () => { void state.refetch(); },
  });

  if (!enabled) return <p className="mx-auto max-w-3xl p-4 text-muted-foreground">The MRR walkthrough is available in the agentic SaaS Ops demo.</p>;
  const index = steps.findIndex((step) => step.states.includes(guide?.step));
  const [button, description] = actions[guide?.step] || [];
  const busy = run.isPending;
  return <div className="mx-auto grid max-w-6xl gap-6 pb-10">
    <header className="flex flex-wrap items-start justify-between gap-4 border-b border-border pb-5">
      <div className="max-w-2xl">
        <p className="text-sm font-medium text-muted-foreground">SaaS Ops walkthrough</p>
        <h1 className="mt-1 text-3xl font-semibold tracking-tight text-heading sm:text-4xl">Why do Finance and Sales report different MRR?</h1>
        <p className="mt-3 text-sm leading-6 text-muted-foreground">Follow a revenue report from two different calculations to a shared definition, then see how DeepORG handles a formula change.</p>
      </div>
      {guide && <Button type="button" variant="ghost" disabled={busy} onClick={() => run.mutate("leave")}>Return to the demo operator</Button>}
    </header>

    {state.isLoading && <p role="status">Opening the walkthrough…</p>}
    {state.error?.status === 401 && !guide && <section className="soft-card grid justify-items-start gap-4 p-5">
      <p className="text-sm text-muted-foreground">Start with a dedicated demo account. During the walkthrough you’ll make decisions as the sample Finance and Sales publishers.</p>
      <Button disabled={busy} onClick={() => run.mutate("join")}>{busy ? "Opening…" : "Start walkthrough"}<ArrowRight aria-hidden="true" /></Button>
      <Link to="/user/agent" className="text-sm underline underline-offset-4">Open the regular console</Link>
    </section>}
    {state.error && state.error?.status !== 401 && <p role="alert">{errorText(state.error, "Couldn’t open the walkthrough.")} <button className="underline" onClick={() => state.refetch()}>Retry</button></p>}

    {guide && <div className="grid gap-5 lg:grid-cols-[minmax(14rem,0.8fr)_2fr]">
      <nav aria-label="Walkthrough progress" className="self-start">
        <ol className="grid gap-1">
          {steps.map((step, i) => <li key={step.title} aria-current={i === index ? "step" : undefined} className={i === index ? "flex items-start gap-2 rounded-lg bg-muted p-2.5 text-sm font-semibold" : "flex items-start gap-2 p-2.5 text-sm text-muted-foreground"}>
            {i < index || guide.step === "done" ? <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-teal-600 dark:text-teal-400" aria-label="Complete" /> : <span aria-hidden="true" className="mt-1 size-3 shrink-0 rounded-full border border-current" />}
            {step.title}
          </li>)}
        </ol>
      </nav>

      <section className="soft-card grid min-w-0 gap-4 break-words p-5 sm:p-6" aria-label="Current walkthrough step">
        <h2 className="text-xl font-semibold text-heading">{steps[index]?.title}</h2>
        {guide.finance && guide.sales && <dl className="grid gap-2 sm:grid-cols-2">
          <div className="rounded-lg border border-border p-3"><dt>Finance MRR</dt><dd className="text-2xl font-semibold tabular-nums">{guide.finance}</dd><dd className="text-xs text-muted-foreground">Active subscriptions</dd></div>
          <div className="rounded-lg border border-border p-3"><dt>Sales MRR</dt><dd className="text-2xl font-semibold tabular-nums">{guide.sales}</dd><dd className="text-xs text-muted-foreground">Includes past-due subscriptions</dd></div>
        </dl>}
        <p className="text-sm leading-6 text-muted-foreground">{description}</p>
        {["preview", "preview_change"].includes(guide.step) && guide.next &&
          <p className="text-sm">Next scheduled run <time dateTime={guide.next}>{new Date(guide.next).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}</time></p>}
        {guide.step === "send" && <div className="grid gap-3 text-sm">
          {guide.draft && <div className="rounded-lg bg-muted p-3"><p className="font-medium">DeepORG’s draft</p><p>{guide.draft}</p></div>}
          {guide.route && <p className="text-xs text-muted-foreground">Suggested team · {guide.route}</p>}
          <label className="grid gap-2">
            Comparison to send to Finance
            <Textarea rows={3} maxLength={600} value={editableQuestion} onChange={(event) => setQuestion(event.target.value)} />
          </label>
          <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
            <li>Only active subscriptions</li>
            <li>Active and past-due subscriptions</li>
          </ul>
        </div>}
        {["authorize", "answer", "waiting", "retry"].includes(guide.step) && <div className="rounded-lg border border-border p-3 text-sm">
          <p className="font-medium">Finance review request</p>
          <p className="mt-1">{guide.draft}</p>
          {guide.decision && <p className="mt-2">Finance chose {guide.decision.toLowerCase()}.</p>}
        </div>}
        {guide.step === "answer" && <div className="grid justify-items-start gap-2 text-sm">
          <p>Finance wrote “Leave overdue accounts out of the recurring revenue total for this report.”</p>
          <Button type="button" variant="outline" disabled={busy} onClick={() => run.mutate("suggest_answer")}>Suggest an answer from the note</Button>
          {guide.suggestion && <p role="status">{guide.suggestion}</p>}
        </div>}
        {guide.answer && index < 3 && <div className="rounded-lg bg-muted p-3 text-sm"><h3 className="mb-2 font-medium">The continued report</h3><MarkdownContent value={guide.answer} /></div>}
        {guide.report && <div className="rounded-lg bg-muted p-3 text-sm"><h3 className="mb-2 font-medium">Weekly routine result</h3><MarkdownContent value={guide.report} /></div>}
        {guide.pause && <div className="flex items-start gap-2 rounded-lg border border-border p-3 text-sm"><CirclePause className="mt-0.5 size-4 shrink-0" aria-hidden="true" />{guide.pause}</div>}
        {busy && <p className="text-sm text-muted-foreground" role="status">DeepORG is working…</p>}
        <div className="flex flex-wrap items-center gap-3">
          {button && <Button type="button" disabled={busy || (guide.step === "send" && !editableQuestion.trim())} onClick={() => run.mutate(guide.step)}>{button}<ArrowRight aria-hidden="true" /></Button>}
          {guide.step === "done" && <Button asChild><Link to="/user/inbox">Review in Inbox <ArrowRight aria-hidden="true" /></Link></Button>}
          {!button && guide.step !== "done" && <Button type="button" variant="outline" onClick={() => state.refetch()}>Check progress</Button>}
          {guide.thread && <Link className="text-sm underline underline-offset-4" to={"/user/agent?thread=" + encodeURIComponent(guide.thread)}>Open conversation</Link>}
          {guide.watch && <Link className="text-sm underline underline-offset-4" to={"/user/watches?watch_id=" + encodeURIComponent(guide.watch)}>Open routine</Link>}
          {guide.report_thread && <Link className="text-sm underline underline-offset-4" to={"/user/agent?thread=" + encodeURIComponent(guide.report_thread)}>Open routine report</Link>}
        </div>
      </section>
    </div>}
    {run.error && <p role="alert" className="text-sm text-destructive">{errorText(run.error, "Couldn’t complete the walkthrough step.")}</p>}
  </div>;
}
