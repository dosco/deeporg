import React from "react";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { Link } from "@/app/router";
import { setActiveAccount } from "@/services/accounts";
import AgentChat, { AgentUnavailableAlert, AgentInspector, AnswerFeedback, groupActionsByDelegate, groupThreadsByAgent, ResponseSummaryBadges, starterPrompts, ThinkingMessage, ThreadList } from "./AgentChat";
import { ChatTeamChoices } from "./TeamMetrics";
import { ChatMetricSuggestions } from "./MetricSuggestions";
import { ApprovalCard } from "@/components/ApprovalCard";
import { MarkdownContent } from "@/components/ui/markdown-content";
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
    const onNewBot = vi.fn();
    render(
      <ThreadList threads={threads} profiles={profiles} activeID="" onSelect={vi.fn()} onSelectProfile={onSelectProfile} onNewBot={onNewBot} />,
    );
    const agents = screen.getByRole("region", { name: "Bots" });
    const finance = within(agents).getByRole("button", { name: /Finance/ });
    expect(within(finance).getByLabelText("Unread")).toBeInTheDocument();
    expect(within(within(agents).getByRole("button", { name: /Ops/ })).queryByLabelText("Unread")).toBeNull();

    await user.click(finance);
    expect(onSelectProfile).toHaveBeenCalledWith(profiles[0]);
    await user.click(within(agents).getByRole("button", { name: "New bot" }));
    expect(onNewBot).toHaveBeenCalled();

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

  it("makes only GraphQL fences in an answer editable as local copies", async () => {
    const { container } = render(<MarkdownContent value={'~~~graphql\n{ orders { id } }\n~~~\n\n~~~json\n{}\n~~~'} />);
    expect(await screen.findAllByRole("button", { name: "Edit copy" })).toHaveLength(1);
    expect(container.querySelector("code.query-code").textContent.trim()).toBe("{ orders { id } }");
    expect(screen.getByRole("button", { name: "Copy code" })).toBeInTheDocument();
  });

  it("keeps a local edit through a streaming answer but clears it when access changes", async () => {
    const user = userEvent.setup();
    const answer = (revision, tail = "") => (
      <ConsoleProvider value={{ bootstrap: { account: { id: "71" }, scope: { access_revision: revision } } }}>
        <MarkdownContent value={"~~~graphql\n{ orders { id } }\n~~~\n" + tail} />
      </ConsoleProvider>
    );
    const { rerender } = render(answer("one"));
    await user.click(await screen.findByRole("button", { name: "Edit copy" }));
    const field = await screen.findByLabelText("GraphQL copy");
    fireEvent.change(field, { target: { value: "# draft\n" + field.value } });
    rerender(answer("one", "Next sentence."));
    expect(screen.getByLabelText("GraphQL copy").value).toContain("# draft");
    rerender(answer("two", "Next sentence."));
    expect(screen.queryByLabelText("GraphQL copy")).toBeNull();
    expect(screen.getByRole("button", { name: "Edit copy" })).toBeInTheDocument();
  });

  it("shows GraphQL separately from variables and edits only a disposable copy", async () => {
    const user = userEvent.setup();
    const query = "query Read { orders { id } }";
    const args = { query, variables: { limit: 12 } };
    const response = { actions: [{ tool: "execute_graphql", args }] };
    global.fetch = vi.fn();
    const { container } = render(<AgentInspector inspection={{ response, tab: "actions" }} onClose={vi.fn()} />);
    expect(container.querySelector("code.query-code").textContent).toBe(query);
    expect(screen.getByText(/"limit": 12/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit copy" }));
    expect(await screen.findByLabelText("GraphQL copy")).toHaveValue(query);
    await user.click(screen.getByRole("button", { name: "Discard copy" }));
    expect(container.querySelector("code.query-code").textContent).toBe(query);
    expect(global.fetch).not.toHaveBeenCalled();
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
    expect(card.querySelector("code").textContent).toBe(heldWrite.query);
    expect(within(card).queryByRole("button", { name: "Edit copy" })).toBeNull();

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
  it("shows setup once in an empty chat and removes unavailable actions", async () => {
    const client = new QueryClient();
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
    global.fetch = vi.fn(async () => Response.json({ ...status, ready: false, starters: ["Show accounts"] }));
    try {
      render(
        <QueryClientProvider client={client}>
          <ConsoleProvider value={{ bootstrap: { identity: { role: "admin" }, setup: { needs_model: true } } }}>
            <MemoryRouter initialEntries={["/user/agent"]}><AgentChat /></MemoryRouter>
          </ConsoleProvider>
        </QueryClientProvider>
      );
      expect(await screen.findByRole("button", { name: "Choose a model" })).toBeInTheDocument();
      expect(screen.queryByRole("textbox", { name: "Ask a question" })).toBeNull();
      expect(screen.queryByRole("button", { name: /Show accounts|Send message/ })).toBeNull();
    } finally {
      cleanup();
      client.clear();
      vi.unstubAllGlobals();
    }
  });

  const renderAlert = (bootstrap) => render(
    <ConsoleProvider value={{ bootstrap, isLoading: false, error: null }}>
      <AgentUnavailableAlert status={status} />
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

it("prefills a saved bot access question and preserves edits when switching shortcuts", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url) => {
    if (url.endsWith("/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.endsWith("/agent/feedback")) return Response.json({ feedback: [] });
    return Response.json({ data: { gj_thread: [], gj_thread_message: [], gj_artifacts: [] } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent?permissions=bot&for=artifact%3Aa1bc"]}>
            <Link to="/user/agent?permissions=job">Check a job</Link>
            <Link to="/user/agent?permissions=mine">My account</Link>
            <AgentChat />
          </MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    const box = await screen.findByPlaceholderText("Ask a question");
    expect(box).toHaveValue("What can the bot with ID artifact:a1bc access in my chats?");
    await user.click(screen.getByText("Check a job"));
    expect(box).toHaveValue("What access would this job need? ");
    await user.type(box, "Dispatch an order");
    await user.click(screen.getByText("My account"));
    expect(box).toHaveValue("What access would this job need? Dispatch an order");
    expect(global.fetch.mock.calls.some(([url]) => url.endsWith("/agent"))).toBe(false);
  } finally {
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("reopens Home, mentions a bot for one turn and keeps new chats separate", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  const home = { id: "th_home_alice", title: "Home", channel: "web", owner_ref: "alice", profile: "", is_home: true };
  const separate = { ...home, id: "th_other", title: "Separate", is_home: false };
  const turns = [];
  const saved = [{ id: "m1", seq: 1, role: "user", content: "Yesterday's question" }];
  let inserts = 0;
  let unavailable = true;
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url.endsWith("/agent/status")) return Response.json({ ready: true, threads_enabled: true, thread_sharing_enabled: true });
    if (url.endsWith("/agent/feedback")) return Response.json({ feedback: [] });
    if (url.endsWith("/profiles/default/thread")) {
      if (unavailable) return Response.json({ error: "offline" }, { status: 503 });
      return Response.json({ data: home });
    }
    if (url.endsWith("/agent")) {
      const turn = JSON.parse(options.body);
      turns.push(turn);
      const answer = "Reply " + turns.length;
      if (turn.thread_id === home.id) saved.push({
        id: "a" + turns.length,
        seq: saved.length + 1,
        role: "assistant",
        speaker_id: turn.bot_id || "primary_alice",
        content: answer,
      });
      return Response.json({ status: "answered", answer });
    }
    const { query, variables } = JSON.parse(options.body);
    if (query.includes("gj_artifacts")) return Response.json({ data: { gj_artifacts: profiles } });
    if (query.includes("insert:")) {
      inserts++;
      return Response.json({ data: { gj_thread: separate } });
    }
    if (variables.id) {
      const row = variables.id === home.id ? home : separate;
      return Response.json({ data: { gj_thread: [row], gj_thread_message: row === home ? saved : [] } });
    }
    return Response.json({ data: { gj_thread: inserts ? [separate, home] : [] } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent"]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByText("Couldn't open Home.")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Ask a question")).toBeDisabled();
    unavailable = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));
    const prompt = (await screen.findByText("Yesterday's question")).closest("article");
    expect(prompt).toHaveAttribute("data-align", "start");
    expect(within(prompt).getByText("You")).toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Conversation bot" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Share chat" })).toBeNull();
    await user.type(screen.getByPlaceholderText("Ask a question"), "@Finance Revenue?{Enter}");
    const financeReply = (await screen.findByText("Reply 1")).closest("article");
    expect(financeReply).toHaveAttribute("data-align", "start");
    expect(within(financeReply).getByText("Finance")).toBeInTheDocument();
    await user.type(screen.getByPlaceholderText("Ask a question"), "How about May?{Enter}");
    expect(await screen.findByText("Reply 2")).toBeInTheDocument();
    expect(turns[0]).toMatchObject({ thread_id: home.id, bot_id: profiles[0].id, instruction: "Revenue?" });
    expect(turns[1]).toEqual({ thread_id: home.id, instruction: "How about May?" });
    expect(inserts).toBe(0);
    await user.click(screen.getByRole("button", { name: "New chat" }));
    expect(screen.queryByText("Yesterday's question")).toBeNull();
    await user.type(screen.getByPlaceholderText("Ask a question"), "Separate question{Enter}");
    const separateReply = (await screen.findByText("Reply 3")).closest("article");
    expect(separateReply).toHaveAttribute("data-align", "start");
    expect(within(separateReply).getByText("Primary agent")).toBeInTheDocument();
    expect(turns[2].thread_id).toBe(separate.id);
    expect(screen.getByRole("button", { name: "Share chat" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Chats" }));
    await user.click(screen.getByRole("button", { name: "Home" }));
    expect(await screen.findByText("Yesterday's question")).toBeInTheDocument();
    expect(within(screen.getByText("Reply 1").closest("article")).getByText("Finance")).toBeInTheDocument();
    expect(within(screen.getByText("Reply 2").closest("article")).getByText("Primary agent")).toBeInTheDocument();
    expect(screen.queryByText("Separate question")).toBeNull();
    expect(inserts).toBe(1);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("starts a separate chat with the primary bot and can choose another bot later", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const thread = { id: "th_bot", profile: "", channel: "web", owner_ref: "alice" };
  const changes = [];
  const turns = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url.endsWith("/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.endsWith("/agent/profiles/default")) return Response.json({ profile: profiles[0].id });
    if (url.endsWith("/agent/feedback")) return Response.json({ feedback: [] });
    if (url.endsWith("/agent")) {
      turns.push(JSON.parse(options.body));
      return Response.json({ status: "answered", answer: turns.length === 1 ? "Here's the answer." : "Next answer." });
    }
    const { query, variables } = JSON.parse(options.body);
    if (query.includes("gj_artifacts")) return Response.json({ data: { gj_artifacts: profiles } });
    const input = variables.input;
    if (input && Object.hasOwn(input, "profile")) {
      changes.push(input.profile);
      thread.profile = input.profile;
      return Response.json({ data: { gj_thread: thread } });
    }
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: [] } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent?bot="]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    const picker = await screen.findByRole("combobox", { name: "Conversation bot" });
    expect(picker).toHaveValue("");
    expect(global.fetch.mock.calls.some(([url]) => url.endsWith("/profiles/default"))).toBe(false);
    await user.type(screen.getByPlaceholderText("Ask a question"), "How are sales?{Enter}");
    expect(await screen.findByText("Here's the answer.")).toBeInTheDocument();
    await user.selectOptions(screen.getByRole("combobox", { name: "Conversation bot" }), profiles[1].id);
    expect(await screen.findByRole("heading", { name: "Ops" })).toBeInTheDocument();
    await user.type(screen.getByPlaceholderText("Ask a question"), "@Finance How much?{Enter}");
    expect(await screen.findByText("Next answer.")).toBeInTheDocument();
    expect(turns[1]).toMatchObject({ bot_id: profiles[0].id, instruction: "How much?", thread_id: thread.id });
    expect(screen.getByRole("combobox", { name: "Conversation bot" })).toHaveValue(profiles[1].id);
    await user.type(screen.getByPlaceholderText("Ask a question"), "@Primary agent And last month?{Enter}");
    expect(turns[2]).toMatchObject({ bot_id: "default", instruction: "And last month?", thread_id: thread.id });
    expect(screen.getByRole("combobox", { name: "Conversation bot" })).toHaveValue(profiles[1].id);
    expect(changes).toEqual(["", profiles[1].id]);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("drops personal answers and unsent corrections on an account change", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const thread = { id: "th_1", channel: "web", owner_ref: "alice", title: "Revenue" };
  const message = { id: "a_1", role: "assistant", content: "Private MRR calculation", status: "answered" };
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url.endsWith("/agent/status")) {
      return Response.json({ ready: true, threads_enabled: true, personal_metrics_writable: true });
    }
    expect(options.headers["X-Account-ID"]).toBeUndefined();
    const mine = url.startsWith("/api/v1/accounts/1/");
    return Response.json({ data: { gj_thread: mine ? [thread] : [], gj_thread_message: mine ? [message] : [] } });
  });
  try {
    const tree = (id) => (
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" }, account: { id } } }}>
          <MemoryRouter initialEntries={["/user/agent?thread=th_1"]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>
    );
    setActiveAccount("1");
    const view = render(tree("1"));
    expect(await screen.findByText(message.content)).toBeInTheDocument();
    await user.type(screen.getByPlaceholderText("Ask a question"), "For MRR, use only active subscriptions.");
    setActiveAccount("2");
    view.rerender(tree("2"));
    const composer = await screen.findByPlaceholderText("Ask a question");
    expect(screen.queryByText(message.content)).toBeNull();
    expect(composer).toHaveValue("");
  } finally {
    cleanup();
    client.clear();
    setActiveAccount("");
    localStorage.clear();
    vi.unstubAllGlobals();
  }
});

it("renders only fresh authorized chat suggestions and dismisses a single choice", async () => {
  const user = userEvent.setup();
  const finance = { id: "finance-id", team: "Finance", contributors: 3, name: "MRR", calculation: "sum mrr_cents on subscriptions" };
  const other = { ...finance, id: "another-id", team: "Unrelated" };
  const list = { writable: true, suggestions: [finance, other] };
  const replies = [list, { dismissed: true }, { writable: true, suggestions: [other] }];
  global.fetch = vi.fn(async () => Response.json(replies.shift()));
  render(<QueryClientProvider client={new QueryClient()}><ChatMetricSuggestions ids={["expired-id", "finance-id"]} /></QueryClientProvider>);
  expect(await screen.findByText(/Finance · 3 contributors/)).toBeInTheDocument();
  expect(screen.queryByText(/Unrelated/)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(await screen.findByText(/Suggestion dismissed for you/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Adopt" })).toBeNull();
  expect(JSON.parse(global.fetch.mock.calls[1][1].body)).toEqual({ action: "dismiss", id: finance.id });
});

it("expires a preview when the same chat suggestion is revalidated", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  const item = { id: "finance-id", team: "Finance", contributors: 3, name: "MRR", calculation: "sum mrr_cents on subscriptions" };
  global.fetch = vi.fn().mockResolvedValueOnce(Response.json({ writable: true, suggestions: [item] }))
    .mockResolvedValueOnce(Response.json({ preview: "$19,800.00" }))
    .mockResolvedValueOnce(Response.json({ writable: true, suggestions: [{ ...item, contributors: 4 }] }))
    .mockResolvedValueOnce(Response.json({ preview: "$14,600.00" }));
  render(<QueryClientProvider client={client}><ChatMetricSuggestions ids={[item.id]} /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("$19,800.00")).toBeInTheDocument();
  // A role can lose access to some rows while the formula remains visible.
  await client.invalidateQueries({ queryKey: ["personal-metrics"] });
  expect(await screen.findByText(/Finance · 4 contributors/)).toBeInTheDocument();
  expect(screen.queryByText("$19,800.00")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("$14,600.00")).toBeInTheDocument();
});

it("retires an earlier suggestion after a personal correction in the same chat", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const item = { id: "finance-id", team: "Finance", contributors: 3, name: "MRR", calculation: "sum mrr_cents on subscriptions" };
  const thread = { id: "th_1", channel: "web", owner_ref: "alice", title: "Revenue" };
  const offer = { id: "a_1", role: "assistant", response: { status: "needs_clarification", answer: "Which MRR?", evidence: { metric_suggestions: [item.id] } } };
  const response = { status: "answered", answer: "Saved MRR.", evidence: { personal_metric: { revision: "m_1", name: "MRR", saved: true } } };
  let saved = false;
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url) => {
    if (url === "/api/v1/agent/status") return Response.json({ ready: true, threads_enabled: true, personal_metrics_writable: true });
    if (url === "/api/v1/agent/metrics") return Response.json({ writable: true, suggestions: saved ? [] : [item] });
    if (url === "/api/v1/agent") {
      saved = true;
      return Response.json(response);
    }
    const messages = saved ? [offer, { id: "a_2", role: "assistant", response }] : [offer];
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: messages } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent?thread=th_1"]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByRole("button", { name: "Adopt" })).toBeEnabled();
    await user.type(screen.getByPlaceholderText("Ask a question"), "For MRR, use only active subscriptions.{Enter}");
    expect(await screen.findByText("Saved MRR.")).toBeInTheDocument();
    expect(await screen.findByText("No suggestions available right now.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Adopt" })).toBeNull();
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("offers only current team revisions and never silently picks the remaining choice", async () => {
  const user = userEvent.setup();
  const onChoose = vi.fn();
  const items = [
    { team: "Finance", id: "a", calculation: "sum of mrr_cents on subscriptions" },
    { team: "Sales", id: "b", calculation: "sum of mrr_cents on accounts" },
  ];
  const choices = items.map(({ team, id }) => ({ team, revision: id }));
  const client = new QueryClient();
  global.fetch = vi.fn().mockResolvedValueOnce(Response.json({ team_defaults: items }))
    .mockResolvedValueOnce(Response.json({ team_defaults: [items[0]] }));
  render(<QueryClientProvider client={client}><ChatTeamChoices choices={choices} onChoose={onChoose} /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Use Sales" }));
  expect(onChoose).toHaveBeenCalledWith("Sales", "b");
  await client.invalidateQueries({ queryKey: ["personal-metrics"] });
  expect(await screen.findByText(/available definitions changed/i)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Use Finance" })).toBeNull();
  expect(screen.queryByText(items[1].calculation)).toBeNull();
});

it("sends the displayed revision when a reader chooses a team and keeps their draft", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const thread = { id: "th_1", channel: "web", owner_ref: "alice", title: "MRR" };
  const defaults = [
    { team: "Finance", id: "rev_finance", calculation: "sum of mrr_cents on subscriptions" },
    { team: "Sales", id: "rev_sales", calculation: "sum of mrr_cents on accounts" },
  ];
  const choices = defaults.map(({ team, id }) => ({ team, revision: id }));
  const messages = [{ id: "a_1", role: "assistant", response: {
    status: "needs_clarification", answer: "Which MRR?", evidence: { metric_choices: choices },
  } }];
  const requests = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url === "/api/v1/agent/status") return Response.json({ ready: true, threads_enabled: true, personal_metrics_writable: false });
    if (url === "/api/v1/agent/metrics") return Response.json({ team_defaults: defaults });
    if (url === "/api/v1/agent") {
      requests.push(JSON.parse(options.body));
      const response = { status: "answered", answer: "Finance MRR is $14,600." };
      messages.push({ id: "a_2", role: "assistant", response });
      return Response.json(response);
    }
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: messages } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={["/user/agent?thread=th_1"]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    const choose = await screen.findByRole("button", { name: "Use Finance" });
    await user.type(screen.getByPlaceholderText("Ask a question"), "Next question");
    await user.click(choose);
    expect(await screen.findByText("Finance MRR is $14,600.")).toBeInTheDocument();
    expect(requests).toEqual([{ thread_id: "th_1", instruction: "Use Finance", metric_choice_revision: "rev_finance" }]);
    expect(screen.getByPlaceholderText("Ask a question")).toHaveValue("Next question");
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it.each([["web", ""], ["web", "&task_id=pinned"], ["watch", ""]])("loads a completed %s review from another tab without resubmitting it %s", async (channel, pin) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const thread = { id: "th_1", channel, owner_ref: "alice", title: "Tickets" };
  const bootstrap = { identity: { user_ref: "alice" }, workspaces: [{ id: "user", capabilities: ["gj_review"] }] };
  const review = { id: "question_one", route: "Support", question: "Which comes first?" };
  const offer = { id: "a_1", role: "assistant", response: { status: "needs_clarification", answer: "Ask Support?", review } };
  const result = { id: "a_2", role: "assistant", run_id: "run_review_one", response: { status: "answered", answer: "Here are the tickets in deadline order." } };
  let finished = false;
  const decisions = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url === "/api/v1/agent/status") return Response.json({ ready: true, threads_enabled: true, review_routes: ["Support"] });
    const { query } = JSON.parse(options?.body || "{}");
    if (query?.includes("gj_review")) {
      if (query.startsWith("mutation")) decisions.push(query);
      return Response.json({ data: { gj_review: [{
        id: review.id, kind: "question", direction: "outgoing", thread_id: thread.id, actions: [],
        status: finished ? "completed" : "running", version: finished ? "v2" : "v1",
        detail: { ...review, answer: "Deadline", result_run_id: result.run_id },
      }] } });
    }
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: finished ? [offer, result] : [offer] } });
  });
  try {
    render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap }}>
          <MemoryRouter initialEntries={["/user/agent?thread=th_1" + pin]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
    expect(await screen.findByText("Continuing in chat")).toBeInTheDocument();
    finished = true;
    await act(async () => { await client.invalidateQueries({ queryKey: ["reviews"] }); });
    expect(await screen.findByText("Completed in chat")).toBeInTheDocument();
    expect(await screen.findByText(result.response.answer)).toBeInTheDocument();
    expect(decisions).toEqual([]);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("loads execution metadata only on opening Sources and discards it on close", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  const inspection = { response: { data: [{ id: 1 }] }, tab: "data", threadID: "th_1", runID: "run_1" };
  const audit = {
    coverage: "complete", inputs: { prior_runs: ["run_0"] },
    queries: [{ op: "query", fragments: [{ source: "app", cached: 1,
      uses: [{ schema: "main", table: "accounts", path: ["customers"], columns: [{ name: "mrr", aggregate: "sum", as: "revenue" }] }],
    }] }],
  };
  global.fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ data: { gj_thread_run: [{ status: "running" }] } }))
    .mockResolvedValueOnce(Response.json({ data: { gj_thread_run: [{ status: "done", execution_audit: audit }] } }))
    .mockResolvedValueOnce(Response.json({ data: { gj_thread_run: [{ status: "done", execution_audit: null }] } }));
  const tree = (
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
        <AgentInspector inspection={inspection} onClose={vi.fn()} />
      </ConsoleProvider>
    </QueryClientProvider>
  );
  const view = render(tree);
  expect(global.fetch).not.toHaveBeenCalled();
  await user.click(screen.getByRole("tab", { name: "Sources" }));
  expect(await screen.findByText("Waiting for the run to finish…")).toBeVisible();
  expect(await screen.findByText("main.accounts", {}, { timeout: 3000 })).toBeInTheDocument();
  expect(screen.getByText("customers")).toBeInTheDocument();
  expect(screen.getByText("1 cached")).toBeInTheDocument();
  expect(screen.getByText("sum(mrr) as revenue")).toBeInTheDocument();
  expect(screen.getByText(/earlier messages/)).toBeInTheDocument();
  expect(JSON.parse(global.fetch.mock.calls[0][1].body).variables).toEqual({ thread: "th_1", run: "run_1" });
  view.unmount();
  render(tree);
  await user.click(screen.getByRole("tab", { name: "Sources" }));
  expect(await screen.findByText(/No execution audit/)).toBeInTheDocument();
  expect(screen.queryByText("main.accounts")).toBeNull();
});

it("attaches coordinates to the open thread, retains questions and consumes edit mode once", async()=>{
  const user=userEvent.setup();
  const client=new QueryClient({defaultOptions:{queries:{retry:false}}});
  const thread={id:"th_1",channel:"web",owner_ref:"alice",title:"Orders",profile:""};
  const ref={id:"dispatch",revision:2};
  const view={document:{...ref,title:"Dispatch",blocks:[{kind:"markdown",id:"note",title:"Handoff",text:"📦 Count.\r\nCount."}]},
    head:2,access:{role:"editor",grant:"current"},snapshot:{mode:"live",results:{}}};
  const sent=[];
  vi.stubGlobal("ResizeObserver",class {observe(){} unobserve(){} disconnect(){}});
  vi.stubGlobal("IntersectionObserver",class {observe(){} unobserve(){} disconnect(){}});
  global.fetch=vi.fn(async(url,opts)=>{
    const body=JSON.parse(opts?.body || "{}");
    if(url==="/api/v1/agent/status") return Response.json({ready:true,threads_enabled:true,documents_enabled:true,documents_writable:true});
    if(url==="/api/v1/agent/documents") return Response.json(body.action==="history"?{head:2}:view);
    if(url==="/api/v1/agent"){sent.push(body);return Response.json({status:"answered",answer:"Understood."});}
    return Response.json({data:{gj_thread:[thread],gj_thread_message:[{id:"m",role:"assistant",content:"Saved.",response:{status:"answered",answer:"Saved.",document:ref}}]}});
  });
  try{
    render(<QueryClientProvider client={client}><ConsoleProvider value={{bootstrap:{identity:{user_ref:"alice"}}}}>
      <MemoryRouter initialEntries={["/user/agent?thread=th_1"]}><AgentChat/></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
    const open=async()=>user.click(await screen.findByText(/Open document · Revision 2/));
    const send=async(text)=>{
      const input=await screen.findByPlaceholderText("Ask a question");
      await user.type(input,text);
      await user.click(screen.getByLabelText("Send message"));
    };
    await open();
    await user.click(await screen.findByText("Select text"));
    const note=screen.getByLabelText("Handoff text selection");
    note.setSelectionRange(10,16);
    fireEvent.select(note);
    await user.click(screen.getByText("Ask about text"));
    await send("What does this mean?");
    expect(sent[0]).toEqual({instruction:"What does this mean?",thread_id:"th_1",document_selection:{...ref,block:"note",start:9,end:15,edit:false,grant:"current"}});
    await send("Can you explain again?");
    expect(sent[1].document_selection).toEqual(sent[0].document_selection);
    await user.click(screen.getByText("Remove"));
    await open();
    await user.click(await screen.findByText("Edit in chat"));
    await send("Rename this to Shipping");
    expect(sent[2].document_selection).toEqual({...ref,block:"note",edit:true,grant:"current"});
    await send("Thanks");
    expect(sent[3]).not.toHaveProperty("document_selection");
  }finally{cleanup();client.clear();vi.unstubAllGlobals();}
});

it.each(["report","proposal"])("opens the exact frozen %s from chat without a live read", async (kind) => {
  const proposal = kind === "proposal";
  const user = userEvent.setup();
  const client = new QueryClient({defaultOptions: {queries: {retry: false}}});
  const thread = {id: "th_report", channel: proposal ? "web" : "watch", owner_ref: "alice", title: "Order reports"};
  const ref = {id: "orders", revision: 2};
  const reads = [];
  const schedule = {cron:"0 9 * * 1", timezone:"America/Vancouver", version:"v3", enabled:true};
  const response = proposal
    ? {status:"answered", report_schedule:{...ref,...schedule,capture:"scheduled",action:"pause"}}
    : {status:"answered", document:ref, evidence:{document_capture:"scheduled"}};
  vi.stubGlobal("ResizeObserver", class {observe(){} unobserve(){} disconnect(){}});
  vi.stubGlobal("IntersectionObserver", class {observe(){} unobserve(){} disconnect(){}});
  vi.stubGlobal("fetch", vi.fn(async (url, opts) => {
    if (url === "/api/v1/agent/status") return Response.json({ready: true, threads_enabled: true, documents_enabled: true, documents_writable:true});
    if (url === "/api/v1/agent/documents") {
      const cmd = JSON.parse(opts.body);
      reads.push(cmd);
      if (cmd.action === "history") return Response.json({head: proposal ? 2 : 3, can_schedule:proposal, schedule, captures: [{id: "scheduled", revision: 2}]});
      return Response.json({document: {...ref, title: "Order summary", blocks: []}, capture: "scheduled", head: 3,
        access: {role: "owner"}, snapshot: {mode: "frozen", results: {}}});
    }
    return Response.json({data: {gj_thread: [thread], gj_thread_message: [{id: "m", role: "assistant", content: "Report ready.",
      response}]}});
  }));
  try {
    render(<QueryClientProvider client={client}><ConsoleProvider value={{bootstrap: {identity: {user_ref: "alice"}}}}>
      <MemoryRouter initialEntries={["/user/agent?thread=th_report"]}><AgentChat /></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
    await user.click(await screen.findByText(proposal ? "Review schedule" : /Open saved report · Revision 2/));
    expect(await screen.findByText("Order summary")).toBeInTheDocument();
    expect(reads).toEqual([{...ref, action: "frozen", capture: "scheduled"}, {...ref, action: "history", capture: "scheduled"}]);
    if (proposal) {
      expect(await screen.findByRole("button",{name:"Confirm pause"})).toBeEnabled();
      expect(screen.getByLabelText("Time")).toBeDisabled();
    } else {
      expect(screen.queryByText("Schedule this report")).toBeNull();
    }
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("shows one readable outcome for a live connector step", () => {
  const action = { source: "lead", tool: "mcp_opaque_0", summary: { connector: "Tickets", operation: "add_note", credential_scope: "account" } };
  render(<ThinkingMessage actions={[{ ...action, index: 1, status: "running" }, { ...action, index: 2, status: "needs_approval" }]} />);
  expect(screen.getByText("Awaiting approval · Tickets · add note · Shared in this account")).toBeVisible();
  expect(screen.queryByText(/mcp_opaque|Checking · Tickets/)).toBeNull();
});

it("links a stored count report to its verified check in the Blueprint Agent", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const thread = { id: "th_count", channel: "web", owner_ref: "alice", title: "Checks" };
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async url => {
    if (url === "/api/v1/agent/status") return Response.json({ ready: true, threads_enabled: true });
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: [
      { id: "m", role: "assistant", content: "Two tickets.", response: { status: "answered", blueprint_check: "task:bp_test" } },
    ] } });
  }));
  try {
    render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
      <MemoryRouter initialEntries={["/user/agent?thread=th_count"]}><AgentChat /></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
    expect(await screen.findByRole("link", { name: "Draft with Blueprint Agent" }))
      .toHaveAttribute("href", "/user/blueprints?check=task%3Abp_test");
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("reviews and saves a stored Blueprint draft without leaving the chat", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  const thread = { id: "th_count", channel: "web", owner_ref: "alice", title: "Checks" };
  const draft = { task: "task:bp_test", name: "queue-size", maximum: 0, passed: false, review: "save-reviewed-count",
    example: { value: "2", summary: "Two tickets are waiting.", review: "checked-count" } };
  const commands = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async (url, opts) => {
    if (url === "/api/v1/agent/status") return Response.json({ ready: true, threads_enabled: true });
    if (url === "/api/v1/agent/profiles/blueprints") {
      commands.push(JSON.parse(opts.body));
      return Response.json({ name: draft.name, passed: false });
    }
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: [
      { id: "m", role: "assistant", content: "I prepared a Blueprint draft for your review.", response: { status: "answered", blueprint_draft: draft } },
    ] } });
  }));
  try {
    render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
      <MemoryRouter initialEntries={["/user/agent?thread=th_count"]}><AgentChat /></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
    const card = within(await screen.findByRole("article", { name: "Blueprint draft" }));
    expect(card.getByText("queue-size")).toBeVisible();
    expect(card.getByText(/verified count of 2 is above the target/)).toBeVisible();
    await user.click(card.getByRole("button", { name: "Review and save draft" }));
    expect(card.getByLabelText("Maximum count")).toHaveValue(0);
    expect(card.getByText("Two tickets are waiting.")).toBeVisible();
    expect(commands).toEqual([]);
    await user.click(card.getByRole("button", { name: "Save Blueprint draft" }));
    expect(await card.findByText("queue-size was saved as a private draft.")).toBeVisible();
    expect(commands).toEqual([{ action: "save", task: "task:bp_test", name: "queue-size", maximum: 0, expected: "2", review: "save-reviewed-count" }]);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it.each([true, false])("reviews recurring setup and starts only after confirmation (action policy %s)", async withPolicy => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  const thread = { id: "th_recurring", channel: "web", owner_ref: "alice", title: "Checks" };
  const rule = { direction: "above", threshold: 10, recovery: 5, checks: 2 };
  const mapping = { name: "busy-dispatches", profile: "default", skill: "dispatch-triage", publication: "published", release: "v1", maximum: 10 };
  const schedule = { id: "count-clock", cron: "*/15 * * * *", zone: "America/Toronto" };
  const policy = { action: "delegate", request_id: "request-1", name: "Dispatch escalation", expires_at: 1812345678, limit: 9,
    scope: { source: "app", table: "dispatches", fields: ["priority"], from: "normal", to: "high" },
    action_policy: { field: "region", equals: "west", then: [{ field: "status", from: "open", to: "escalated" }], daily: 3 } };
  const proposal = { match: { source: "count-ref" }, example: { value: "12", review: "assignment-proof" },
    recurring: { ...schedule, save_review: "save-proof", next: "2027-01-01T15:15:00Z", mapping, count: rule },
    ...(withPolicy && { policy, review: "policy-proof" }) };
  const grant = { id: "grant-1", authority: 2 };
  const commands = [];
  let saved = false;
  let active = false;
  const reading = { count: 12, breach: true, calculation: "Open dispatches" };
  const draft = { count_name: "Open dispatches", bot_name: "Primary bot", skill_name: "Dispatch triage", proposal };
  const setup = () => ({ draft, blueprint_saved: saved, task: saved ? "task:bp_count" : undefined,
    schedule_saved: saved, policy_saved: saved && withPolicy, running: active });
  const options = () => ({ monitor: { revision: active ? "rev2" : "rev1", active, reading }, watches: [schedule],
    actions: withPolicy ? [{ ...grant, ...policy, kind: "record_policy", expires: policy.expires_at }] : [] });
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async (url, opts) => {
    if (url.startsWith("/api/v1/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.includes("view=chat_setup")) {
      expect(url).toContain("thread=th_recurring&message=recurring");
      if (!opts?.body) return Response.json(setup());
      const cmd = JSON.parse(opts.body);
      commands.push(cmd);
      if (cmd.action === "save") saved = true;
      if (cmd.action === "start") active = true;
      return Response.json({ ...setup(), ...(!active && { preview: { review: "monitor-proof", reading } }) });
    }
    if (url.includes("view=standing")) return Response.json(options());
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: [
      { id: "recurring", role: "assistant", content: "I prepared a Blueprint draft for your review.", response: { status: "answered",
        blueprint_draft: { review: "save-proof", recurring: { count_name: "Open dispatches", bot_name: "Primary bot", skill_name: "Dispatch triage", proposal } } } },
    ] } });
  }));
  try {
    const open = () => render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" }, account: { id: "22" } } }}>
      <MemoryRouter initialEntries={["/user/agent?thread=th_recurring"]}><AgentChat /></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
    const first = open();
    const card = within(await screen.findByRole("article", { name: "Recurring Blueprint draft" }));
    expect(await card.findByText("Open dispatches")).toBeVisible();
    expect(card.getByText("Above 10")).toBeVisible();
    expect(card.getByText(/America\/Toronto/)).toBeVisible();
    await user.click(card.getByText("Count and action policy"));
    if (withPolicy) {
      const permissions = within(card.getByRole("region", { name: "Proposed permissions" }));
      expect(permissions.getByText("app.dispatches")).toBeVisible();
      expect(permissions.getByText("escalated")).toBeVisible();
    } else {
      expect(card.getByText(/no new action permissions/)).toBeVisible();
    }
    expect(card.queryByRole("button", { name: "Start monitoring" })).toBeNull();
    expect(commands).toEqual([]);
    await user.click(card.getByRole("button", { name: "Save and review monitor" }));
    expect(await card.findByRole("button", { name: "Start monitoring" })).toBeVisible();
    expect(commands).toEqual([{ action: "save", expected: "12" }]);
    expect(active).toBe(false);

    first.unmount();
    open();
    const resumed = within(await screen.findByRole("article", { name: "Recurring Blueprint draft" }));
    const review = await resumed.findByRole("button", { name: "Review current count and permissions" });
    expect(resumed.getAllByText("Saved")).toHaveLength(withPolicy ? 4 : 3);
    expect(resumed.queryByRole("button", { name: "Start monitoring" })).toBeNull();
    expect(commands).toHaveLength(1);
    await user.click(review);
    const start = await resumed.findByRole("button", { name: "Start monitoring" });
    expect(resumed.getByText("Current count 12")).toBeVisible();
    expect(active).toBe(false);
    await user.click(start);
    expect(await resumed.findByRole("button", { name: "Stop monitoring" })).toBeVisible();
    expect(commands.slice(1)).toEqual([{ action: "preview" }, { action: "start", review: "monitor-proof" }]);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it.each([true, false])("resumes an access review in chat (can decide %s)", async canDecide => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  const thread = { id: "th_access", channel: "web", owner_ref: "alice", title: "Dispatch access" };
  const effects = [{ label: "Access added", text: "Maya can open the Dispatch report once." },
    { label: "Limits", text: "One view before 2027-01-01T18:00:00Z." }];
  const review = { title: "Review Dispatch report access", draft: { kind: "temporary", recipient: "maya" },
    effects, can_decide: canDecide, review: "review-proof" };
  const writes = [];
  const approval = { id: "apr_access_1", hash: "same-preview", summary: { text: review.title },
    preview: { kind: "permissions", effects } };
  let phase = "draft";
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    if (url.startsWith("/api/v1/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.includes("/access/requests/chat?")) {
      const path = new URL(url, "http://console.local");
      expect(path.pathname).toBe("/api/v1/accounts/22/access/requests/chat");
      expect(path.searchParams.get("thread")).toBe(thread.id);
      expect(path.searchParams.get("message")).toBe("m_access");
      expect(path.searchParams.get("slot")).toBe("0");
      if (options.method === "POST") {
        writes.push(JSON.parse(options.body));
        phase = "pending";
      }
      return Response.json({ status: phase, ...(phase !== "executed" && { review }),
        ...(phase === "pending" && canDecide && { approval: { ...approval, status: phase } }) });
    }
    if (url.endsWith("/agent/approvals/" + approval.id)) {
      if (options.method === "POST") {
        writes.push(JSON.parse(options.body));
        phase = "executed";
      }
      return Response.json({ ...approval, status: phase });
    }
    const { variables } = JSON.parse(options.body || "{}");
    const message = { id: "m_access", seq: 77, role: "assistant", content: "Review the proposed access.", response: {
      status: "answered", permission_reviews: [phase === "executed" ? { resume: true } : review],
    } };
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: variables?.before ? [] : [message] } });
  }));
  function open(fromInbox = false) {
    const path = "/user/agent?thread=" + thread.id + (fromInbox ? "&message_seq=77" : "");
    return render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" }, account: { id: "22" } } }}>
      <MemoryRouter initialEntries={[path]}><AgentChat /></MemoryRouter>
    </ConsoleProvider></QueryClientProvider>);
  }
  try {
    const first = open();
    expect(await screen.findByText(effects[0].text)).toBeVisible();
    expect(writes).toEqual([]);
    await user.click(screen.getByRole("button", { name: canDecide ? "Save for approval" : "Request approval" }));
    if (canDecide) await screen.findByRole("button", { name: "Approve", exact: true });
    else expect(await screen.findByText("Waiting for an Inbox decision.")).toBeVisible();
    expect(writes).toEqual([{}]);

    first.unmount();
    const reopened = open(true);
    if (canDecide) {
      const decide = await screen.findByRole("button", { name: "Approve", exact: true });
      expect(writes).toEqual([{}]);
      await user.click(decide);
      expect(writes).toEqual([{}, { decision: "approve", hash: "same-preview" }]);
      expect(await screen.findByText("Approved and applied.")).toBeVisible();
    } else {
      expect(await screen.findByText("Waiting for an Inbox decision.")).toBeVisible();
      expect(screen.queryByRole("button", { name: "Approve", exact: true })).toBeNull();
      phase = "executed";
    }
    reopened.unmount();
    open(true);
    expect(await screen.findByText("Approved and applied.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Request approval" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Approve", exact: true })).toBeNull();
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it.each([true, false])("reopens the exact data approval and refreshes its receipt (lost response %s)", async lostResponse => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = userEvent.setup();
  const thread = { id: "th_orders", channel: "web", owner_ref: "alice", title: "Orders" };
  const approval = { id: "apr_" + "a".repeat(32), hash: "reviewed-order", summary: "Close order 41",
    query: 'mutation { orders(id: 41, update: {status: "closed"}) { id } }', preview: { available: true, rows: 1 } };
  const message = { id: "m_approval", seq: 89, role: "assistant", content: "Review the order change.", response: { status: "needs_approval", approval } };
  let phase = "pending";
  const decisions = [];
  const reads = [];
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async (url, options = {}) => {
    if (url.startsWith("/api/v1/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.includes("/agent/approvals/")) {
      expect(url).toContain("/api/v1/accounts/22/agent/approvals/" + approval.id);
      expect(url).toContain("view=chat&thread=th_orders&message=m_approval");
      if (options.method === "POST") {
        decisions.push(JSON.parse(options.body));
        phase = "executed";
        if (lostResponse) throw new Error("Connection closed");
      }
      return Response.json({ status: phase, can_decide: phase === "pending", can_approve: phase === "pending" });
    }
    const { variables } = JSON.parse(options.body || "{}");
    if (variables?.after != null) reads.push(variables.after);
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: variables?.before ? [] : [message] } });
  }));
  const open = () => render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" }, account: { id: "22" } } }}>
    <MemoryRouter initialEntries={["/user/agent?thread=th_orders&message_seq=89"]}><AgentChat /></MemoryRouter>
  </ConsoleProvider></QueryClientProvider>);
  try {
    const first = open();
    const approve = await screen.findByRole("button", { name: "Approve", exact: true });
    expect(reads).toContain(88);
    expect(decisions).toEqual([]);
    if (lostResponse) {
      await user.click(approve);
      expect(await screen.findByText(/Approved and applied/)).toBeVisible();
      expect(decisions).toEqual([{ decision: "approve", hash: "reviewed-order" }]);
    } else {
      phase = "executed"; // A decision recorded in Inbox while the chat was closed.
    }
    first.unmount();
    open();
    expect(await screen.findByText(/Approved and applied/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Approve", exact: true })).toBeNull();
    expect(decisions).toHaveLength(lostResponse ? 1 : 0);
  } finally {
    cleanup();
    client.clear();
    vi.unstubAllGlobals();
  }
});

it("pages a long thread in both directions, restores its position, and jumps to latest", async () => {
  const client = new QueryClient();
  const user = userEvent.setup();
  const thread = { id: "th_long", title: "Long chat", channel: "web", owner_ref: "alice", profile: "" };
  const rows = Array.from({ length: 8000 }, (_, i) => ({
    id: "m" + (i + 1), seq: i + 1, role: "user", content: "Transcript " + (i + 1),
    created_at: i < 7975 ? "2026-12-30T12:00:00Z" : "2027-01-01T12:00:00Z",
  }));
  const reads = [];
  const seen = [];
  const key = 'graphjin-thread-position:' + JSON.stringify([JSON.stringify(["alice", "", "", ""]), thread.id]);
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  global.fetch = vi.fn(async (url, options) => {
    if (url.endsWith("/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.endsWith("/agent/feedback")) return Response.json({ feedback: [] });
    const { query, variables } = JSON.parse(options.body);
    if (query.includes("gj_thread_message")) {
      reads.push(variables);
      const { before, after } = variables;
      const page = after != null ? rows.slice(after, after + 51) : rows.slice(0, before != null ? before - 1 : rows.length).slice(-50).reverse();
      return Response.json({ data: { gj_thread: [thread], gj_thread_message: page } });
    }
    if (query.includes("gj_artifacts")) return Response.json({ data: { gj_artifacts: [] } });
    if (query.includes("update:")) {
      seen.push(variables.id);
      return Response.json({ data: { gj_thread: { ...thread, unread: false } } });
    }
    return Response.json({ data: { gj_thread: [thread] } });
  });

  function open(messageSeq) {
    const url = "/user/agent?thread=" + thread.id + (messageSeq ? "&message_seq=" + messageSeq : "");
    return render(
      <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "alice" } } }}>
          <MemoryRouter initialEntries={[url]}><AgentChat /></MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>,
    );
  }
  try {
    const first = open();
    await screen.findByText("Transcript 8000");
    const viewport = screen.getByRole("region", { name: "Messages" });
    expect(viewport.querySelectorAll("[data-message-seq]")).toHaveLength(50);
    expect([...viewport.querySelectorAll('[data-slot="transcript-date"]')].map(time => time.dateTime)).toEqual([
      "2026-12-30T12:00:00.000Z", "2027-01-01T12:00:00.000Z",
    ]);
    fireEvent.wheel(viewport, { deltaY: -100 });
    await screen.findByText("Transcript 7901");
    expect(viewport.querySelectorAll('[data-slot="transcript-date"]')).toHaveLength(2);
    fireEvent.wheel(viewport, { deltaY: -100 });
    await screen.findByText("Transcript 7851");
    expect(viewport.querySelectorAll("[data-message-seq]")).toHaveLength(100);
    expect(screen.queryByText("Transcript 8000")).toBeNull();
    fireEvent.wheel(viewport, { deltaY: 100 });
    await screen.findByText("Transcript 8000");
    expect(viewport.querySelectorAll("[data-message-seq]")).toHaveLength(100);
    expect(reads.slice(0, 4)).toEqual([
      { id: thread.id }, { id: thread.id, before: 7951 },
      { id: thread.id, before: 7901 }, { id: thread.id, after: 7950 },
    ]);

    first.unmount();
    thread.unread = true;
    localStorage.setItem(key, JSON.stringify({ seq: 3250, offset: 20 }));
    const count = reads.length;
    const reopened = open();
    await screen.findByText("Transcript 3250");
    expect(screen.queryByText("Transcript 8000")).toBeNull();
    expect(reads.slice(count)).toEqual([{ id: thread.id, before: 3250 }, { id: thread.id, after: 3249 }]);
    expect(seen).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Jump to latest" }));
    await screen.findByText("Transcript 8000");
    expect(screen.queryByText("Transcript 3250")).toBeNull();
    expect(seen).toEqual([thread.id]);

    reopened.unmount();
    localStorage.setItem(key, JSON.stringify({ seq: 3250, offset: 20 }));
    const inboxReads = reads.length;
    open(1250);
    await screen.findByText("Transcript 1250");
    expect(screen.queryByText("Transcript 3250")).toBeNull();
    expect(reads.slice(inboxReads)).toEqual([{ id: thread.id, before: 1250 }, { id: thread.id, after: 1249 }]);
  } finally {
    cleanup();
    localStorage.removeItem(key);
    client.clear();
    vi.unstubAllGlobals();
  }
});
