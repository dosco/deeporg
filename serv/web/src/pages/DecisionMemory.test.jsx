import React from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";
import { DecisionMemory, RuleQueue, useInboxRules } from "./DecisionMemory";
import { ReviewInbox } from "./Reviews";
import Inbox from "./Inbox";
import { ConsoleProvider } from "../components/Layout/console-context";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const detail = { route: "Finance", team: "Finance", question: "Which subscriptions count toward MRR?",
  options: ["Only active subscriptions", "Active and past_due subscriptions"], counts: [3, 0], answer: "Only active subscriptions",
  metric: "MRR", calculation: "sum of mrr_cents on subscriptions where status = active", cases: 3, contributors: 2 };
const rule = { id: "rule_1", version: "one", kind: "rule", status: "suggested", detail, actions: ["draft_rule", "assist_rule", "dismiss_rule"] };
const decision = { id: "question_1", version: "v2", kind: "decision", status: "completed", title: detail.question, created_at: "2026-01-01",
  thread_id: "t1", detail: { ...detail, rule_team: "Finance", consent: "pin" }, actions: ["share_decision", "keep_case"] };

function Queue() {
  const query = useInboxRules("b", true);
  return <RuleQueue query={query} />;
}

function show(element, rows, reply = () => ({})) {
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, req) => {
    const { query, variables } = JSON.parse(req.body);
    if (query.startsWith("mutation")) commands.push(variables);
    const result = query.startsWith("mutation") ? reply(variables.input) : rows.filter((r) => r.kind === variables?.kind);
    return Response.json({ data: { gj_review: result } });
  }));
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter>{element}</MemoryRouter></QueryClientProvider>);
  return commands;
}

it("only contributes after showing the exact scope, question, choices and answer", async () => {
  const user = userEvent.setup();
  const commands = show(<DecisionMemory identityKey="a" />, [decision]);
  expect(await screen.findByText(/Choices · Only active subscriptions/)).toBeVisible();
  expect(screen.getByText(/with Finance experts/)).toBeVisible();
  expect(commands).toEqual([]);
  await user.click(screen.getByRole("button", { name: "Share for review" }));
  expect(commands).toEqual([{ id: decision.id, input: { action: "share_decision", expected_version: "v2", target: "pin" } }]);
});

it("keeps the model note editable and separates replay, endorsement and publication", async () => {
  const user = userEvent.setup();
  const rows = [rule];
  const commands = show(<Queue />, rows, ({ action, value }) => {
    if (action === "assist_rule") return { detail: { draft: "What about trials?" } };
    const [status, actions] = {
      draft_rule: ["draft", ["validate_rule"]], validate_rule: ["validated", ["endorse_rule"]],
      endorse_rule: ["endorsed", ["publish_rule"]], publish_rule: ["published", []],
    }[action];
    rows[0] = { ...rule, status, version: status, actions, detail: { ...detail, note: value } };
    return { version: status, status, detail: { prior: "$19,800.00", preview: "$14,600.00" } };
  });
  const click = async (name) => user.click(await screen.findByRole("button", { name }));
  await click("Ask DeepORG to draft");
  const note = await screen.findByDisplayValue("What about trials?");
  expect(commands).toHaveLength(1);
  await user.type(note, " Check this.");
  await click("Save draft");
  expect(commands[1].input.value).toBe("What about trials? Check this.");
  await click("Validate rule");
  expect(await screen.findByText(/Current \$19,800.00 · Proposed \$14,600.00/)).toBeVisible();
  await click("Endorse rule");
  await click("Publish team default");
  expect(commands.map((c) => c.input.expected_version)).toEqual(["one", "one", "draft", "validated", "endorsed"]);
  await waitFor(() => expect(screen.queryByText("Team rules")).toBeNull());
});

it("shows dissent and withholds publishing controls", async () => {
  show(<Queue />, [{ ...rule, status: "conflict", actions: [], detail: { ...detail, counts: [2, 1], answer: "" } }]);
  expect(await screen.findByText(/Answers differ/)).toBeVisible();
  expect(screen.getByText("1 of 3")).toBeVisible();
  expect(screen.queryByRole("button")).toBeNull();
});

it("keeps the reviewer in charge when a matching rule exists", async () => {
  const row = { ...decision, kind: "question", direction: "incoming", status: "needs_review", actions: ["answer"],
    detail: { ...detail, guidance: detail.answer, answer: "" }, expires_at: "2027-01-01" };
  const commands = show(<ReviewInbox query={{ data: [row] }} />, []);
  expect(screen.getByText(/Team guidance/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Send answer" })).toBeDisabled();
  expect(commands).toEqual([]);
});

it("keeps an actionable rule visible in an otherwise empty Inbox", async () => {
  const bootstrap = { workspaces: [{ id: "user", capabilities: ["gj_review"] }] };
  show(<ConsoleProvider value={{ bootstrap }}><Inbox /></ConsoleProvider>, [rule]);
  expect(await screen.findByText(detail.question)).toBeVisible();
  expect(screen.queryByText("Nothing here yet")).toBeNull();
});

it("prevents endorsing an unsaved change to the expert note", async () => {
  const user = userEvent.setup();
  show(<Queue />, [{ ...rule, status: "validated", actions: ["endorse_rule", "draft_rule", "validate_rule"] }]);
  const input = await screen.findByRole("textbox", { name: /Note for experts/ });
  await user.type(input, "Check paused plans.");
  expect(screen.getByRole("button", { name: "Endorse rule" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Revise draft" })).toBeEnabled();
});
