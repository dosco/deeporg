import React from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { ChatReview, ReviewInbox } from "./Reviews";
import { listReviews } from "../services/agent";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const proposal = { id: "question_one", route: "Support", question: "Which comes first?", options: ["Severity", "Deadline"] };
const row = {
  id: proposal.id, kind: "question", direction: "incoming", status: "needs_review", detail: proposal,
  version: "v1", actions: ["answer", "claim", "ask_context"], expires_at: "2027-01-01T00:00:00Z",
};

function show(element) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, req) => {
    const { variables, query } = JSON.parse(req.body);
    if (query.startsWith("mutation")) commands.push(variables);
    return Response.json({ data: { gj_review: query.startsWith("mutation") ? { status: "recorded" } : [row] } });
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
  expect(query).toContain("thread_id: { eq: $thread }");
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
