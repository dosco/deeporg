import React from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import AccessPlanner from "./AccessPlanner";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = "/api/v1/accounts/9007199254740993/";
const instruction = "Give Casey the Ticket status report for one hour and one use. Keep the profile unchanged.";
const review = {
  can_decide: true, title: "Review Ticket status", review: "proof", draft: { kind: "temporary", limit: 1 },
  effects: [
    { label: "Recipient", text: "casey@example.test (membership 42)" },
    { label: "Limits", text: "One use before 2030-01-03T10:25:00Z." },
    { label: "Access added", text: "The recipient’s profile stays the same." },
  ],
};
const item = { id: "apr_access_example", hash: "bound", status: "pending",
  summary: { text: review.title }, preview: { kind: "permissions", effects: review.effects } };

function start({ result = { permission_reviews: [review] }, pending = item, decision = { status: "executed" } } = {}) {
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    const method = options.method || "GET";
    calls.push([url, method, options.body && JSON.parse(options.body)]);
    if (url === base + "agent") return Response.json(result);
    if (url === base + "access/requests") return Response.json({ id: item.id });
    if (url !== base + "agent/approvals/" + item.id) throw Error("Wrong URL");
    if (method === "GET") return Response.json(pending);
    if (!decision) throw Error("lost connection");
    return Response.json(decision);
  }));
  render(<QueryClientProvider client={new QueryClient()}><AccessPlanner account="9007199254740993" admin /></QueryClientProvider>);
  fireEvent.change(screen.getByRole("textbox"), { target: { value: instruction } });
  fireEvent.click(screen.getByRole("button", { name: "Check access and preview" }));
  return calls;
}

it.each(["answered", "error", "needs_clarification"])("keeps errors out of the approval path even with a partial %s response", async status => {
  const calls = start({ result: { status, errors: [{ message: "provider diagnostic" }],
    answer: "Unverified answer", permission_reviews: [review] } });
  expect(await screen.findByRole("alert")).toHaveTextContent("Nothing changed");
  expect(screen.getByRole("alert")).toHaveTextContent("Account access and teams");
  expect(screen.getByRole("textbox")).toHaveValue(instruction);
  expect(screen.queryByText(/provider diagnostic|Unverified answer/)).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Approve one view" })).not.toBeInTheDocument();
  expect(calls).toHaveLength(1);
});

it("only applies the same reviewed change after an explicit human approval", async () => {
  const calls = start();
  const action = await screen.findByRole("button", { name: "Approve one view" });
  expect(calls).toEqual([[base + "agent", "POST", { instruction, permissions_only: true }]]);
  expect(screen.getByText(/casey@example.test/)).toBeVisible();
  expect(screen.getByText(/One use before/).querySelector("time")).toHaveAttribute("datetime", "2030-01-03T10:25:00Z");
  await userEvent.click(action);
  expect(await screen.findByRole("status")).toHaveTextContent("Approved");
  expect(calls.slice(1)).toEqual([
    [base + "access/requests", "POST", { draft: review.draft, review: review.review }],
    [base + "agent/approvals/" + item.id, "GET", undefined],
    [base + "agent/approvals/" + item.id, "POST", { decision: "approve", hash: item.hash }],
  ]);
  expect(screen.queryByRole("button", { name: "Approve one view" })).toBeNull();
});

it("shows the preview as the next step and drops it as soon as the job changes", async () => {
  const calls = start();
  await screen.findByRole("button", { name: "Approve one view" });
  expect(screen.queryByRole("textbox")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Change details" }));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Who would lose access?" } });
  expect(screen.queryByRole("region", { name: "Access review" })).toBeNull();
  expect(calls).toHaveLength(1);
});

it.each([
  { ...item, status: "expired" }, { ...item, id: "another" }, { ...item, hash: "" },
  { ...item, summary: { text: "A different request" } },
  { ...item, preview: { kind: "permissions", effects: [...review.effects, { label: "More", text: "Everyone" }] } },
  { ...item, preview: { kind: "permissions", effects: [{ label: "Recipient", text: "different" }, ...review.effects.slice(1)] } },
])("stops if the current request is different or unavailable %#", async pending => {
  const calls = start({ pending });
  await userEvent.click(await screen.findByRole("button", { name: "Approve one view" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Check the decision in Inbox");
  expect(calls).toHaveLength(3);
  expect(screen.queryByRole("button", { name: "Approve one view" })).toBeNull();
});

it("does not retry a lost decision response or claim success", async () => {
  const calls = start({ decision: null });
  await userEvent.click(await screen.findByRole("button", { name: "Approve one view" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Check the decision in Inbox");
  expect(screen.queryByRole("status")).toBeNull();
  expect(calls).toHaveLength(4);
});

it("keeps a different reviewer's decision in Inbox", async () => {
  const calls = start({ result: { permission_reviews: [{ ...review, can_decide: false }] } });
  await userEvent.click(await screen.findByRole("button", { name: "Request approval" }));
  expect(await screen.findByRole("status")).toHaveTextContent("Access stays the same until approved");
  expect(calls).toHaveLength(2);
});

it("shows a clarification without inventing a decision", async () => {
  const calls = start({ result: { answer: "Which Casey? Please include the full email address." } });
  expect(await screen.findByRole("status")).toHaveTextContent("Which Casey?");
  expect(screen.queryByRole("region", { name: "Access review" })).toBeNull();
  expect(calls).toHaveLength(1);
});

it("sends a whole-profile change to Inbox for a separate review", async () => {
  const calls = start({ result: { permission_reviews: [{ ...review, draft: { kind: "profile_source" } }] } });
  await userEvent.click(await screen.findByRole("button", { name: "Send to Inbox for review" }));
  expect(screen.getByText(/whole profile/)).toBeVisible();
  expect(await screen.findByRole("status")).toHaveTextContent("until approved");
  expect(calls).toHaveLength(2);
});

it("keeps private data behind an explicit open and clears it on tab changes", async () => {
  const grant = { id: "grant", authority: 2, expires_at: Math.floor(Date.now() / 1000) + 180 };
  const calls = start({ result: { permission_reviews: [{ panel_action: "open", title: "Open shipment", draft: grant }] } });
  const open = await screen.findByRole("button", { name: "Open private report" });
  expect(calls).toHaveLength(1);
  fetch.mockImplementationOnce(async (url, options) => {
    expect(url).toBe(base + "access/grants/use");
    expect(JSON.parse(options.body)).toEqual({ id: "grant", authority: 2, action: "open", request_id: expect.any(String) });
    return Response.json({ data: { status: "Sensitive" } });
  });
  await userEvent.click(open);
  expect(await screen.findByText("Sensitive")).toBeVisible();
  fireEvent(document, new Event("visibilitychange"));
  expect(screen.queryByText("Sensitive")).toBeNull();
  expect(screen.queryByRole("button", { name: "Open private report" })).toBeNull();
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("sends only a confirmed review to the existing account endpoint", async () => {
  const draft = { id: "grant", action: "review", decision: { choice: "ask", reason: "Project finished" }, review: "proof" };
  const calls = start({ result: { permission_reviews: [{ panel_action: "follow_up", title: "Check in", draft }] } });
  const ask = await screen.findByRole("button", { name: "Send follow-up" });
  expect(calls).toHaveLength(1);
  fetch.mockImplementationOnce(async (url, options) => {
    expect(url).toBe(base + "account-access/grants");
    expect(JSON.parse(options.body)).toEqual(draft);
    return Response.json({ grant: {} });
  });
  await userEvent.click(ask);
  expect(await screen.findByText(/Follow-up recorded/)).toBeVisible();
  expect(fetch).toHaveBeenCalledTimes(2);
});

it.each(["answered", "needs_clarification"])("shows the checked memory setting beside the right bot when %s", async status => {
  start({ result: { status, answer: "I checked both.", permission_checks: [
    { kind: "bot", person: "Dispatch", memory: "off" },
    { kind: "bot", person: "Primary bot", memory: "available" },
    { kind: "bot", person: "Sales", memory: "unavailable" },
  ] } });
  expect(await screen.findByText("Primary bot can save memories for you in a new chat.")).toBeVisible();
  expect(screen.getByText("Dispatch has memory turned off for you.")).toBeVisible();
  expect(screen.getByText("Sales has no verified memory access for you.")).toBeVisible();
});

it("uses a short clarification to recheck the whole job without resending agent text", async () => {
  const calls = start({ result: { status: "needs_clarification", answer: "Which Casey? Private review text." } });
  expect(await screen.findByRole("status")).toHaveTextContent("Which Casey?");
  const box = screen.getByRole("textbox", { name: "Add or correct a detail" });
  expect(box).toHaveValue("");
  fireEvent.change(box, { target: { value: "I mean casey@example.test" } });
  expect(screen.getByText(instruction)).toBeVisible();
  fetch.mockImplementationOnce(async (url, options) => {
    calls.push([url, options.method, JSON.parse(options.body)]);
    return Response.json({ permission_reviews: [review] });
  });
  await userEvent.click(screen.getByRole("button", { name: "Check access and preview" }));
  expect(await screen.findByRole("button", { name: "Approve one view" })).toBeVisible();
  expect(calls.slice(1)).toEqual([[base + "agent", "POST", {
    instruction: instruction + "\nI mean casey@example.test", permissions_only: true,
  }]]);
});

it("immediately retires a preview during a correction and drops the request on reset", async () => {
  const calls = start();
  await userEvent.click(await screen.findByRole("button", { name: "Change details" }));
  expect(screen.queryByRole("button", { name: "Approve one view" })).toBeNull();
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Actually 20 minutes" } });
  await userEvent.click(screen.getByRole("button", { name: "Edit full request" }));
  expect(screen.getByRole("textbox")).toHaveValue(instruction + "\nActually 20 minutes");
  expect(screen.queryByRole("region", { name: "Access review" })).toBeNull();
  expect(calls).toHaveLength(1);
});
