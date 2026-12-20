import React from "react";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { writeOperatorIdentity } from "@/services/identity";
import AgentChat, { AgentDisabledAlert, AgentInspector, AnswerFeedback, groupActionsByDelegate, groupThreadsByAgent, ResponseSummaryBadges, starterPrompts, ThinkingMessage, ThreadList } from "./AgentChat";
import { ApprovalCard } from "@/components/ApprovalCard";
import { ConsoleProvider } from "@/components/Layout/console-context";

afterEach(() => {
  cleanup();
  delete global.fetch;
});

const profiles = [
  { id: "agent_profile:fin", name: "Finance", mine: true },
  { id: "agent_profile:ops", name: "Ops", mine: false },
];

const threads = [
  { id: "th_1", title: "Revenue question", profile: "" },
  { id: "th_home_fin", title: "Finance", profile: "agent_profile:fin", unread: true },
  { id: "th_2", title: "Hidden agent chat", profile: "agent_profile:gone" },
];

describe("agent thread sidebar", () => {
  it("groups threads under their agent and keeps unknown profiles with plain chats", () => {
    const groups = groupThreadsByAgent(threads, profiles);
    expect(groups.map((group) => group.profile?.name || "chats")).toEqual(["chats", "Finance", "Ops"]);
    expect(groups[0].threads.map((thread) => thread.id)).toEqual(["th_1", "th_2"]);
    expect(groups[1].threads.map((thread) => thread.id)).toEqual(["th_home_fin"]);
    expect(groups[1].unread).toBe(true);
    expect(groups[2]).toMatchObject({ threads: [], unread: false });
  });

  it("shows an unread dot on the agent and opens its home thread", async () => {
    const user = userEvent.setup();
    const onSelectProfile = vi.fn();
    const onNewAgent = vi.fn();
    render(
      <ThreadList threads={threads} profiles={profiles} activeID="" onSelect={vi.fn()} onSelectProfile={onSelectProfile} onNewAgent={onNewAgent} />,
    );
    const agents = screen.getByRole("region", { name: "Agents" });
    const finance = within(agents).getByRole("button", { name: /Finance/ });
    expect(within(finance).getByLabelText("Unread")).toBeInTheDocument();
    expect(within(within(agents).getByRole("button", { name: /Ops/ })).queryByLabelText("Unread")).toBeNull();

    await user.click(finance);
    expect(onSelectProfile).toHaveBeenCalledWith(profiles[0]);
    await user.click(within(agents).getByRole("button", { name: "New agent" }));
    expect(onNewAgent).toHaveBeenCalled();

    const chats = screen.getByRole("region", { name: "Chats" });
    expect(within(chats).getByText("Revenue question")).toBeInTheDocument();
    expect(within(chats).queryByLabelText("Unread")).toBeNull();
  });
});

describe("routine threads", () => {
  const routineThreads = Array.from({ length: 8 }, (_, index) => ({ id: `th_w${index}`, title: `Watch: overdue_${index}`, channel: "watch", unread: index < 2 }));

  it("keeps routine threads out of Chats and folds a long list", async () => {
    const user = userEvent.setup();
    render(
      <ThreadList threads={[{ id: "th_1", title: "Revenue question", channel: "web" }, ...routineThreads]} activeID="th_w6" onSelect={vi.fn()} />,
    );
    const chats = screen.getByRole("region", { name: "Chats" });
    expect(within(chats).queryByText(/overdue_/)).toBeNull();

    const routines = screen.getByRole("region", { name: "From routines" });
    expect(within(routines).getByText("2 unread")).toBeInTheDocument();
    // The prefix only repeats the heading, and the open thread stays in view.
    expect(within(routines).getByText("overdue_0")).toBeInTheDocument();
    expect(within(routines).getByText("overdue_6")).toBeInTheDocument();
    expect(within(routines).queryByText("overdue_5")).toBeNull();

    await user.click(within(routines).getByRole("button", { name: "Show 3 more" }));
    expect(within(routines).getByText("overdue_5")).toBeInTheDocument();
  });
});

// Three questions run at once, so their events arrive interleaved: the lead's
// ask_graphjin record (running, then done/error) and each worker's own actions.
const questions = ["Revenue last month?", "Top customer by orders?", "Open support tickets?"];
const lead = (delegate, status, extra = {}) => ({ index: delegate, source: "lead", tool: "ask_graphjin", status, delegate, question: questions[delegate - 1], ...extra });
const worker = (delegate, index, tool, args = {}) => ({ index, source: "worker", tool, status: "done", delegate, args });
const interleaved = [
  { index: 1, tool: "query_catalog", status: "done", args: { search: "plan" } },
  lead(2, "running"),
  lead(1, "running"),
  worker(2, 1, "query_catalog", { search: "customers" }),
  lead(3, "running"),
  worker(1, 1, "query_catalog", { search: "orders" }),
  worker(3, 1, "query_catalog", { search: "tickets" }),
  worker(1, 2, "execute_graphql"),
  lead(1, "done"),
  worker(2, 2, "execute_graphql"),
  lead(3, "error", { error: "worker timed out" }),
];

describe("delegated questions", () => {
  it("groups interleaved actions under their question, ordered by delegate", () => {
    const entries = groupActionsByDelegate(interleaved);
    expect(entries.map((entry) => entry.kind)).toEqual(["action", "question", "question", "question"]);
    const [, first, second, third] = entries;
    expect([first, second, third].map((entry) => [entry.delegate, entry.question, entry.status])).toEqual([
      [1, questions[0], "done"],
      [2, questions[1], "running"],
      [3, questions[2], "error"],
    ]);
    expect(first.actions.map((action) => action.tool)).toEqual(["query_catalog", "execute_graphql"]);
    expect(second.actions.map((action) => action.args.search ?? action.tool)).toEqual(["customers", "execute_graphql"]);
    expect(third.actions).toHaveLength(1);
    expect(third.error).toBe("worker timed out");
  });

  it("leaves a plain run's actions as one entry each", () => {
    const actions = [
      { index: 1, tool: "query_catalog", status: "done" },
      { index: 2, tool: "execute_graphql", status: "error" },
    ];
    expect(groupActionsByDelegate(actions)).toEqual(actions.map((action) => ({ kind: "action", action })));
  });

  it("renders one live row per question with its worker actions folded underneath", () => {
    render(<ThinkingMessage actions={interleaved} />);
    const rows = questions.map((question) => screen.getByText(question).closest("li"));
    expect(rows[0].compareDocumentPosition(rows[1]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(rows[1].compareDocumentPosition(rows[2]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    expect(within(rows[0]).getByRole("img", { name: "Done" })).toBeInTheDocument();
    expect(within(rows[0]).getByText("query_catalog(search=orders)")).toBeInTheDocument();
    expect(within(rows[0]).getByText("execute_graphql")).toBeInTheDocument();
    expect(within(rows[1]).getByRole("img", { name: "Running" })).toBeInTheDocument();
    expect(within(rows[1]).getByText("query_catalog(search=customers)")).toBeInTheDocument();
    expect(within(rows[1]).queryByText("query_catalog(search=orders)")).toBeNull();
    expect(within(rows[2]).getByRole("img", { name: "Failed" })).toBeInTheDocument();
    expect(within(rows[2]).getByText("worker timed out")).toBeInTheDocument();
    // The lead's own ask_graphjin records become the question rows, not trail lines.
    expect(screen.queryByText(/ask_graphjin/)).toBeNull();
    expect(screen.getByText("query_catalog(search=plan)")).toBeInTheDocument();
  });

  it("renders a plain run's trail unchanged", () => {
    render(<ThinkingMessage actions={[{ index: 1, tool: "query_catalog", status: "done", args: { id: "table:db.orders" } }, { index: 2, tool: "execute_graphql", status: "done" }]} />);
    const items = screen.getAllByRole("listitem");
    expect(items.map((item) => item.textContent)).toEqual(["query_catalog(id=table:db.orders)", "execute_graphql"]);
    expect(screen.queryByRole("img", { name: /Running|Done|Failed/ })).toBeNull();
  });

  it("summarizes a lead response as questions and actions and opens the Questions tab", async () => {
    const user = userEvent.setup();
    const onInspect = vi.fn();
    const response = {
      answer: "Revenue grew.",
      actions: interleaved.filter((action) => action.status !== "running"),
      data: {
        delegations: questions.map((question, index) => ({ question, status: index === 2 ? "error" : "answered", answer: `Answer ${index + 1}`, data: { n: index } })),
      },
    };
    render(<ResponseSummaryBadges response={response} onInspect={onInspect} />);
    await user.click(screen.getByRole("button", { name: "3 questions · 6 actions" }));
    expect(onInspect).toHaveBeenCalledWith(expect.objectContaining({ tab: "questions" }));
    cleanup();

    render(<AgentInspector inspection={{ response, tab: "questions" }} onClose={vi.fn()} />);
    const tabs = screen.getAllByRole("tab").map((tab) => tab.textContent);
    expect(tabs[1]).toMatch(/^Questions/);
    expect(screen.getByText("Answer 2")).toBeInTheDocument();
    expect(screen.getByText(/"n": 2/)).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: /Actions/ }));
    const groups = questions.map((question) => screen.getByText(question).closest("li"));
    expect(within(groups[0]).getAllByText(/query_catalog|execute_graphql/)).toHaveLength(2);
    expect(within(groups[2]).getByText("error")).toBeInTheDocument();
  });

  it("keeps a response without delegations unchanged", async () => {
    const user = userEvent.setup();
    const onInspect = vi.fn();
    const response = { answer: "ok", data: { rows: 1 }, actions: [{ index: 1, tool: "query_catalog", status: "done" }, { index: 2, tool: "execute_graphql", status: "done" }] };
    render(<ResponseSummaryBadges response={response} onInspect={onInspect} />);
    expect(screen.queryByText(/question/)).toBeNull();
    await user.click(screen.getByRole("button", { name: "2 actions" }));
    expect(onInspect).toHaveBeenCalledWith(expect.objectContaining({ tab: "actions" }));
    cleanup();

    render(<AgentInspector inspection={{ response, tab: "actions" }} onClose={vi.fn()} />);
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["Data1 key", "Actions2 items"]);
    expect(screen.getAllByRole("listitem").map((item) => item.querySelector(".font-mono")?.textContent)).toEqual(["query_catalog", "execute_graphql"]);
  });
});

const heldWrite = {
  id: "apr_1",
  hash: "h1",
  summary: "update 1 row in support_tickets",
  query: 'mutation { support_tickets(where: { id: { eq: 1 } }, update: { status: "closed" }) { id } }',
  preview: { available: true, rows: 1, sample: [{ id: 1, status: "closed" }] },
  expires_at: "2026-11-10T12:00:00Z",
};

function approvalFetch(statusOnLoad, statusAfter) {
  const calls = [];
  global.fetch = vi.fn(async (url, options = {}) => {
    calls.push({ url, method: options.method || "GET", body: options.body ? JSON.parse(options.body) : null });
    const status = options.method === "POST" ? statusAfter : statusOnLoad;
    return new Response(JSON.stringify({ id: "apr_1", status }), { status: 200, headers: { "Content-Type": "application/json" } });
  });
  return calls;
}

describe("approval card", () => {
  it("shows the held write and approves exactly that proposal", async () => {
    const user = userEvent.setup();
    const calls = approvalFetch("pending", "executed");
    const onDecided = vi.fn();
    render(<ApprovalCard approval={heldWrite} onDecided={onDecided} />);
    const card = screen.getByRole("region", { name: "Change awaiting approval" });
    expect(within(card).getByText("update 1 row in support_tickets")).toBeInTheDocument();
    expect(within(card).getByText("A trial run found 1 row this would change.")).toBeInTheDocument();
    expect(within(card).getByText(heldWrite.query)).toBeInTheDocument();

    await user.click(within(card).getByRole("button", { name: "Approve" }));
    const decision = calls.find((call) => call.method === "POST");
    expect(decision.url).toBe("/api/v1/agent/approvals/apr_1");
    expect(decision.body).toEqual({ decision: "approve", hash: "h1" });
    expect(await within(card).findByText("Approved and applied.")).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Approve" })).toBeNull();
    expect(onDecided).toHaveBeenCalled();
  });

  it("shows a held configuration change as what would change, not a trial run", () => {
    approvalFetch("pending", "pending");
    const configChange = {
      id: "apr_2",
      hash: "h2",
      summary: "change the configuration: blocklist",
      query: 'mutation { gj_config(id: "current", update: {"blocklist":["users.name"]}) { id } }',
      preview: { available: true, kind: "config", change_summary: ["added to blocklist: users.name"] },
    };
    render(<ApprovalCard approval={configChange} />);
    const card = screen.getByRole("region", { name: "Change awaiting approval" });
    expect(within(card).getByText("A configuration change, checked but not applied. Only an admin can approve it.")).toBeInTheDocument();
    expect(within(card).getByText("added to blocklist: users.name")).toBeInTheDocument();
    expect(within(card).queryByText(/trial run/)).toBeNull();
  });

  it("offers no decision for an approval that was already decided", async () => {
    approvalFetch("rejected", "rejected");
    render(<ApprovalCard approval={heldWrite} />);
    const card = screen.getByRole("region", { name: "Change awaiting approval" });
    expect(await within(card).findByText("Rejected. Nothing was changed.")).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Approve" })).toBeNull();
  });
});

describe("answer feedback", () => {
  it("marks an answer helpful in one click", async () => {
    const user = userEvent.setup();
    const onRate = vi.fn(async () => {});
    render(<AnswerFeedback messageID="th_1-00000002" onRate={onRate} />);
    await user.click(screen.getByRole("button", { name: "Helpful" }));
    expect(onRate).toHaveBeenCalledWith("th_1-00000002", "up", "");
  });

  it("asks what the right answer is before marking one wrong", async () => {
    const user = userEvent.setup();
    const onRate = vi.fn(async () => {});
    render(<AnswerFeedback messageID="th_1-00000002" onRate={onRate} />);
    await user.click(screen.getByRole("button", { name: "Wrong" }));
    expect(onRate).not.toHaveBeenCalled();
    await user.type(screen.getByRole("textbox", { name: "What should it have said?" }), "It is $1,850.");
    await user.click(screen.getByRole("button", { name: "Send" }));
    expect(onRate).toHaveBeenCalledWith("th_1-00000002", "down", "It is $1,850.");
  });

  it("shows the rating already given", () => {
    render(<AnswerFeedback messageID="th_1-00000002" rating="down" onRate={vi.fn()} />);
    expect(screen.getByText("Marked wrong.")).toBeInTheDocument();
  });
});

describe("streaming reply", () => {
  it("shows the reply as it is written", () => {
    render(<ThinkingMessage actions={[]} text="There are 2 open" />);
    expect(screen.getByLabelText("Reply so far")).toHaveTextContent("There are 2 open");
    expect(screen.getByText("writing")).toBeInTheDocument();
  });
});

describe("first questions", () => {
  it("asks about the connected tables when the server suggests questions", () => {
    const prompts = starterPrompts(["How many accounts are there?", "", "What data can I ask about?"]);
    expect(prompts.map((prompt) => prompt.text)).toEqual(["How many accounts are there?", "What data can I ask about?"]);
  });

  it("falls back to general questions when there are no tables to ask about", () => {
    expect(starterPrompts(undefined).map((prompt) => prompt.text)).toContain("What data can I ask about?");
    expect(starterPrompts([]).length).toBeGreaterThan(0);
  });
});

describe("the agent is off", () => {
  const status = { enabled: true, api_key_configured: false, api_key_env: "DEEPORG_MODEL_KEY" };
  const renderAlert = (bootstrap) => render(
    <ConsoleProvider value={{ bootstrap, isLoading: false, error: null }}>
      <AgentDisabledAlert status={status} />
    </ConsoleProvider>
  );

  it("offers the model step to an admin on a server set up from the setup page", () => {
    renderAlert({ identity: { role: "admin" }, setup: { needs_model: true } });
    expect(screen.getByText("The agent has no model yet")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Choose a model" })).toBeInTheDocument();
    // A newcomer is never told to set an environment variable.
    expect(screen.queryByText(/environment/)).not.toBeInTheDocument();
    expect(screen.queryByText("DEEPORG_MODEL_KEY")).not.toBeInTheDocument();
  });

  it("sends anyone else to their admin", () => {
    renderAlert({ identity: { role: "user" }, setup: { needs_model: true } });
    expect(screen.getByText("Ask your admin to choose one.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Choose a model" })).not.toBeInTheDocument();
  });

  it("names the variable on a server run from config files", () => {
    renderAlert({ identity: { role: "admin" } });
    expect(screen.getByText("Agent key is missing")).toBeInTheDocument();
    expect(screen.getByText("DEEPORG_MODEL_KEY")).toBeInTheDocument();
  });
});

describe("personal metric corrections", () => {
  it("saves a personal calculation independently of feedback, then undoes it", async () => {
    const user = userEvent.setup();
    const onRate = vi.fn();
    const onMetric = vi.fn().mockResolvedValueOnce({ id: "rev1", name: "MRR", value: "$14,600.00", calculation: "sum of mrr_cents" }).mockResolvedValueOnce({ undone: true });
    render(<AnswerFeedback messageID="m1" onRate={onRate} onMetric={onMetric} />);
    await user.click(screen.getByRole("button", { name: "Wrong" }));
    await user.type(screen.getByRole("textbox"), "We only count active subscriptions");
    await user.click(screen.getByRole("button", { name: "Remember for me" }));
    expect(onMetric).toHaveBeenCalledWith({ action: "learn", message_id: "m1", correction: "We only count active subscriptions" });
    expect(screen.getByRole("status")).toHaveTextContent("$14,600.00");
    await user.click(screen.getByRole("button", { name: "Undo" }));
    expect(onMetric).toHaveBeenLastCalledWith({ action: "undo", id: "rev1" });
    expect(screen.getByRole("status")).toHaveTextContent("undone");
    expect(onRate).not.toHaveBeenCalled();
  });

  it("leaves a failed correction editable", async () => {
    const user = userEvent.setup();
    render(<AnswerFeedback messageID="m1" onRate={vi.fn()} onMetric={vi.fn().mockRejectedValue(new Error("Specify a calculation"))} />);
    await user.click(screen.getByRole("button", { name: "Wrong" }));
    await user.type(screen.getByRole("textbox"), "123");
    await user.click(screen.getByRole("button", { name: "Remember for me" }));
    expect(screen.getByText("Specify a calculation")).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("123");
  });
});

it("requires an explicit send to file feedback and never undoes an unchanged rule", async () => {
  const user = userEvent.setup();
  const onRate = vi.fn();
  const onMetric = vi.fn().mockResolvedValue({ id: "r1", name: "MRR", value: "$14,600.00", unchanged: true });
  render(<AnswerFeedback messageID="m1" onRate={onRate} onMetric={onMetric} />);
  await user.click(screen.getByRole("button", { name: "Wrong" }));
  await user.type(screen.getByRole("textbox"), "For MRR, use only active subscriptions");
  await user.click(screen.getByRole("button", { name: "Remember for me" }));
  expect(await screen.findByText("Already saved.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  expect(onRate).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Wrong" }));
  await user.click(screen.getByRole("button", { name: "Send feedback" }));
  expect(onRate).toHaveBeenCalledWith("m1", "down", "");
});

it("drops personal answers and unsent corrections on an account change", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const identity = { userId: "alice", role: "user", accountId: "finance" };
  const thread = { id: "th_1", channel: "web", owner_ref: "alice", title: "Revenue" };
  const message = { id: "a_1", role: "assistant", content: "Private MRR calculation", status: "answered" };
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url === "/api/v1/agent/status") {
      return Response.json({ ready: true, threads_enabled: true, personal_metrics_writable: true });
    }
    const mine = options.headers["X-Account-ID"] === "finance";
    return Response.json({ data: { gj_thread: mine ? [thread] : [], gj_thread_message: mine ? [message] : [] } });
  });
  try {
    writeOperatorIdentity(identity);
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent?thread=th_1"]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByText(message.content)).toBeInTheDocument();
    await user.type(screen.getByPlaceholderText("Ask a question"), "For MRR, use only active subscriptions.");
    act(() => writeOperatorIdentity({ ...identity, accountId: "sales" }));
    const composer = await screen.findByPlaceholderText("Ask a question");
    expect(screen.queryByText(message.content)).toBeNull();
    expect(composer).toHaveValue("");
  } finally {
    cleanup();
    client.clear();
    localStorage.clear();
    vi.unstubAllGlobals();
  }
});
