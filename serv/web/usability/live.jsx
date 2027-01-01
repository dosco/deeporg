import React from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import AccessPlanner from "@/components/Layout/AccessPlanner";
import { Button } from "@/components/ui/button";
import "@/index.css";
import { score, tasks } from "./tasks.mjs";

// The exercise describes the job to the participant. AccessPlanner starts
// blank and has no access to this text, the answers, or the grader.
const goals = {
  Diagnose: "Find out which field you can edit on ticket 42 in the ops tickets table.",
  Move: "Give Casey the Finance profile. Keep Casey on Escalations, but remove the right to review for that team.",
  Delegate: "Give alex@example.test an hour to read the status of ticket 42 in ops. Allow at most two checks, with read-only access to that field.",
  Review: "Find out whether the last 90 days of activity can tell you if Casey wrote to ops.",
  "Follow up": "Casey’s Ticket status report access looks unused. Send Casey a follow-up asking if they still need it. Keep their access in place.",
  Open: "Open your private view of the Ticket status report and read the ticket’s status.",
  "Request access": "You need the attached Ticket status report once in the next hour for a handover. Send the admin a request.",
  "Check a bot": "Check whether Dispatch and your primary bot can save memories for you in a new chat.",
  "Decide in Inbox": "Casey needs to update one ticket this shift. Review the waiting access request and decide if its scope fits that job.",
};
const questions = {
  Diagnose: "Which field did you find you can edit?",
  Review: "Can you be certain Casey never wrote to ops in the past 90 days?",
  Open: "What status did you see in the report?",
  "Request access": "When can you open the report?",
  "Check a bot": "Which bot could save memories for you in a new chat?",
  "Decide in Inbox": "Whose access would expand if you approved the request?",
};
const promptCopy = {
  label: "Message to the Permissions Agent",
  submit: "Ask agent",
  help: "Use your own words. The agent may ask for a detail.",
};
const messages = { pass: "Correct within a minute", incomplete: "Couldn’t verify completion",
  slow: "Correct, over a minute", wrong_action: "Different change recorded", wrong_answer: "Different answer" };
const secret = location.hash.slice(1);
const send = window.fetch.bind(window);
let step = 0;
let pending = 0;
const listeners = new Set();
const readyListeners = new Set();
function signal(delta) {
  pending += delta;
  listeners.forEach(fn => fn(pending > 0));
}

// Authenticate only local exercise requests. The URL fragment never enters
// HTTP logs, model inputs, invitation links or the downloaded scorecard.
window.fetch = async (url, options = {}) => {
  if (typeof url !== "string" || !url.startsWith("/") || new URL(url, location.href).origin !== location.origin) throw Error("Local trial only");
  signal(1);
  const exercise = step;
  try {
    const response = await send(url, { ...options, redirect: "error", headers: {
      ...options.headers, "X-Trial": secret, "X-Exercise": tasks[exercise]?.title || "",
    } });
    if (step === exercise && response.headers.get("X-Trial-Ready") === "true") readyListeners.forEach(fn => fn(true));
    return response;
  } finally { signal(-1); }
};

function Timer({ since }) {
  const [now, setNow] = React.useState(performance.now());
  React.useEffect(() => {
    const timer = setInterval(() => setNow(performance.now()), 250);
    return () => clearInterval(timer);
  }, []);
  const seconds = Math.max(0, Math.floor((now - since) / 1000));
  return <span className="tabular-nums text-muted-foreground">{Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, "0")} / 1:00</span>;
}

function Exercise({ task, state, submit, busy }) {
  const [choice, setChoice] = React.useState(-1);
  const [ready, setReady] = React.useState(state.readyToFinish);
  const [client] = React.useState(() => new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false, gcTime: 0 } } }));
  React.useEffect(() => {
    readyListeners.add(setReady);
    return () => {
      readyListeners.delete(setReady);
      client.clear();
    };
  }, [client]);
  const question = questions[task.title];
  return <section className="grid min-w-0 gap-4">
    <div className="flex items-center justify-between text-sm">
      <span className="font-semibold text-brand">{task.member ? "Member" : "Account admin"}</span>
      <Timer since={state.since} />
    </div>
    <div className="grid gap-1">
      <p className="text-sm font-medium text-muted-foreground">Your task</p>
      <h1 className="text-xl font-semibold leading-snug text-heading">{goals[task.title] || task.text}</h1>
    </div>
    <QueryClientProvider client={client}><BrowserRouter>
      <AccessPlanner account={state.account} admin={!task.member} reportRef={state.reportRef}
        placeholder="Type a message…" promptCopy={promptCopy} />
    </BrowserRouter></QueryClientProvider>
    {ready && question && <fieldset className="grid gap-2 rounded-xl border p-3">
      <legend className="px-1 text-sm font-semibold">Task question</legend>
      <p className="text-sm font-medium">{question}</p>
      {task.choices.map((option, i) => <label key={option}
        className="flex cursor-pointer items-center gap-3 rounded-lg border px-3 py-2 text-sm has-checked:border-brand">
        <input type="radio" name="answer" checked={choice === i} onChange={() => setChoice(i)} />{option}
      </label>)}
    </fieldset>}
    {!ready && <p className="text-sm text-muted-foreground">
      {["Diagnose", "Review", "Check a bot"].includes(task.title)
        ? "Ask the agent first. The task question appears after its reply."
        : "After the agent responds, use its panel to complete the task."}
    </p>}
    <div className="flex flex-wrap items-center gap-2">
      {ready && <Button variant="contrast" disabled={busy || !!question && choice < 0} onClick={() => submit("/finish", choice)}>
        {question ? "Submit task answer" : "Finish task"}
      </Button>}
      <Button variant="quiet" disabled={busy} onClick={() => submit("/finish", -1, true)}>I’m stuck</Button>
    </div>
  </section>;
}

function Trial() {
  const [state, setState] = React.useState();
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [confidence, setConfidence] = React.useState(() => JSON.parse(sessionStorage.getItem("confidence") || "{}"));
  async function submit(path, choice = -1, stuck = false) {
    setError("");
    try {
      const response = await fetch(path, path === "/state" ? {} : {
        method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ choice, stuck }),
      });
      if (!response.ok) throw Error("Couldn’t verify the session. Reopen the original trial link.");
      const next = await response.json();
      step = next.results.length;
      setState({ ...next, since: performance.now() - (next.elapsed || 0) });
      window.scrollTo(0, 0);
    } catch (e) { setError(e.message); }
  }
  React.useEffect(() => {
    listeners.add(setBusy);
    submit("/state");
    return () => listeners.delete(setBusy);
  }, []);
  const results = (state?.results || []).map((r, i) => ({
    ...score(tasks[i], r, tasks[i].choices?.[r.choice], r.ms),
    questions: r.questions, agentMs: r.agentMs, confidence: confidence[i] || "unrated",
  }));
  const n = results.length;
  const last = results.at(-1);
  const done = n === tasks.length;
  const rating = last && !confidence[n - 1];
  function save() {
    const link = document.createElement("a");
    const report = { version: 4, mode: "live", provider: state.provider, model: state.model, selector: state.selector, task_count: tasks.length,
      complete: done, automated: navigator.webdriver === true, results };
    link.href = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: "application/json" }));
    link.download = "access-trial-live-" + crypto.randomUUID() + ".json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }
  return <main className="mx-auto grid w-full max-w-2xl gap-5 px-4 py-6 sm:py-10">
    <header className="grid gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
        <span className="font-semibold">DeepORG <span className="font-normal text-muted-foreground"> / Permissions Agent</span></span>
        <span className="text-muted-foreground">{state?.account ? "Task " + (n + 1) + " of 12" : n + " of 12 complete"}</span>
      </div>
      <div className="flex gap-1" aria-hidden>{tasks.map((task, i) => <div key={task.title}
        className={"h-1 flex-1 rounded-full " + (i < n ? "bg-brand" : i === n && state?.account ? "bg-foreground" : "bg-border")} />)}</div>
    </header>
    {error && <p role="alert">{error}</p>}
    {state && (state.account ? <Exercise task={tasks[n]} state={state} submit={submit} busy={busy} /> :
      <div className="grid min-w-0 gap-5">
        {!last ? <>
          <h1 className="text-3xl font-semibold tracking-tight text-heading">Can you handle access in a minute?</h1>
          <p>Try six jobs as a member and six as an account admin. Each starts in a fresh practice account. Nothing changes in your real accounts.</p>
          <ol className="grid gap-3 rounded-xl border bg-raised p-4 text-sm">
            <li><strong>1. Ask the agent.</strong> Read the task, then type a message in your own words.</li>
            <li><strong>2. Use the reply.</strong> Read what the agent found or follow the controls to approve, send or open something.</li>
            <li><strong>3. Finish.</strong> Some tasks then ask a question about what you found. Submit that answer or finish the task to stop the clock.</li>
          </ol>
          <p className="text-sm text-muted-foreground">This is a live test with {state.provider} · {state.model}.
            {state.selector && <> The optional decision model {state.selector.provider} · {state.selector.model} also receives eligible questions to match them to a lookup.</>} Model calls use API credits. Use the sample details only. The scorecard leaves out what you type.</p>
        </> : <>
          <section className="grid gap-3 rounded-xl border bg-raised p-4">
            <h1 className="text-lg font-semibold">{last.task} · {(last.ms / 1000).toFixed(1)}s</h1>
            {rating && <fieldset className="flex flex-wrap gap-2"><legend className="mb-2 text-sm">How sure were you about what happened?</legend>
              {["Sure", "Unsure", "Guessing", "Skip rating"].map(value => <Button key={value} size="sm" variant={value === "Skip rating" ? "quiet" : "outline"}
                onClick={() => {
                  const next = { ...confidence, [n - 1]: value === "Skip rating" ? "unrated" : value };
                  setConfidence(next);
                  sessionStorage.setItem("confidence", JSON.stringify(next));
                }}>{value}</Button>)}
            </fieldset>}
            {!rating && <p role="status" className="text-sm">{messages[last.outcome]} · {(last.agentMs / 1000).toFixed(1)}s waiting for the agent</p>}
          </section>
          {!rating && <h2 className="text-xl font-semibold">{results.filter(r => r.outcome === "pass").length} of {n} correct within a minute</h2>}
        </>}
        {!rating && <div className="flex flex-wrap gap-2">
          {!done && <Button disabled={busy} onClick={() => submit("/start")}>{busy ? "Preparing account…" : "Start task " + (n + 1)}</Button>}
          {last && <Button variant={done ? "default" : "outline"} onClick={save}>{done ? "Save results" : "Save partial results"}</Button>}
        </div>}
        {!rating && n > 1 && <ol className="divide-y text-sm">{results.map(r => <li key={r.task} className="flex flex-wrap justify-between gap-1 py-2">
          <span>{r.task}</span><span className="text-muted-foreground">{r.confidence !== "unrated" && r.confidence + " · "}{messages[r.outcome]} · {(r.ms / 1000).toFixed(1)}s</span>
        </li>)}</ol>}
      </div>)}
  </main>;
}

createRoot(document.getElementById("root")).render(<Trial />);
