import React from "react";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ConsoleProvider } from "@/components/Layout/console-context";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import Conversations from "./Conversations";

vi.mock("@/services/agent", () => ({
  listProfiles: async () => [{ id: "warehouse", scope: "team", name: "Warehouse" }],
}));

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const room = { id: "cv_a", title: "Dispatch", owner_id: "7", me: "7", version: "a", revision: "0", head: "0", seen: "0",
  primary_bot_id: "primary_7", bots: [{ id: "warehouse", added_by: "7" }],
  members: [{ id: "7", name: "Jo" }, { id: "8", name: "Sam" }], messages: [], requests: [] };

function mount(handler) {
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
  let stream;
  vi.stubGlobal("fetch", vi.fn(async (url, init) => {
    const uri = new URL(url, "http://localhost");
    expect(uri.pathname).toMatch(/^\/api\/v1\/accounts\/11\/agent\/threads/);
    if (uri.pathname.endsWith("/events")) return new Response(new ReadableStream({ start(controller) { stream = controller; } }));
    return handler(uri, init);
  }));
  render(<QueryClientProvider client={new QueryClient()}>
    <ConsoleProvider value={{ bootstrap: { account: { id: "11" }, identity: { user_ref: "jo" } } }}>
      <MemoryRouter initialEntries={["/user/conversations?id=cv_a"]}><Conversations /></MemoryRouter>
    </ConsoleProvider>
  </QueryClientProvider>);
  return {
    user: userEvent.setup(),
    wake: async () => act(() => stream.enqueue(new TextEncoder().encode('event: change\ndata: "1"\n\n'))),
  };
}

it("shows initials on the left for people and a distinct avatar for a bot", async () => {
  const messages = [
    { id: "a", seq: "1", author_id: "7", content: "Check the handoff." },
    { id: "b", seq: "2", author_id: "8", content: "I’ll check the queue." },
    { id: "c", seq: "3", author_id: "8", content: "Here is my follow-up." },
    { id: "d", seq: "4", author_id: "7", bot_id: "warehouse", content: "One order is ready." },
  ];
  mount((uri) => uri.pathname.endsWith("/messages")
    ? Response.json({ ...room, head: "4", seen: "4", messages })
    : Response.json({ conversations: [room] }));

  await screen.findByText("One order is ready.");
  const rows = within(screen.getByRole("log")).getAllByRole("article");
  const avatars = rows.map(row => row.querySelector('[data-slot="message-avatar"]'));
  expect(avatars[0]).toHaveTextContent("J");
  expect(avatars[1]).toHaveTextContent("S");
  expect(avatars[2]).toBeNull();
  expect(avatars[3].querySelector("svg")).toBeInTheDocument();
  for (const avatar of avatars.filter(Boolean)) {
    expect(avatar.parentElement).toBe(avatar.closest("article").firstElementChild);
    expect(avatar).toHaveAttribute("aria-hidden", "true");
  }
});

it("lets people keep typing and sending while an address to a bot is pending", async () => {
  const calls = [];
  let acknowledge;
  let page = room;
  const { user, wake } = mount((uri, init) => {
    if (init.body && uri.pathname.endsWith("/messages")) {
      const body = JSON.parse(init.body);
      calls.push(body);
      if (calls.length === 1) return new Promise((resolve) => { acknowledge = resolve; });
      return Response.json({ message: { seq: "2" } });
    }
    if (uri.pathname.endsWith("/seen")) return Response.json({});
    if (uri.pathname.endsWith("/messages")) return Response.json(page);
    return Response.json({ conversations: [room] });
  });
  const input = await screen.findByRole("textbox", { name: "Message" });
  await user.selectOptions(screen.getByLabelText("Address message"), "bot:warehouse");
  await user.type(input, "Is order 710 ready?{Enter}");
  await waitFor(() => expect(calls).toHaveLength(1));
  expect(calls[0].ask_bots).toEqual(["warehouse"]);
  const log = screen.getByRole("log");
  expect(within(log).getByText("Is order 710 ready?")).toBeVisible();
  await user.type(input, "Truck just arrived.{Enter}");
  expect(within(log).getByText("Truck just arrived.")).toBeVisible();
  await user.type(input, "Unsent thought");
  expect(calls).toHaveLength(1);
  acknowledge(Response.json({ message: { seq: "1" }, requests: [{ id: "req" }] }));
  await waitFor(() => expect(calls).toHaveLength(2));
  expect(calls[1].ask_bots).toEqual([]);
  page = { ...room, head: "2", revision: "3", messages: calls.map((row, index) => ({
    id: "m" + index, seq: String(index + 1), author_id: room.me, client_id: row.client_id, content: row.content,
  })), requests: [{ id: "req", message_id: "m0", bot_id: "warehouse", state: "running", version: "2" }] };
  await wake();
  expect(await screen.findByText(/Warehouse · Checking/)).toBeVisible();
  expect(screen.getAllByText("Is order 710 ready?")).toHaveLength(1);
  expect(input).toHaveValue("Unsent thought");
});

it("removes withdrawn bot text during incremental sync and keeps a draft", async () => {
  let withdrawn = false;
  const message = { id: "botanswer", seq: "1", author_id: "7", bot_id: "warehouse", content: "Private proof" };
  const { user, wake } = mount((uri) => {
    if (uri.pathname.endsWith("/messages")) {
      if (withdrawn) {
        expect(uri.searchParams.get("verify")).toBe(message.id);
        return Response.json({ ...room, head: "1", revision: "1", withdrawn: [{ id: message.id, seq: "1", content: "This reply is no longer available." }] });
      }
      return Response.json({ ...room, head: "1", revision: "1", messages: [message] });
    }
    return Response.json({ conversations: [room] });
  });
  expect(await screen.findByText("Private proof")).toBeVisible();
  const input = screen.getByRole("textbox", { name: "Message" });
  await user.type(input, "Keep this");
  withdrawn = true;
  await wake();
  expect(await screen.findByText("This reply is no longer available.")).toBeVisible();
  expect(screen.queryByText("Private proof")).toBeNull();
  expect(screen.getByRole("log").querySelector('[data-slot="message-avatar"]')).toBeNull();
  expect(input).toHaveValue("Keep this");
});

it("keeps private answers and follow-ups out of shared drafts and reply quotes", async () => {
  const messages = [
    { id: "q", seq: "1", author_id: "7", content: "Check our orders" },
    { id: "a", seq: "2", author_id: "7", request_id: "rq", bot_id: "warehouse", content: "One order." },
  ];
  const page = { ...room, head: "2", revision: "3", messages,
    requests: [{ id: "rq", message_id: "q", bot_id: "warehouse", state: "answered", version: "3" }] };
  const sends = [];
  let revoked = false;
  const { user, wake } = mount((uri, init) => {
    if (uri.pathname.endsWith("/private")) {
      if (init.method === "POST") {
        sends.push(JSON.parse(init.body));
        return Response.json({ request_id: "rq", revision: "2", content: "Discount 9%",
          history: [{ question: "For whom?", answer: "Acme" }] });
      }
      expect(uri.searchParams.getAll("request")).toEqual(["rq"]);
      return Response.json([{ request_id: "rq", revision: "1", content: "Discount 9%" }]);
    }
    if (uri.pathname.endsWith("/messages")) {
      if (revoked) return Response.json({}, { status: 404 });
      return Response.json(page);
    }
    return Response.json({ conversations: [room] });
  });
  const input = await screen.findByRole("textbox", { name: "Message" });
  await user.type(input, "Shared draft");
  const card = await screen.findByLabelText("Private bot reply");
  expect(within(card).getByText("Discount 9%")).toBeVisible();
  expect(within(card).getByText(/Only visible to you/)).toBeVisible();
  expect(within(card).queryByText("Reply")).toBeNull();
  await user.click(within(card).getByRole("button", { name: "Continue privately" }));
  await user.type(await screen.findByLabelText("Private message"), "For whom?{Enter}");
  expect(await screen.findByText("Acme")).toBeVisible();
  expect(sends).toEqual([{ request_id: "rq", revision: "1", question: "For whom?" }]);
  await user.keyboard("{Escape}");
  expect(input).toHaveValue("Shared draft");
  await user.click(screen.getAllByText("Reply")[1]);
  expect(screen.getByText("Replying to One order.")).toBeVisible();
  revoked = true;
  await wake();
  await waitFor(() => expect(screen.queryByText("Discount 9%")).toBeNull());
});

it("does not request another person's private replies or imply their existence", async () => {
  const page = { ...room, head: "1", revision: "3", messages: [{ id: "q", seq: "1", author_id: "8", content: "Check our orders" }],
    requests: [{ id: "rq", message_id: "q", bot_id: "warehouse", state: "withheld", version: "3" }] };
  mount((uri) => uri.pathname.endsWith("/messages") ? Response.json(page) : Response.json({ conversations: [room] }));
  expect(await screen.findByText(/Couldn’t share/)).toBeVisible();
  expect(screen.queryByText(/private/i)).toBeNull();
  expect(fetch.mock.calls.some(([url]) => url.includes("/private"))).toBe(false);
});

it("keeps a private draft through another bot finishing, then clears the discussion on withdrawal", async () => {
  const messages = [{ id: "q", seq: "1", author_id: "7", content: "Check orders" }];
  const request = { id: "r", message_id: "q", bot_id: "warehouse", state: "withheld", version: "3" };
  let page = { ...room, head: "1", revision: "3", messages, requests: [request] };
  let authorized = true;
  let checkedBoth = false;
  const { user, wake } = mount((uri) => {
    if (uri.pathname.endsWith("/private")) {
      if (uri.searchParams.getAll("request").length === 2) checkedBoth = true;
      return Response.json(authorized ? [{ request_id: "r", revision: "1", content: "Private total" }] : []);
    }
    if (uri.pathname.endsWith("/messages")) return Response.json(page);
    return Response.json({ conversations: [room] });
  });
  await user.click(await screen.findByRole("button", { name: "Continue privately" }));
  await user.type(await screen.findByLabelText("Private message"), "Which invoice?");
  page = { ...page, revision: "4", requests: [request, { ...request, id: "r2", bot_id: "finance" }] };
  await wake();
  await waitFor(() => expect(checkedBoth).toBe(true));
  expect(screen.getByLabelText("Private message")).toHaveValue("Which invoice?");
  authorized = false;
  act(() => window.dispatchEvent(new Event("online")));
  await waitFor(() => expect(screen.queryByLabelText("Private message")).toBeNull());
  expect(screen.queryByText("Private total")).toBeNull();
  expect(screen.getByText("Check orders")).toBeVisible();
  page = { ...page, requests: [] };
  await wake();
  await waitFor(() => expect(screen.queryAllByText(/Couldn’t share/)).toHaveLength(0));
});

it("checks the audience of the exact message and keeps private bot answers local", async () => {
  const messages = [
    {id:"m1", seq:"1", author_id:"7", content:"How many?"},
    {id:"m2", seq:"2", author_id:"7", bot_id:"warehouse", request_id:"q", content:"One order."},
  ];
  const checks = [];
  const {user} = mount(uri => {
    if (uri.pathname.endsWith("/visibility")) {
      const id = uri.searchParams.get("message");
      checks.push(id);
      return Response.json({scope:id==="m2"?"bot":"message", people:room.members});
    }
    if (uri.pathname.endsWith("/private")) return Response.json([{request_id:"q",revision:"1",content:"Private amount"}]);
    if (uri.pathname.endsWith("/messages")) return Response.json({...room,head:"2",messages,requests:[
      {id:"q",bot_id:"warehouse",message_id:"m1",state:"answered"},
    ]});
    return Response.json({conversations:[room]});
  });
  await screen.findByText("Private amount");
  const buttons = screen.getAllByRole("button", {name:"Who can see this?"});
  expect(buttons).toHaveLength(3);
  for (const [i,text] of [/when the message was sent/, /the data behind its answer/, /Only you/].entries()) {
    await user.click(buttons[i]);
    const dialog = within(screen.getByRole("dialog", {name:"Who can see this?"}));
    expect(await dialog.findByText(text)).toBeVisible();
    await user.click(dialog.getByRole("button", {name:"Close"}));
  }
  expect(checks).toEqual(["m1","m2"]);
});

it("adds the member's primary bot and stops addressing it on pause", async () => {
  let page = room;
  const commands = [];
  const { user } = mount((uri, init) => {
    if (uri.pathname.endsWith("/bots")) {
      const command = JSON.parse(init.body);
      commands.push(command);
      page = { ...room, version: "v" + commands.length, bots: [...room.bots, { id: "primary_7", added_by: "7", paused: command.action === "pause" }] };
      return Response.json({ updated: true });
    }
    return Response.json(uri.pathname.endsWith("/messages") ? page : { conversations: [page] });
  });
  await user.click(await screen.findByRole("button", { name: /2 people/ }));
  await user.selectOptions(screen.getByLabelText("Choose a bot"), "primary_7");
  await user.click(screen.getByRole("button", { name: "Add bot" }));
  await waitFor(() => expect(commands).toEqual([{ version: "a", action: "join", bot_id: "primary_7" }]));
  await waitFor(() => expect(screen.getAllByRole("button", { name: "Pause" })).toHaveLength(2));
  await user.click(screen.getAllByRole("button", { name: "Pause" })[1]);
  await screen.findByText("My bot · Paused");
  expect(commands[1]).toEqual({ version: "v1", action: "pause", bot_id: "primary_7" });
  await user.keyboard("{Escape}");
  expect(within(screen.getByLabelText("Address message")).queryByText("My bot")).toBeNull();
});
