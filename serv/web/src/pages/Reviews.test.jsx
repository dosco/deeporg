import React from "react";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ChatReview, ReviewInbox } from "./Reviews";
import { listReviews } from "../services/agent";
import { ConsoleProvider } from "../components/Layout/console-context";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const proposal = { id: "question_one", route: "Support", question: "Which comes first?", options: ["Severity", "Deadline"] };
const row = {
  id: proposal.id, kind: "question", direction: "incoming", status: "needs_review", detail: proposal,
  version: "v1", actions: ["answer", "claim", "ask_context"], expires_at: "2027-01-01T00:00:00Z",
};

function show(element, respond = () => ({ status: "recorded" })) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, req) => {
    const { variables, query } = JSON.parse(req.body);
    if (query.startsWith("mutation")) commands.push(variables);
    return Response.json({ data: { gj_review: query.startsWith("mutation") ? await respond(variables.input) : [row] } });
  }));
  render(<QueryClientProvider client={client}><MemoryRouter>{element}</MemoryRouter></QueryClientProvider>);
  return commands;
}

it("keeps a team's draft private until the requester chooses the exact saved ranking and sends", async () => {
  const user = userEvent.setup();
  const ranking = { route: "Support", question: "Sort tickets?", options: ["Highest severity", "Earliest deadline"] };
  const commands = show(<ChatReview query={{ data: [] }} routes={["Support"]} proposal={proposal} messageID="a1" rankings={[ranking]} />);
  expect(screen.getByLabelText("Question")).toHaveValue(proposal.question);
  await user.click(screen.getByRole("checkbox", { name: /saved ranking/ }));
  expect(screen.getByLabelText("Question")).toHaveAttribute("readonly");
  expect(commands).toEqual([]);
  await user.click(screen.getByRole("button", { name: "Send question" }));
  expect(commands).toEqual([{ id: proposal.id, input: { ...ranking, target: "ranking", message_id: "a1", action: "send" } }]);
});

it("sends a named review to the selected account and waits for explicit consent", async () => {
  const user = userEvent.setup();
  const account = "71";
  const named = { ...proposal, route: "", choose_teammate: true };
  const commands = show(<ChatReview query={{ data: [] }} routes={[]} proposal={named} messageID="answer1" account={account} />);
  const send = screen.getByRole("button", { name: "Send question" });
  expect(send).toBeDisabled();
  await user.type(screen.getByLabelText("Teammate’s email in this account"), "finance@example.test");
  expect(commands).toHaveLength(0);
  await user.click(send);
  expect(commands).toEqual([{
    id: named.id, input: {
      action: "send", reviewer: "finance@example.test", question: named.question, options: named.options, message_id: "answer1",
    },
  }]);
  expect(fetch.mock.calls[0][0]).toContain("/api/v1/accounts/71/graphql");
});

it("requires an explicit choice and confirmation without showing write approval controls", async () => {
  const user = userEvent.setup();
  const commands = show(<ReviewInbox query={{ data: [row] }} />);
  expect(screen.getByRole("region", { name: "Needs my input" })).toBeVisible();
  expect(screen.queryByText("Approve")).toBeNull();
  const send = screen.getByRole("button", { name: "Send answer" });
  expect(send).toBeDisabled();
  await user.click(screen.getByRole("button", { name: "Deadline" }));
  expect(commands).toHaveLength(0);
  await user.click(send);
  expect(commands).toEqual([{ id: row.id, input: { expected_version: "v1", action: "answer", value: "Deadline" } }]);
});

it("uses one fresh owner mutation to continue and scopes the review query to the original thread", async () => {
  const ready = { ...row, direction: "outgoing", status: "ready", thread_id: "t1", actions: ["continue"] };
  const commands = show(<React.StrictMode><ChatReview query={{ data: [ready] }} routes={["Support"]} proposal={proposal} /></React.StrictMode>);
  await waitFor(() => expect(commands).toHaveLength(1));
  expect(commands).toEqual([{ id: row.id, input: { action: "continue", expected_version: "v1" } }]);
  await listReviews("t1");
  const { query, variables } = JSON.parse(global.fetch.mock.calls.at(-1)[1].body);
  expect(variables).toEqual({ thread: "t1" });
  expect(query).toMatch(/thread_id:\s*\{\s*eq:\s*\$thread\s*\}/);
});

it("shows completed history instead of offering to resend an answered question", async () => {
  const completed = { ...row, direction: "outgoing", status: "completed", actions: [], detail: { ...proposal, answer: "Severity", history: [{ action: "answer", at: "2026-10-20T10:00:00Z" }] } };
  const commands = show(<ChatReview query={{ data: [completed] }} proposal={proposal} routes={["Support"]} />);
  expect(screen.getByText("Completed in chat")).toBeVisible();
  expect(screen.getByText("Review history")).toBeVisible();
  expect(screen.queryByText("Send question")).toBeNull();
  expect(commands).toHaveLength(0);
});

it("keeps a metric endorsement separate from an owner's held configuration change", async () => {
  const user = userEvent.setup();
  const metric = { kind: "metric", id: "m", direction: "incoming", version: "m2", detail: { name: "MRR", team: "Finance", candidates: [{ id: "suggested", calculation: "Active only", contributors: 3 }] } };
  const config = { kind: "configuration", id: "cfg", direction: "incoming", version: "hash", title: "Update settings", detail: { id: "a", preview: { kind: "config", change_summary: ["Add a role"] } } };
  const commands = show(<ReviewInbox query={{ data: [metric, config] }} />);
  expect(screen.getByText("Add a role")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Endorse" }));
  await user.click(screen.getByRole("button", { name: "Reject" }));
  expect(commands).toEqual([
    { id: "m", input: { action: "endorse", expected_version: "m2", target: "suggested" } },
    { id: "cfg", input: { action: "reject", expected_version: "hash" } },
  ]);
});

it("explains recommendations, keeps a manual override and discards stale suggestions after an edit", async () => {
  const user = userEvent.setup();
  const draft = { ...proposal, route: "", reason: "Choose a team.", alternatives: ["Finance", "Support"] };
  const commands = show(<ChatReview query={{ data: [] }} routes={["Support", "Finance"]} proposal={draft} messageID="reply" />,
    () => ({ status: "draft", detail: { ...proposal, reason: "This team handles open tickets." } }));
  const send = screen.getByRole("button", { name: "Send question" });
  expect(send).toBeDisabled();
  expect(screen.getByText(/Possible teams/)).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Suggest a team" }));
  expect(await screen.findByText("This team handles open tickets.")).toBeVisible();
  expect(screen.getByLabelText("Send to")).toHaveValue("Support");
  await user.type(screen.getByLabelText("Question"), " Today");
  expect(screen.queryByText(/handles open tickets/)).toBeNull();
  expect(send).toBeDisabled();
  await user.selectOptions(screen.getByLabelText("Send to"), "Finance");
  await user.clear(screen.getByLabelText("Question"));
  await user.type(screen.getByLabelText("Question"), proposal.question);
  expect(screen.getByLabelText("Send to")).toHaveValue("Finance");
  expect(screen.getByRole("button", { name: "Use Support" })).toBeVisible();
  await user.click(send);
  expect(commands.map(({ input }) => input.action)).toEqual(["recommend", "send"]);
  expect(commands[1].input.route).toBe("Finance");
});

it("keeps private comparisons and notes out of the answer and requires confirmation", async () => {
  const user = userEvent.setup();
  const incoming = { ...row, actions: ["answer", "compare", "match"] };
  const commands = show(<ReviewInbox query={{ data: [incoming] }} />, ({ action }) => ({
    detail: action === "compare" ? { text: "**Two tickets change position.**", source: "tickets" } : { choice: "Deadline" },
  }));
  const send = screen.getByRole("button", { name: "Send answer" });
  await user.click(screen.getByRole("button", { name: "Ask DeepORG to compare" }));
  expect(await screen.findByText("Two tickets change position.")).toBeVisible();
  await user.click(screen.getByText("Match my notes to a choice"));
  await user.type(screen.getByLabelText("Private notes"), "Due soonest");
  await user.click(screen.getByRole("button", { name: "Suggest a choice" }));
  expect(send).toBeDisabled();
  await user.click(await screen.findByRole("button", { name: "Use Deadline" }));
  expect(screen.getByRole("button", { name: "Deadline" })).toHaveAttribute("aria-pressed", "true");
  expect(commands).toHaveLength(2);
  await user.click(send);
  expect(commands.map(({ input }) => input)).toEqual([
    { action: "compare", expected_version: "v1" },
    { action: "match", value: "Due soonest", expected_version: "v1" },
    { action: "answer", value: "Deadline", expected_version: "v1" },
  ]);
});

it("clears private reviewer work when the operator changes on the same request", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const incoming = { ...row, actions: ["answer", "compare", "match"] };
  const tree = (user_ref) => <QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref } } }}><MemoryRouter><ReviewInbox query={{ data: [incoming] }} /></MemoryRouter></ConsoleProvider></QueryClientProvider>;
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data: { gj_review: { detail: { text: "Private analysis" } } } })));
  const view = render(tree("first"));
  try {
    await user.click(screen.getByRole("button", { name: "Ask DeepORG to compare" }));
    expect(await screen.findByText("Private analysis")).toBeVisible();
    await user.click(screen.getByText("Match my notes to a choice"));
    await user.type(screen.getByLabelText("Private notes"), "First reviewer's draft");
    await user.click(screen.getByRole("button", { name: "Deadline" }));
    view.rerender(tree("second"));
    expect(screen.queryByText("Private analysis")).toBeNull();
    expect(screen.getByLabelText("Private notes")).toHaveValue("");
    expect(screen.getByRole("button", { name: "Send answer" })).toBeDisabled();
  } finally {
    client.clear();
  }
});

it("lets the owner inspect and dismiss a private routine draft without sharing it", async () => {
  const user = userEvent.setup();
  const routine = { ...proposal, task_id: "report", watch_id: "daily" };
  const draft = { ...row, direction: "outgoing", status: "draft", thread_id: "t1", actions: ["cancel"], detail: routine };
  const commands = show(<ChatReview query={{ data: [draft] }} routes={["Support"]} proposal={routine} messageID="a1" />);
  expect(screen.getByLabelText("Question")).toHaveValue(routine.question);
  expect(screen.getByRole("link", { name: "Open task" })).toHaveAttribute("href", "/user/tasks?task_id=report");
  expect(screen.getByRole("link", { name: "Open routine" })).toHaveAttribute("href", "/user/watches?watch_id=daily");
  expect(commands).toEqual([]);
  await user.click(screen.getByRole("button", { name: "Dismiss draft" }));
  await waitFor(() => expect(commands).toEqual([{ id: row.id, input: { action: "cancel", expected_version: "v1" } }]));
});

it("shows a repeat firing as a link and continues only once on the original card", async () => {
  const ready = { ...row, direction: "outgoing", status: "ready", thread_id: "t1", actions: ["continue"] };
  const query = { data: [ready] };
  const commands = show(<>
    <ChatReview query={query} routes={["Support"]} proposal={{ ...proposal, watch_id: "daily" }} />
    <ChatReview query={query} routes={["Support"]} proposal={{ ...proposal, watch_id: "daily", linked: true }} />
  </>);
  expect(screen.getByRole("link", { name: /Ready to continue/ })).toHaveAttribute("href", "/user/inbox");
  await waitFor(() => expect(commands).toHaveLength(1));
  expect(screen.queryByLabelText("Question")).not.toBeInTheDocument();
});

it("keeps an unavailable task decision cancellable and out of the send form", () => {
  const stale = { ...row, direction: "outgoing", status: "draft", thread_id: "t1", actions: ["cancel"],
    detail: { ...proposal, task_id: "report", source_unavailable: true } };
  const commands = show(<ReviewInbox query={{ data: [stale] }} />);
  expect(screen.getByRole("heading", { name: /Private drafts/ })).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("work changed");
  expect(screen.queryByRole("button", { name: "Send question" })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Cancel request" })).toBeInTheDocument();
  expect(commands).toEqual([]);
});

it("uses the current server offer and requires a click before granting a single service read", async () => {
  const user = userEvent.setup();
  const waiting = { ...row, direction: "outgoing", actions: ["delegate", "cancel"],
    detail: { ...proposal, watch_id: "w1", background_as: "service", background_offer: "bound-to-this-review" } };
  const commands = show(<ReviewInbox query={{ data: [waiting] }} />);
  expect(screen.getByText(/routine’s service account/)).toBeVisible();
  expect(commands).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "Allow one service read" }));
  expect(commands).toEqual([{ id: row.id, input: { expected_version: "v1", action: "delegate", target: "bound-to-this-review" } }]);
});

it("lets an owner revoke a queued read without cancelling the question", async () => {
  const user = userEvent.setup();
  const queued = { ...row, status: "queued", direction: "outgoing", actions: ["revoke", "cancel"],
    detail: { ...proposal, background_enabled: true, background_as: "owner", answer: "Deadline" } };
  const commands = show(<ChatReview query={{ data: [queued] }} routes={["Support"]} proposal={proposal} />);
  expect(screen.getByText("Queued for background continuation")).toBeVisible();
  expect(commands).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "Turn off background access" }));
  expect(commands).toEqual([{ id: row.id, input: { expected_version: "v1", action: "revoke" } }]);
});

it("keeps an answer manual when the background grant was revoked", async () => {
  const user = userEvent.setup();
  const ready = { ...row, status: "ready", direction: "outgoing", actions: ["continue"],
    detail: { ...proposal, manual_only: true, answer: "Deadline" } };
  const commands = show(<ReviewInbox query={{ data: [ready] }} />);
  expect(screen.getByText(/Background access is off/)).toBeVisible();
  expect(commands).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "Continue in chat" }));
  expect(commands).toEqual([{ id: row.id, input: { expected_version: "v1", action: "continue" } }]);
});

it("shows pinned workflow steps and sends only the draft version from chat", async () => {
  const draft = { ...row, direction: "outgoing", status: "draft", actions: ["send_workflow", "cancel"],
    detail: { ...proposal, workflow: { name: "dunning_review", next: "dunning_resolution",
      receipts: [{ id: "receipt-id", step: "prepare", state: "completed", started_at: "2026-12-10T00:00:00Z" }] } } };
  const commands = show(<ChatReview proposal={{ ...proposal, linked: true }} routes={["Support"]} query={{ data: [draft] }} />);
  const user = userEvent.setup();
  expect(screen.getByRole("region", { name: "Workflow steps" })).toHaveTextContent("dunning_resolution");
  expect(screen.queryByLabelText("Question")).toBeNull();
  await user.click(screen.getByText(/dunning_review · completed/));
  expect(screen.getByText("receipt-id")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Send question" }));
  expect(commands).toEqual([{ id: row.id, input: { action: "send_workflow", expected_version: row.version } }]);
});

it("warns when a standalone workflow changes while the draft is open", () => {
  const stale = { ...row, status: "draft", direction: "outgoing", actions: ["cancel"], detail: {
    ...proposal, source_unavailable: true, workflow: { name: "first", next: "second" } } };
  show(<ReviewInbox query={{ data: [stale] }} />);
  expect(screen.getByRole("alert")).toHaveTextContent("changed or is no longer available");
  expect(screen.queryByText("Send question")).toBeNull();
});

it("explains an uncertain workflow receipt without offering a replay", async () => {
  const failed = { ...row, status: "failed", direction: "outgoing", actions: ["cancel"], detail: { ...proposal,
    workflow: { name: "first", next: "second", receipts: [{ id: "r", step: "resume", state: "running", started_at: "2026-12-10T00:00:00Z" }] } } };
  show(<ReviewInbox query={{ data: [failed] }} />);
  expect(screen.getByRole("alert")).toHaveTextContent("already started");
  expect(screen.queryByText("Continue in chat")).toBeNull();
});

it("limits a knowledge draft to the eligible routes and sends only after confirmation", async () => {
  const user = userEvent.setup();
  const draft = { id: "question_gap", question: "When do we meet?", route: "team:welcome", knowledge: true, knowledge_routes: ["team:welcome"] };
  const commands = show(<ChatReview query={{ data: [] }} routes={["team:welcome", "team:other"]} proposal={draft} messageID="a1" />);
  expect(screen.queryByText("team:other")).toBeNull();
  expect(screen.queryByLabelText(/Answer choices/)).toBeNull();
  expect(commands).toHaveLength(0);
  await user.click(screen.getByRole("button", { name: "Send question" }));
  await waitFor(() => expect(commands[0].input).toMatchObject({ target: "knowledge", route: "team:welcome", question: draft.question, options: [] }));
});

it("leaves an expert answer available for editing before continuing", async () => {
  const answered = { ...row, direction: "outgoing", status: "ready", detail: { knowledge: true, suggest_knowledge: true, answer: "Monday", question: "When?" }, actions: ["continue"] };
  const commands = show(<ChatReview query={{ data: [answered] }} routes={["Support"]} proposal={proposal} messageID="a1" />);
  expect(screen.getByText("Suggest as shared knowledge")).toBeTruthy();
  expect(screen.getByText("Continue in chat")).toBeTruthy();
  expect(commands).toHaveLength(0);
});
it("requires Finance to review the exact private mapping before sharing a result", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const bootstrap = { account_directory: true, identity: { user_ref: "member" }, account: { id: "17" } };
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (url, req = {}) => {
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    const body = JSON.parse(req.body);
    if (url.endsWith("/graphql")) return Response.json({ data: { gj_artifacts: body.variables.kind === "skill"
      ? [{ id: "skill:sales", name: "Sales totals", tier: "approved" }]
      : [{ id: "agent_profile:clerk", tier: "approved", name: "Clerk", skill_ids: ["skill:sales"] }] } });
    commands.push(body);
    return Response.json({ review: "token", summary: "Wait for payment clearance." });
  }));
  const review = { ...row, kind: "blueprint", workspace_id: "17", actions: ["answer", "evaluate"],
    title: "Has payment cleared for dispatch 7001?", detail: { subject: "7001", role: "Finance", reference: true } };
  render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap }}>
    <MemoryRouter><ReviewInbox query={{ data: [review] }} /></MemoryRouter>
  </ConsoleProvider></QueryClientProvider>);
  await user.selectOptions(await screen.findByLabelText(/^Bot for Finance/), "agent_profile:clerk");
  await user.selectOptions(screen.getByLabelText(/^Pinned skill/), "skill:sales");
  const ref = screen.getByLabelText("Private invoice number");
  await user.type(ref, "8111");
  await user.click(screen.getByRole("checkbox"));
  await user.click(screen.getByText("Check evidence"));
  expect(await screen.findByText("Share result")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Edit evidence" }));
  await user.type(screen.getByLabelText("Private invoice number"), "2");
  expect(screen.queryByText("Share result")).toBeNull();
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  await user.click(screen.getByRole("checkbox"));
  await user.click(screen.getByText("Check evidence"));
  await user.click(await screen.findByText("Share result"));
  expect(commands.at(-1)).toEqual({ action: "answer", review: "token", protocol: {
    id: row.id, version: "v1", subject: "7001", profile: "agent_profile:clerk", skill: "skill:sales", reference: "81112", confirmed: true,
  } });
});

it("offers only this dispatch's hold permission after a fresh clearance", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const bootstrap = { account_directory: true, identity: { user_ref: "member" }, account: { id: "17" } };
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (url, req = {}) => {
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    if (url.includes("work=hold")) return Response.json({ grants: [
      { id: "wrong", name: "Different dispatch", subject: "7002", authority: 2 },
      { id: "local", name: "Shipping hold", subject: "7001", authority: 3 },
    ] });
    const body = JSON.parse(req.body);
    commands.push(body);
    return Response.json(body.action === "check" ? { decision: "cleared", summary: "Payment cleared." }
      : { id: "approval", summary: "Review the change in Inbox." });
  }));
  const review = { ...row, kind: "blueprint", direction: "outgoing", workspace_id: "17", actions: ["check", "propose_hold"],
    title: "Has payment cleared for dispatch 7001?", detail: { subject: "7001", role: "Finance" } };
  render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap }}>
    <MemoryRouter><ReviewInbox query={{ data: [review] }} /></MemoryRouter>
  </ConsoleProvider></QueryClientProvider>);
  expect(screen.queryByText("Propose hold")).toBeNull();
  await user.click(screen.getByText("Recheck result"));
  const field = await screen.findByLabelText(/^Hold permission/);
  expect(screen.queryByText(/Different dispatch/)).toBeNull();
  await user.selectOptions(field, "local");
  await user.click(screen.getByText("Propose hold"));
  expect(await screen.findByText("Review the change in Inbox.")).toBeInTheDocument();
  expect(commands.at(-1)).toEqual({ action: "propose_hold", protocol: {
    id: row.id, version: "v1", subject: "7001", grants: [{ id: "local", authority: 3 }],
  } });
});

it("proposes a linked ticket goal from a fresh outgoing verdict", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const bootstrap = { account_directory: true, identity: { user_ref: "member" }, account: { id: "17" } };
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (url, req = {}) => {
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    if (url.includes("work=ticket")) return Response.json({ grants: [
      { id: "priority", name: "Raise priority", subject: "41", authority: 2, field: "priority", expires: 2000000000 },
      { id: "status", name: "Escalate", subject: "41", authority: 3, field: "status", expires: 2000000000 },
    ] });
    const body = JSON.parse(req.body);
    if (url.endsWith("/graphql")) return Response.json({ data: { gj_artifacts: body.variables.kind === "skill"
      ? [{ id: "skill:sales", name: "Sales totals", tier: "approved" }]
      : [{ id: "agent_profile:clerk", tier: "approved", name: "Clerk", skill_ids: ["skill:sales"] }] } });
    commands.push(body);
    return Response.json(body.action === "check" ? { decision: "cleared", summary: "Packing confirmed." }
      : { id: "approval", summary: "Review the change in Inbox." });
  }));
  const review = { ...row, kind: "blueprint", direction: "outgoing", workspace_id: "17", actions: ["check", "propose_escalation"],
    title: "Is packing complete for dispatch 7001?", detail: { subject: "7001", role: "Warehouse" } };
  render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap }}>
    <MemoryRouter><ReviewInbox query={{ data: [review] }} /></MemoryRouter>
  </ConsoleProvider></QueryClientProvider>);
  expect(screen.queryByText("Propose escalation")).toBeNull();
  await user.click(screen.getByText("Recheck result"));
  await user.selectOptions(await screen.findByLabelText(/^Bot for Support/), "agent_profile:clerk");
  await user.selectOptions(screen.getByLabelText(/^Pinned skill/), "skill:sales");
  await user.selectOptions(screen.getByLabelText(/^Priority permission/), "priority");
  await user.selectOptions(screen.getByLabelText(/^Escalation permission/), "status");
  expect(screen.queryByLabelText(/^Open task/)).toBeNull();
  await user.click(screen.getByText("Propose escalation"));
  expect(await screen.findByText("Review the change in Inbox.")).toBeInTheDocument();
  expect(commands.at(-1)).toEqual({ action: "propose_escalation", protocol: {
    id: row.id, version: "v1", subject: "41", profile: "agent_profile:clerk", skill: "skill:sales",
    grants: [{ id: "priority", authority: 2 }, { id: "status", authority: 3 }],
  } });
});

it("requires consent for the exact shared bot revision and leaves the audience on the server", async () => {
  const user = userEvent.setup();
  const request = { ...row, kind: "blueprint_skill", workspace_id: "72", actions: ["approve_publish_skill", "decline_skill"],
    detail: { bot: "Support lead", audience: "Everyone in this account", publisher: true,
      skill: { name: "Triage", content: "Verify changes", passed: true, tests: [{ situation: "Above 10", expected: "review", actual: "review" }] } } };
  const commands = show(<ReviewInbox query={{ data: [request] }} />);
  const publish = screen.getByText("Publish and attach");
  expect(publish).toBeDisabled();
  await user.click(screen.getByText("Review test results"));
  expect(screen.getByText("Ask for approval")).toBeVisible();
  await user.click(screen.getByLabelText(/I approve publishing/));
  expect(commands).toHaveLength(0);
  await user.click(publish);
  expect(commands).toEqual([{ id: row.id, input: { expected_version: row.version, action: "approve_publish_skill" } }]);
  expect(fetch.mock.calls[0][0]).toContain("/api/v1/accounts/72/graphql");
});

it.each([true, false])("links back to the approved Blueprint in the requesting account (chat setup %s)", inChat => {
  const request = { ...row, kind: "blueprint_skill", workspace_id: "72", direction: "outgoing", actions: ["resume_skill", "dismiss_skill"],
    status: "ready", detail: { bot: "Support lead", ...(inChat && { chat_thread: "th_dispatch", chat_seq: 77 }) } };
  show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.getByText("Finish Blueprint setup").getAttribute("href")).toContain(inChat ? "thread=th_dispatch&message_seq=77" : "skill_request=question_one");
  expect(screen.queryByText("Publish and attach")).toBeNull();
});

it.each([
  ["approve_publish_skill", "Approve and publish version 5", /everyone in this account for new assignments/],
  ["approve_skill", "Approve for publication", /A publisher can then release version 5/],
  ["publish_skill", "Publish version 5", /everyone in this account for new assignments/],
])("shows corrections and records %s against the reviewed skill version", async (action, label, effect) => {
  const user = userEvent.setup();
  const test = { situation: "Count reaches 11", expected: "review", actual: "review" };
  const skill = { name: "Queue triage", description: "Review a busy queue.", content: "Ask for approval above 10.", passed: true, tests: [test],
    previous: { revision: 4, content: "Act immediately.", tests: [{ ...test, actual: "execute" }] } };
  const request = { ...row, kind: "blueprint_skill", workspace_id: "72", actions: [action, "decline_skill"],
    detail: { bot: skill.name, revision: 4, owner_approved: action === "publish_skill", audience: "Everyone in this account", skill } };
  const commands = show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.getByText(/skipped a permission check/)).toBeVisible();
  expect(screen.getByText("Act without approval → Ask for approval")).toBeVisible();
  const publish = screen.getByRole("button", { name: label });
  expect(publish).toBeEnabled();
  expect(publish).toHaveAccessibleDescription(effect);
  await user.click(screen.getByText("Compare instructions"));
  expect(screen.getByText("Act immediately.")).toBeVisible();
  expect(commands).toEqual([]);
  await user.click(publish);
  expect(commands).toEqual([{ id: row.id, input: { expected_version: row.version, action } }]);
});

it("keeps a private revision in Skills without asking the owner to publish", async () => {
  const user = userEvent.setup();
  const test = { situation: "Count reaches 11", expected: "review", actual: "review" };
  const skill = { name: "My triage", content: "Ask before changing tickets.", passed: true, tests: [test],
    previous: { revision: 1, content: "Wait.", tests: [{ ...test, actual: "idle" }] } };
  const request = { ...row, kind: "blueprint_skill", actions: ["approve_private_skill", "decline_skill"],
    detail: { bot: skill.name, private: true, revision: 1, skill } };
  const commands = show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.queryByText(/publish/i)).toBeNull();
  const save = screen.getByRole("button", { name: "Save private version 2" });
  expect(save).toHaveAccessibleDescription("Use version 2 for your new assignments.");
  expect(commands).toEqual([]);
  await user.click(save);
  expect(commands).toEqual([{ id: row.id, input: { expected_version: row.version, action: "approve_private_skill" } }]);
});

it("shows scheduled evidence privately before the owner can see the proposal", async () => {
  const user = userEvent.setup();
  const test = { situation: "Opening a case", expected: "notify", actual: "notify" };
  const skill = { name: "Batch monitor", description: "Track late batches.", content: "Notify the owner above five.", passed: true, tests: [test],
    previous: { revision: 2, content: "Count late batches.", tests: [{ ...test, actual: "unclear" }] } };
  const request = { ...row, kind: "blueprint_skill", actions: ["share_skill", "decline_skill"],
    detail: { scheduled: true, revision: 2, bot: skill.name, audience: "Everyone in this account", skill } };
  const commands = show(<ReviewInbox query={{ data: [request] }} />);
  const send = screen.getByRole("button", { name: "Send to skill owner" });
  expect(screen.getByRole("heading", { name: "Batch monitor" })).toBeVisible();
  expect(send).toHaveAccessibleDescription(/Share the proposed instructions, thresholds, policy details and test results/);
  expect(screen.getByText(/scheduled count crossed/)).not.toBeVisible();
  expect(screen.getByText(skill.content)).not.toBeVisible();
  await user.click(screen.getByText("Compare instructions"));
  expect(screen.getByText(skill.content)).toBeVisible();
  expect(screen.getByText(skill.previous.content)).toBeVisible();
  await user.click(screen.getByText("Review test results"));
  expect(screen.getByText(/scheduled count crossed/)).toBeVisible();
  expect(screen.getByText("Unclear → Notify owner")).toBeVisible();
  expect(screen.queryByRole("button", { name: /publish/i })).toBeNull();
  expect(commands).toEqual([]);
  await user.click(send);
  expect(commands).toEqual([{ id: row.id, input: { expected_version: row.version, action: "share_skill" } }]);
});

it.each([
  ["automatic", "Act within policy", /matching installation rule/],
  ["single", "One record, approval required", /approve the record change separately/],
])("explains %s permissions without offering a business decision", async (expected, label, explanation) => {
  const user = userEvent.setup();
  const test = { situation: "Opening a case", expected, actual: expected };
  const skill = { name: "Batch monitor", content: "Check the grant.", passed: true, tests: [test],
    previous: { revision: 2, content: "Act immediately.", tests: [{ ...test, actual: "execute" }] } };
  const request = { ...row, kind: "blueprint_skill", actions: ["approve_publish_skill", "decline_skill"],
    detail: { revision: 2, bot: skill.name, audience: "Everyone in this account", skill } };
  const commands = show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.getByText(explanation)).not.toBeVisible();
  expect(screen.getByText("Act without approval → " + label)).toBeVisible();
  expect(screen.getByRole("button", { name: "Approve and publish version 3" })).toBeEnabled();
  await user.click(screen.getByText("Review test results"));
  expect(screen.getByText(/made no record changes/)).toBeVisible();
  expect(screen.getByText(explanation)).toBeVisible();
  expect(commands).toEqual([]);
});

it("groups failed examples by corrected rule and keeps the full comparison available", async () => {
  const user = userEvent.setup();
  const tests = ["keep", "close"].map(actual => ({ actual, expected: actual, situation: "Synthetic sample " + actual,
    summary: "Close after 2 consecutive checks at 3 or below." }));
  const skill = { name: "Batch monitor", content: "Detailed revised instructions", passed: true, tests,
    previous: { revision: 2, content: "Previous instructions", tests: tests.map(t => ({ ...t, actual: "unclear" })) } };
  const request = { ...row, kind: "blueprint_skill", actions: ["share_skill", "decline_skill"],
    detail: { scheduled: true, revision: 2, bot: skill.name, audience: "Everyone in this account", skill } };
  show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.getByText(tests[0].summary)).toBeVisible();
  expect(screen.getByText(tests[0].situation)).not.toBeVisible();
  expect(screen.getByText(skill.content)).not.toBeVisible();
  const send = screen.getByRole("button", { name: "Send to skill owner" });
  const comparison = screen.getByText("Compare instructions");
  expect(send.compareDocumentPosition(comparison) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  await user.click(screen.getByText("Review test results"));
  expect(screen.getByText(tests[0].situation)).toBeVisible();
  expect(screen.getByText(tests[1].situation)).toBeVisible();
});

it("keeps a published suggestion separate from Blueprint setup", () => {
  const request = { ...row, kind: "blueprint_skill", status: "ready", direction: "outgoing", actions: ["dismiss_skill"],
    detail: { scheduled: true, revision: 2, bot: "Batch monitor" } };
  show(<ReviewInbox query={{ data: [request] }} />);
  expect(screen.getByText(/Published for new assignments/)).toBeVisible();
  expect(screen.queryByText(/finish.*setup/i)).toBeNull();
  expect(screen.getByRole("button", { name: "Dismiss" })).toBeVisible();
});
