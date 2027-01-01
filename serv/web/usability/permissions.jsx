import React from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import AccountAccess from "@/components/Layout/AccountAccess";
import MyAccess from "@/components/Layout/MyAccess";
import BotAccess from "@/pages/BotAccess";
import { PermissionReview } from "@/components/PermissionReview";
import { ApprovalCard } from "@/components/ApprovalCard";
import { setActiveAccount } from "@/services/accounts";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import "@/index.css";

import { score, tasksFor } from "./tasks.mjs";

const sampleReport = "a1b7d93f".repeat(8);
function PracticePanel({ task, facts }) {
  if (task.title === "Check a bot") return <BotAccess account="17" identityKey="sample"
    bots={[{ id: "artifact:d15", name: "Dispatch" }]} onManage={() => window.alert("Editing capabilities is unavailable in the practice account.")} />;
  if (task.title === "Request access") return <PermissionReview review={{
    title: "Review temporary report access",
    draft: { kind: "temporary", report: sampleReport, reviewer: "11", limit: 1 },
    review: "practice",
    effects: [
      { label: "Report ID", text: sampleReport },
      { label: "Recipient", text: "Membership 42" },
      { label: "Limits", text: "One use before the end of this shift." },
      { label: "Access added", text: "Read only, limited to this report. Each open checks access. The recipient’s profile stays the same." },
      { label: "Purpose", text: "Check ticket status during handover." },
      { label: "Approver", text: "admin@example.test (membership 11) decides in their Inbox." },
    ],
  }} />;
  if (task.title === "Decide in Inbox") return <ApprovalCard approval={{
    id: "apr_access_practice", summary: "Review access profile",
    preview: { kind: "permissions", shared_profile: true, effects: [
      { label: "Write eligibility added", text: "Support becomes eligible to write on ops where its data role permits." },
      { label: "People affected", text: "18 current account members." },
      { label: "Standing change", text: "This applies to everyone assigned this profile now and in the future. It has no end date." },
      { label: "Purpose", text: "Let Casey update ticket 42 during this shift." },
    ] },
  }} onDecision={async (decision) => {
    facts.saved = decision === "reject";
    if (!facts.saved) facts.incorrect = true;
    return { status: facts.saved ? "rejected" : "executed" };
  }} />;
  return task.member ? <MyAccess account={{ id: "17", membership_id: "42" }} /> : <AccountAccess account="17" />;
}

function workspace(task, facts) {
  const account = {
    can_manage_ceiling: true, can_define_labels: true, roles: ["user"],
    sources: [{ name: "ops" }, { name: "billing" }],
    policy: { version: "1", assignments: { 42: "support" }, source_ceiling: { ops: true, billing: false }, label_roles: ["user"],
      labels: [{ id: "support", name: "Support", role: "user", sources: { ops: true } },
        { id: "finance", name: "Finance", role: "user", sources: { billing: false } }],
      teams: [{ id: "escalations", name: "Escalations", members: { 42: { review: true } } }] },
    members: task.title === "Invite" ? [] : [{ user_id: "23", membership_id: "42", email: "casey@example.test", role: "member" }],
  };
  const now = () => Math.floor(Date.now() / 1000);
  const scope = { source: "ops", table: "tickets", record: "42", fields: ["status"] };
  const report = { kind: "report", name: "Ticket status", id: "report", revision: 1, state: "active", scope, role: "user", max_hours: 2160 };
  const access = { ...report, id: "temporary", kind: "temporary", issuer_id: "11", recipient_id: "42", used: 0, limit: 5,
    starts_at: now() - 92 * 86400, expires_at: now() + 86400, authority: 1, coverage: "complete", observation: "unused", can_edit: true };
  const fixtures = {
    "Give temporary access": [report], "Follow up": [access],
    Open: [{ ...access, scope: {}, role: "", can_use: true, can_edit: false }],
    Revoke: [{ ...access, kind: "record", name: "Follow ticket", id: "follow", issuer_id: "42", recipient_id: "55" }],
  };
  let rows = fixtures[task.title] || [];
  let preview;
  const json = Response.json.bind(Response);
  function submitted(correct) {
    // A mistaken confirmation is still a miss if the person later fixes it.
    if (!correct) facts.incorrect = true;
    facts.saved = Boolean(correct);
  }
  return async (url, options = {}) => {
    const path = url.replace("/api/v1/accounts/17/", "");
    const c = JSON.parse(options.body || "{}");
    const get = !options.body;
    const fail = () => json({ error: "This action is outside the sample exercise." }, { status: 400 });
    if (task.title === "Check a bot" && get && ["agent/profiles/default/access", "agent/profiles/artifact%3Ad15/access"].includes(path)) {
      const primary = path === "agent/profiles/default/access";
      if (primary) facts.primary = true;
      else facts.dispatch = true;
      facts.saved = facts.primary && facts.dispatch;
      return json({ items: [
        { kind: "builtin", name: "follow_up", target: "all" },
        { kind: "builtin", name: "remember", target: "all", reason: primary ? "" : "memory_off" },
      ] });
    }
    if (path === "access/requests" && options.method === "POST") {
      submitted(task.title === "Request access" && c.review === "practice" && c.draft?.report === sampleReport &&
        c.draft.reviewer === "11" && c.draft.limit === 1 && c.draft.kind === "temporary");
      return json({ id: "apr_access_practice" });
    }
    if (path === "account-access" && get) return json(account);
    if (path === "account-invites" && get) return json({ invites: [] });
    if (path === "account-invites" && options.method === "POST") {
      submitted(task.title === "Invite" && c.email === "casey@example.test" && c.role === "member" && c.label_id === "support" && !c.team_id);
      return json({ email: c.email, link: "https://example.test/invite/sample" });
    }
    if (path === "access/me") return json({ membership_id: "42", account_role: "member", profile: "Support", sources: [{ name: "ops", write_eligible: true }], teams: [] });
    if (path === "access/explain") {
      if (c.id !== "42" || c.table !== "tickets" || c.database !== "ops" || c.action !== "update") return fail();
      if (task.title === "Diagnose") facts.saved = true;
      return json({ reasons: ["row_update_permitted"], fields: ["status"], status: "allowed" });
    }
    if (path === "account-access/preview") {
      const right = { name: "Escalations", review: true };
      return json({ review: "sample", permissions_stopped: { tasks: c.assignments ? 1 : 0, temporary: 0, reports: 0 }, affected_members: 1, changed_profiles: [], retired_profiles: [], members: [{
        user_id: "23", profile_before: "Support", profile_after: c.assignments?.["42"] === "finance" ? "Finance" : "Support",
        ...(c.assignments ? { sources_lost: ["ops"], sources_gained: ["billing"] } : {}),
        ...(c.team_members ? { team_rights_lost: [right] } : { retained_team_rights: [right] }),
      }] });
    }
    if (path === "account-access" && options.method === "PATCH") {
      const edit = c.team_members?.[0];
      submitted(task.title === "Move" && c.review === "sample" && c.assignments?.["42"] === "finance" && edit?.membership_id === "42"
        && edit.team_id === "escalations" && edit.rights?.review === false && !edit.rights.publish && !c.memberships && !c.ceiling && !c.labels && !c.teams && c.team_members.length === 1);
      if (facts.saved) {
        account.policy.version = "2";
        account.policy.assignments["42"] = "finance";
        account.policy.teams[0].members["42"] = {};
      }
      return json({ version: "2" });
    }
    if (path === "account-access?review=standing") {
      if (task.title === "Review") facts.saved = true;
      return json({ usage_days: 90, usage_coverage: "partial", usage: [{ user_id: "23", membership_id: "42", source: "ops", write_eligible: true, read: "2026-12-22",
        activity: [{ actor: "Bot 48b275baad02", via: "schedule", cached: true, read: "2026-12-22" }] }] });
    }
    if (path.endsWith("/grants") && get) return json({ membership_id: task.member ? "42" : "11", can_issue: !task.member, grants: rows });
    if (path === "access/grants/use" && task.title === "Open" && c.action === "open" && c.id === "temporary") {
      facts.saved = true;
      rows = [{ ...rows[0], used: 1, last_used: now(), observation: "claimed" }];
      return json({ data: { status: "Pending" }, grant: rows[0] });
    }
    if (path.endsWith("/grants/preview")) {
      const grant = c.action === "delegate" ? { ...access, ...c, issuer_id: "42", kind: "record", recipient_id: "55" }
        : c.action === "issue" ? { ...access, ...c } : { ...rows[0], decision: c.decision };
      preview = { grant, command: c, hour: Math.abs(c.expires_at - now() - 3600) <= 2 };
      return json({ grant, review: "sample" });
    }
    if (path.endsWith("/grants") && preview && c.review === "sample" && c.request_id === preview.command.request_id) {
      const b = c.scope;
      submitted({
        Delegate: c.action === "delegate" && c.recipient_id === "alex@example.test" && c.limit === 2 && preview.hour && !c.trigger
          && b?.source === "ops" && b.table === "tickets" && b.record === "42" && b.fields.join(",") === "status" && !b.to,
        "Give temporary access": c.action === "issue" && c.report_id === "report" && c.recipient_id === "42" && c.limit === 1 && preview.hour,
        Revoke: c.action === "revoke" && c.id === "follow",
        "Follow up": c.action === "review" && c.decision?.choice === "ask" && c.id === "temporary" && c.decision.reason.trim(),
      }[task.title]);
      if (c.action === "revoke") rows = [{ ...preview.grant, revoked: true, state: "revoked" }];
      else rows = [{ ...preview.grant, starts_at: c.expires_at ? now() : access.starts_at, observation: c.expires_at ? "insufficient" : "unused" }];
      return json({ grant: rows[0] });
    }
    return fail();
  };
}

function Exercise() {
  const [role, setRole] = React.useState("all");
  const [session] = React.useState(() => crypto.randomUUID());
  const tasks = tasksFor(role);
  const [results, setResults] = React.useState([]);
  const [run, setRun] = React.useState(null);
  const [answer, setAnswer] = React.useState("");
  const [elapsed, setElapsed] = React.useState(0);
  const task = tasks[results.length];
  React.useEffect(() => {
    if (!run) return;
    const id = setInterval(() => setElapsed((performance.now() - run.start) / 1000), 200);
    return () => clearInterval(id);
  }, [run]);
  function start() {
    const facts = {};
    setActiveAccount("17");
    window.fetch = workspace(task, facts);
    setElapsed(0);
    setAnswer("");
    setRun({ facts, client: new QueryClient(), start: performance.now() });
  }
  function finish() {
    setResults([...results, score(task, run.facts, answer, performance.now() - run.start)]);
    setRun(null);
    window.scrollTo(0, 0);
  }
  function save() {
    const report = { version: 2, session, role, task_count: tasks.length, complete: results.length === tasks.length, automated: navigator.webdriver === true,
      screen: window.innerWidth < 768 ? "narrow" : "wide", results };
    const link = document.createElement("a");
    link.href = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: "application/json" }));
    link.download = "access-trial-" + session + ".json";
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }
  const passed = results.filter(r => r.outcome === "pass").length;
  const labels = { pass: "Correct", slow: "Correct, over time", wrong_action: "Wrong action", wrong_answer: "Wrong answer", incomplete: "Incomplete" };
  return <main className="mx-auto grid max-w-xl gap-5 p-4">
    <header className="grid gap-1">
      <p className="text-sm text-muted-foreground">DeepORG · Practice account</p>
      <h1 className="text-xl font-semibold">One minute for access</h1>
      {!run && <p className="text-sm">Each task starts from a fresh sample. Use the console and select Finish when done. Nothing leaves this page. Reloading clears the results.</p>}
    </header>
    {!run && !results.length && <label className="grid gap-2 text-sm font-medium">Practice as
      <Select value={role} onChange={event => setRole(event.target.value)}>
        <option value="all">Both roles</option>
        <option value="member">Member</option>
        <option value="admin">Account admin</option>
      </Select>
    </label>}
    {task && <section className="grid min-w-0 gap-3 rounded-lg border bg-muted p-3">
      <h2 className="font-semibold">{results.length + 1} of {tasks.length} · {task.title}</h2>
      {!run ? <Button className="justify-self-start" onClick={start}>Start task</Button> : <>
        <p>{task.text}</p>
        {task.choices && <label>Your answer<Select value={answer} onChange={(e) => setAnswer(e.target.value)}>
          <option value="">Choose an answer</option>{task.choices.map((s) => <option key={s}>{s}</option>)}
        </Select></label>}
        <div className="flex items-center justify-between">
          <span className="text-sm tabular-nums">{elapsed.toFixed(1)} seconds</span>
          <Button onClick={finish}>Finish</Button>
        </div>
      </>}
    </section>}
    {run ? <div className="min-w-0" onClickCapture={(event) => {
      if (event.target.closest("a")) {
        event.preventDefault();
        window.alert("Links to other pages are unavailable in the practice account.");
      }
    }}><QueryClientProvider client={run.client}><BrowserRouter>
      <PracticePanel task={task} facts={run.facts} />
    </BrowserRouter></QueryClientProvider></div> : results.length > 0 && <section aria-label="Score">
      <h2 className="font-semibold">{passed} of {results.length} correct within one minute</h2>
      <ol>{results.map((r) => <li className="flex justify-between gap-2 border-b py-2 text-sm" key={r.task}>
        <span>{r.task}</span><span className="text-right">{labels[r.outcome]} · {(r.ms / 1000).toFixed(1)} s</span>
      </li>)}</ol>
      <label className="mt-3 grid gap-1 text-sm">Could you explain your last decision? (optional)
        <Select value={results.at(-1).confidence || ""} onChange={event => {
          setResults([...results.slice(0, -1), { ...results.at(-1), confidence: event.target.value }]);
        }}>
          <option value="">Skip</option>
          <option value="yes">Yes</option>
          <option value="unsure">I was unsure</option>
          <option value="guess">I was guessing</option>
        </Select>
      </label>
      <p className="my-3 text-sm text-muted-foreground">Saved files include only the practice role, screen size group, session ID, automation flag, scores and confidence choices. They omit what you typed.</p>
      <Button variant="outline" onClick={save}>{task ? `Save partial results (${results.length} of ${tasks.length})` : "Save results"}</Button>
    </section>}
  </main>;
}
createRoot(document.getElementById("root")).render(<Exercise />);
