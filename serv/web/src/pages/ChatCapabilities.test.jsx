import React from "react";
import { act, cleanup, render, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { BrowserRouter, useLocation } from "@/app/router";
import { ConsoleProvider } from "@/components/Layout/console-context";
import AgentChat from "./AgentChat";
import Bots from "./Bots";

let client;
afterEach(() => {
  cleanup();
  client.clear();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
  sessionStorage.clear();
});

function Route() {
  return useLocation().pathname === "/user/bots" ? <Bots /> : <AgentChat />;
}

function chat({ answer, oauth, cancelled, changed, shared, admin, stale, expired, managed } = {}) {
  const user = userEvent.setup();
  const writes = [];
  const thread = { id: "th_one", channel: "web", owner_ref: "alice", title: "Incidents" };
  const item = { kind: "mcp", scope: "account", target: "all", name: "Tickets", id: "a", version: "1", auth: oauth ? "oauth" : "bearer", url: "https://tickets.example/mcp" };
  if (managed) Object.assign(item, { scope: "personal", blocked: "managed_only" });
  if (shared) Object.assign(item, { credential_scope: "account", connection_locked: !admin });
  if (expired) Object.assign(item, { revision: "1", tools: ["read_ticket"], connected: true, health: { status: "sign_in" } });
  const messages = [
    { id: "q1", role: "user", content: "Check my tickets" },
    { id: "a1", role: "assistant", response: { status: "blocked", answer: "I need ticket access.",
      connection_request: { id: "a", version: stale ? "0" : "1" },
      capability_usage: [{ kind: "knowledge", name: "On-call guide", scope: "account" },
        { kind: "mcp", name: "Wiki", credential_scope: "account", tool: "find_runbook", status: "answered" }],
      skills: [{ name: "Handoff" }],
    } },
  ];
  const bootstrap = { identity: { user_ref: "alice" } };
  if (oauth) {
    window.history.replaceState(null, "", cancelled ? "/user/bots?error=access_denied&state=test" : "/user/bots?code=temporary&state=test");
    sessionStorage.setItem("mcp-test", JSON.stringify({ accountId: "", continuation: "sealed", id: "a", version: "1",
      chat: { thread: "th_one", bot: "", identity: JSON.stringify([changed ? "bob" : "alice", "", "", ""]) } }));
  } else window.history.replaceState(null, "", "/user/agent?thread=th_one");
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("IntersectionObserver", class { observe() {} unobserve() {} disconnect() {} });
  vi.stubGlobal("fetch", vi.fn(async (url, options = {}) => {
    if (url.endsWith("/agent/status")) return Response.json({ ready: true, threads_enabled: true });
    if (url.endsWith("/access?chat=1")) return Response.json({ items: [
      { ...item, health: item.health?.status, manage: admin, reason: managed ? "managed_only" : shared ? "waiting_admin" : item.connected ? "" : item.revision ? "choose_tools" : "connect" },
      { kind: "skill", name: "Escalate", reason: "custom_only" },
    ] });
    if (url.endsWith("/extensions")) {
      if (options.body) {
        const body = JSON.parse(options.body);
        writes.push(body);
        if (body.action === "recommend") Object.assign(item, { version: "2", status: "recommended" });
        else if (body.action === "select") Object.assign(item, { connected: true, tools: body.tools, revision: "3" });
        else Object.assign(item, { revision: "2", available: ["read_ticket", "delete_ticket"], blocked_tools: ["delete_ticket"], health: { status: "healthy" } });
        return new Response(null, { status: 204 });
      }
      return Response.json({ extensions: [item], editable: ["personal"] });
    }
    if (url.endsWith("/agent") && answer) return answer();
    if (url.endsWith("/agent")) throw Error("Unexpected automatic submission");
    if (window.location.search === "?thread=th_two") {
      return Response.json({ data: { gj_thread: [{ ...thread, id: "th_two" }], gj_thread_message: [{ id: "q2", role: "user", content: "Other conversation" }], gj_artifacts: [] } });
    }
    return Response.json({ data: { gj_thread: [thread], gj_thread_message: messages, gj_artifacts: [] } });
  }));
  client = new QueryClient();
  render(<QueryClientProvider client={client}><ConsoleProvider value={{ bootstrap }}>
    <BrowserRouter><Route /></BrowserRouter>
  </ConsoleProvider></QueryClientProvider>);
  return { user, writes };
}

it("connects privately, checks tool restrictions and restores a draft without submitting", async () => {
  const { user, writes } = chat();
  await user.click(await screen.findByRole("button", { name: "Connect" }));
  const panel = within(await screen.findByRole("dialog"));
  await user.type(await panel.findByLabelText("Bearer token"), "example");
  await user.click(panel.getByRole("button", { name: "Connect" }));
  await user.click(await panel.findByLabelText("read_ticket"));
  expect(panel.getByLabelText(/delete_ticket/)).toBeDisabled();
  await user.click(panel.getByText("Save tools"));
  await waitFor(() => expect(writes).toHaveLength(2));
  await user.click(panel.getByText("Back to chat"));
  await user.click(await screen.findByText("Continue in composer"));
  expect(screen.getByLabelText("Ask a question")).toHaveValue("Check my tickets");
  expect(writes[1]).toMatchObject({ action: "select", revision: "2", tools: ["read_ticket"] });
  expect(global.fetch.mock.calls.some(([url]) => url.endsWith("/agent"))).toBe(false);
  expect(screen.getByText(/Wiki · find runbook · Shared in this account/)).toBeInTheDocument();
  expect(screen.getByText(/On-call guide · Knowledge · Account · Provided as context/)).toBeInTheDocument();
  expect(screen.getByText(/Handoff · Skill · Loaded/)).toBeInTheDocument();
});

it("keeps a late connection request out of a different conversation", async () => {
  let finish;
  const { user } = chat({ answer: () => new Promise(resolve => { finish = resolve; }) });
  await screen.findByRole("button", { name: "Connect" });
  await user.type(screen.getByLabelText("Ask a question"), "Check again{Enter}");
  await waitFor(() => expect(finish).toBeDefined());
  act(() => {
    window.history.replaceState(null, "", "/user/agent?thread=th_two");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(await screen.findByText("Other conversation")).toBeVisible();
  await act(async () => {
    finish(Response.json({ status: "blocked", answer: "Late answer", connection_request: { id: "a", version: "1" } }));
  });
  await waitFor(() => expect(screen.getByLabelText("Ask a question")).toBeEnabled());
  expect(screen.queryByText("Late answer")).toBeNull();
  expect(screen.queryByRole("button", { name: "Connect" })).toBeNull();
});

it("returns from OAuth to the originating thread for tool selection and clears the callback", async () => {
  const { writes } = chat({ oauth: true });
  const panel = within(await screen.findByRole("dialog", { name: "Connection" }));
  expect(await panel.findByLabelText("read_ticket")).toBeInTheDocument();
  expect(window.location.search).toBe("?thread=th_one");
  expect(sessionStorage.getItem("mcp-test")).toBeNull();
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ action: "exchange", id: "a", code: "temporary" });
});

it("returns a cancelled sign-in to the same chat without an exchange", async () => {
  const { writes } = chat({ oauth: true, cancelled: true });
  const panel = within(await screen.findByRole("dialog", { name: "Connection" }));
  expect(await panel.findByText(/Sign-in didn’t finish/)).toBeVisible();
  expect(window.location.search).toBe("?thread=th_one");
  expect(sessionStorage.getItem("mcp-test")).toBeNull();
  expect(writes).toEqual([]);
});

it("rejects a sign-in return under a different identity", async () => {
  const { writes } = chat({ oauth: true, changed: true });
  expect(await screen.findByText(/Sign-in cancelled/)).toBeInTheDocument();
  expect(writes).toEqual([]);
});

it("explains shared ownership and wrong targets without offering personal sign-in", async () => {
  const { user } = chat({ shared: true, expired: true });
  expect(await screen.findByText(/Shared sign-in needs attention/)).toBeVisible();
  expect(screen.queryByText(/Sign in again/)).toBeNull();
  expect(await screen.findByText(/Account admin manages/)).toBeInTheDocument();
  const trigger = screen.getByRole("button", { name: "Capabilities" });
  await user.click(trigger);
  const view = within(await screen.findByRole("region", { name: "Bot capabilities" }));
  await user.click(await view.findByText("Unavailable (1)"));
  expect(view.getByText("Choose a custom bot to use this.")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Connect" })).toBeNull();
  await user.keyboard("{Escape}");
  expect(trigger).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
});

it("sends shared owners to the exact management entry", async () => {
  chat({ shared: true, admin: true });
  expect(await screen.findByText("Manage connection")).toHaveAttribute("href", "/user/bots?extensions=1&connector=a");
});

it("never offers credentials against a changed definition", async () => {
  chat({ stale: true });
  expect(await screen.findByText(/no longer available here/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Connect" })).toBeNull();
});

it("requires a deliberate reconnect for an expired grant", async () => {
  const { user, writes } = chat({ expired: true });
  await user.click(await screen.findByText("Reconnect"));
  const panel = within(await screen.findByRole("dialog"));
  await user.click(await panel.findByText("Reconnect"));
  await user.type(panel.getByLabelText("Bearer token"), "example");
  await user.click(panel.getByText("Connect"));
  expect(await panel.findByLabelText("read_ticket")).toBeInTheDocument();
  expect(writes[0]).toMatchObject({ action: "connect", revision: "1" });
});

it("offers review instead of sign-in when setup requires managed connectors", async () => {
  const { user, writes } = chat({ managed: true });
  await user.click(await screen.findByText("Review recommendation"));
  const panel = within(await screen.findByRole("dialog"));
  await user.click(await panel.findByText("Recommend for account"));
  expect(await panel.findByText(/Sent for account review/)).toBeVisible();
  expect(panel.queryByLabelText("Bearer token")).toBeNull();
  expect(writes).toEqual([{ action: "recommend", version: "1", id: "a" }]);
});
