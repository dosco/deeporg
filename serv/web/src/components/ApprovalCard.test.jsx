import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ApprovalCard } from "./ApprovalCard";
import { decideApproval, fetchApproval } from "@/services/agent";

vi.mock("@/services/agent", () => ({ decideApproval: vi.fn(), fetchApproval: vi.fn() }));

afterEach(cleanup);

const approved = {
  id: "apr_goal_interrupted", hash: "reviewed", status: "approved",
  result: { resumeAfter: "2000-01-01T00:00:00Z" },
  expires_at: "2100-01-01T00:00:00Z",
  preview: { kind: "goal", cost: "1", steps: [{
    source: "main", table: "orders", id: "42", action: "ship", cost: "1",
    before: { status: '"paid"' }, after: { status: '"shipped"' },
  }] },
};

it("puts the Blueprint plan decision before the optional step details", async () => {
  const user = userEvent.setup();
  const decide = vi.fn(async () => ({ status: "executed" }));
  render(<ApprovalCard approval={{ ...approved, origin: "blueprint", status: "pending",
    result: null, summary: "Ship order 42" }} onDecision={decide} />);
  const action = screen.getByRole("button", { name: "Approve plan" });
  const details = screen.getByText("Planned steps and checks");
  expect(screen.getByText("Ship order 42")).toBeVisible();
  expect(action.compareDocumentPosition(details) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.getByLabelText("Planned changes")).not.toBeVisible();
  await user.click(details);
  expect(screen.getByLabelText("Planned changes")).toBeVisible();
  expect(decide).not.toHaveBeenCalled();
  await user.click(action);
  expect(decide).toHaveBeenCalledExactlyOnceWith("approve");
});

it.each([[false, "Resume plan"], [true, "Check committed steps"]])("recovers through the owner review with expired=%s", async (expired, label) => {
  const decide = vi.fn(async () => ({ status: "executed", result: { completed: approved.preview.steps } }));
  const approval = expired ? { ...approved, expires_at: "2001-01-01T00:00:00Z" } : approved;
  render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Reject" })).toBeNull();
  if (expired) expect(screen.getByText(/No further changes/)).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: label }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("resume");
  expect(screen.getByText("Committed")).toBeVisible();
  expect(screen.queryByRole("button", { name: label })).toBeNull();
});

it("resumes only the original policy plan after a partial change", async () => {
  const decide = vi.fn(async () => ({ status: "executed", result: { completed: approved.preview.steps } }));
  const approval = { ...approved, status: "failed", result: { canResume: true, completed: [] } };
  render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(screen.queryByRole("button", { name: "Find a replacement plan" })).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Resume reviewed steps" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("resume");
  expect(screen.getByText("Committed")).toBeVisible();
});

it("does not offer a takeover while the current attempt is live", () => {
  render(<ApprovalCard approval={{ ...approved, result: { resumeAfter: approved.expires_at } }} onDecision={vi.fn()} />);
  expect(screen.getByRole("status")).toHaveTextContent("current attempt");
  expect(screen.queryByRole("button", { name: "Resume plan" })).toBeNull();
});

it("rechecks a lost approval response and waits for the owner before resuming", async () => {
  fetchApproval.mockResolvedValueOnce({ status: "pending" }).mockResolvedValueOnce(approved);
  decideApproval.mockRejectedValueOnce(new Error("lost response")).mockResolvedValueOnce({
    status: "executed", result: { completed: approved.preview.steps },
  });
  render(<ApprovalCard approval={{ ...approved, status: undefined, result: null }} account="ours" />);
  await userEvent.click(await screen.findByRole("button", { name: "Approve" }));
  const resume = await screen.findByRole("button", { name: "Resume plan" });
  expect(decideApproval).toHaveBeenCalledExactlyOnceWith(approved.id, "approve", approved.hash, "ours");
  await userEvent.click(resume);
  expect(decideApproval).toHaveBeenLastCalledWith(approved.id, "resume", approved.hash, "ours");
  expect(await screen.findByText("Committed")).toBeVisible();
});

it("shows every step and distinguishes confirmed commits from an uncertain result", async () => {
  const steps = Array.from({ length: 4 }, (_, i) => ({
    source: "main", schema: "sales", table: "orders", id: "9007199254740993",
    action: "dispatch" + i, cost: "1", before: { status: '"new"', owner: "71" }, after: { status: '"done"' },
  }));
  const decide = vi.fn(async () => ({
    status: "failed", error: "Check the source before continuing.",
    result: { completed: steps.slice(0, 2), unconfirmed: steps[2] },
  }));
  render(<ApprovalCard approval={{ id: "apr_goal_a", query: "query @goal { orders(id:$id,want:{status:\"done\"}) }",
    preview: { kind: "goal", steps, cost: "4", available: true } }} onDecision={decide} />);
  expect(screen.getAllByRole("listitem")).toHaveLength(4);
  expect(screen.getByText(/4\. dispatch3/)).toBeVisible();
  expect(screen.getByText(/Total cost 4/)).toBeVisible();
  for (const value of ["main.sales.orders · ID 9007199254740993", 'status "new" → "done"', "owner 71 (required)"]) {
    expect(screen.getAllByText(value)).toHaveLength(4);
  }
  expect(screen.queryByText(/trial run/i)).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Approve" }));
  expect(decide).toHaveBeenCalledWith("approve");
  expect(screen.getAllByText("Committed")).toHaveLength(2);
  expect(screen.getByText("Commit unconfirmed")).toBeVisible();
  expect(screen.getByText(/Check the source/)).toBeVisible();
  expect(screen.queryByText(/nothing was applied/i)).toBeNull();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("allows rejection when the goal preview is unavailable", async () => {
  const decide = vi.fn(async () => ({ status: "rejected" }));
  render(<ApprovalCard approval={{ id: "apr_goal_b" }} onDecision={decide} />);
  expect(screen.getByRole("alert")).toHaveTextContent("unavailable");
  expect(screen.getByRole("button", { name: "Approve" })).toBeDisabled();
  await userEvent.click(screen.getByRole("button", { name: "Reject" }));
  expect(decide).toHaveBeenCalledWith("reject");
});

it("shows the exact external write and identity and avoids a false rollback claim", async () => {
  const args = '{"ticket":43,"title":"Close issue"}';
  const decide = vi.fn(async () => ({ status: "failed", error: "Check the provider before trying again." }));
  render(<ApprovalCard approval={{ id: "apr_mcp_a", summary: "Run update_ticket", query: "internal binding", preview: {
    kind: "mcp", tool: "update_ticket", server: "https://tickets.example/mcp", connection: "account", arguments: args,
  } }} onDecision={decide} />);
  for (const text of [args, "update_ticket", "https://tickets.example/mcp", "Shared in this account"]) expect(screen.getByText(text)).toBeVisible();
  expect(screen.queryByText("internal binding")).toBeNull();
  expect(decide).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Approve and send" }));
  expect(decide).toHaveBeenCalledWith("approve");
  expect(await screen.findByText(/Check the provider/)).toBeVisible();
  expect(screen.queryByText(/nothing was applied/)).toBeNull();
});

it("waits for the owner to resume a still valid Blueprint route", async () => {
  const approval = { ...approved, status: "failed", result: { canRepair: true } };
  const decide = vi.fn().mockResolvedValueOnce({
    ...approval, repair: { status: "resume", canResume: true },
  }).mockResolvedValueOnce({ status: "executed", result: { completed: approved.preview.steps } });
  render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(screen.queryByText("Resume reviewed steps")).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Find a replacement plan" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("repair");
  await userEvent.click(await screen.findByRole("button", { name: "Resume reviewed steps" }));
  expect(decide).toHaveBeenLastCalledWith("resume");
  expect(screen.getByText("Committed")).toBeVisible();
});

it("reviews the replacement after a partial commit and waits for its separate approval", async () => {
  const [ship] = approved.preview.steps;
  const accept = { ...ship, action: "accept" };
  const express = { ...ship, action: "express", cost: "4" };
  const replacement = {
    id: "apr_goal_repair", hash: "separate", status: "pending",
    preview: { kind: "goal", cost: "4", steps: [express],
      repair: { completed: [accept], removed: [ship], added: [1], previousCost: 1 } },
  };
  const decide = vi.fn(async () => ({
    status: "failed", result: { canRepair: true, completed: [accept] },
    repair: { status: "review", replacement },
  }));
  fetchApproval.mockResolvedValueOnce(replacement);
  decideApproval.mockClear().mockResolvedValueOnce({
    status: "executed", result: { verified: true, completed: [express] },
  });
  render(<ApprovalCard account="ours" approval={{
    ...approved, status: "failed", result: { canRepair: true, completed: [accept] },
    preview: { ...approved.preview, steps: [accept, ship] },
  }} onDecision={decide} />);
  await userEvent.click(screen.getByRole("button", { name: "Find a replacement plan" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("repair");
  expect(await screen.findByText("Review the replacement plan")).toBeVisible();
  expect(screen.getByRole("list", { name: "Committed in the previous plan" })).toHaveTextContent("accept");
  expect(screen.getByRole("list", { name: "Removed from the previous plan" })).toHaveTextContent("ship");
  expect(screen.getByText("Added in this plan")).toBeVisible();
  expect(decideApproval).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Approve" }));
  expect(decideApproval).toHaveBeenCalledExactlyOnceWith(replacement.id, "approve", replacement.hash, "ours");
  expect(await screen.findByText("Requested state verified")).toBeVisible();
});

const accessApproval = {
  id: "apr_access_test", hash: "reviewed", summary: "Review Ticket status",
  preview: { kind: "permissions", effects: [
    { label: "Recipient", text: "Membership 42" },
    { label: "Limits", text: "One use before Friday." },
  ] },
};

it("keeps permission details private when the current review is unavailable", async () => {
  fetchApproval.mockRejectedValueOnce(new Error("Review unavailable"));
  render(<ApprovalCard approval={accessApproval} account="17" />);
  expect(screen.queryByText("Membership 42")).toBeNull();
  expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
  expect(screen.queryByText("Membership 42")).toBeNull();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("shows the access decision and preserves an uncertain outcome", async () => {
  const decide = vi.fn(async () => ({ status: "failed", error: "Check current access before preparing a new request." }));
  render(<ApprovalCard approval={accessApproval} onDecision={decide} />);
  expect(screen.getByText("Membership 42")).toBeVisible();
  expect(screen.getByText("One use before Friday.")).toBeVisible();
  await userEvent.click(screen.getByRole("button", { name: "Approve" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("approve");
  expect(await screen.findByText(/Check current access/)).toBeVisible();
  expect(screen.queryByText(/nothing was applied/i)).toBeNull();
});

it("requires a fresh confirmation for a change to the entire profile", async () => {
  const user = userEvent.setup();
  const decide = vi.fn(async () => ({ status: "executed" }));
  const approval = { id: "apr_access_example", hash: "first", status: "pending", preview: { kind: "permissions", shared_profile: true } };
  const { rerender } = render(<ApprovalCard approval={approval} onDecision={decide} />);
  expect(screen.getByText(/This changes the whole profile/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Reject request" })).toBeEnabled();
  await user.click(screen.getByRole("button", { name: "Review profile change" }));
  expect(decide).not.toHaveBeenCalled();
  rerender(<ApprovalCard approval={{ ...approval, hash: "second" }} onDecision={decide} />);
  expect(screen.queryByRole("button", { name: "Approve for whole profile" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Review profile change" }));
  await user.click(screen.getByRole("button", { name: "Approve for whole profile" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("approve");
});

it("checks the receipt for an interrupted insert", async () => {
  const decide = vi.fn(async () => ({ status: "executed", result: { receipt: { replay: true } } }));
  render(<ApprovalCard approval={{ id: "apr_insert", status: "approved", result: { canCheckCommit: true } }} onDecision={decide} />);
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  await userEvent.click(screen.getByRole("button", { name: "Check if the change committed" }));
  expect(decide).toHaveBeenCalledExactlyOnceWith("check_commit");
  expect(await screen.findByText("Approved and applied.")).toBeVisible();
});

const scenarioApproval = {
  id: "apr_example", hash: "reviewed", variables: { id: 2, amount: 250 }, preview: { kind: "scenario", available: true, rows: 1 },
  decision_history: {
    selection: "credit", rationale: "Protect margin", events: [{ kind: "proposed" }],
    comparison: {
      baseline: { name: "baseline", metrics: [{ name: "target", label: "Debt", total: "500", check: { operator: "at_most", target: "300", met: false, gap: "200" } }] },
      options: [{ name: "credit", eligible: true, metrics: [{ name: "target", total: "250", delta: "-250" }] }],
      trials: 1, total: 3, complete: false, best: "credit",
    },
  },
};

it("shows the comparison and sends only the owner's note with the choice", async () => {
  const decide = vi.fn(async () => ({ status: "rejected" }));
  render(<ApprovalCard approval={scenarioApproval} onDecision={decide} />);
  expect(screen.getByText("No change")).toBeVisible();
  expect(screen.getByText('{"id":2,"amount":250}')).toBeVisible();
  expect(screen.getByText("Misses by 200")).toBeVisible();
  expect(screen.getByText(/Other combinations may be better/)).toBeVisible();
  await userEvent.type(screen.getByRole("textbox", { name: /Decision reason/ }), "Recheck payment");
  await userEvent.click(screen.getByRole("button", { name: "Reject" }));
  expect(decide).toHaveBeenCalledWith("reject", "Recheck payment");
});

it("withholds scenario approval after losing access to decision history", async () => {
  fetchApproval.mockResolvedValueOnce({ status: "pending", hash: "reviewed" });
  render(<ApprovalCard approval={scenarioApproval} />);
  expect(await screen.findByRole("alert")).toHaveTextContent("comparison is unavailable");
  expect(screen.getByRole("button", { name: "Approve" })).toBeDisabled();
  expect(screen.queryByText("Protect margin")).toBeNull();
});

it("separates projections from a confirmed commit and follow-up miss", () => {
  const events = [{ kind: "committed", receipt: { id: "tx12" } }, { kind: "miss", actual: "320", difference: "70" }];
  render(<ApprovalCard approval={{ ...scenarioApproval, status: "executed", decision_history: { ...scenarioApproval.decision_history, events } }} onDecision={vi.fn()} />);
  expect(screen.getByText("Receipt tx12")).toBeVisible();
  expect(screen.getByText(/Observed 320/)).toHaveTextContent("Difference from projection 70");
  expect(screen.queryByRole("textbox")).toBeNull();
});

it("shows repeated observations and links a proposed recovery without implying it ran", () => {
  const reading = { name: "limit1", label: "Revenue", unit: "cents", projected: "1750000", actual: "1650000", difference: "-100000", check: { operator: "at_least", target: "1700000", met: false, gap: "50000" } };
  const history = {
    ...scenarioApproval.decision_history, monitor: { checks: 3, every_hours: 2, recover: true }, recovery_approval: "apr_draft",
    events: [{ kind: "hit", measures: [{ ...reading, actual: "1750000", difference: "0", check: { ...reading.check, met: true, gap: "0" } }] }, { kind: "miss", measures: [reading] }],
    due_at: "2027-01-01T12:00:00Z",
  };
  render(<ApprovalCard approval={{ ...scenarioApproval, status: "executed", expect: "Overdue below 300", outcome: { status: "miss" }, decision_history: history }} onDecision={vi.fn()} />);
  expect(screen.queryByText(/measured undefined/)).toBeNull();
  expect(screen.getByText(/2 of 3 checks/)).toBeVisible();
  expect(screen.getByText(/Missed by 50,000 cents/)).toBeVisible();
  expect(screen.getByText(/Difference -100,000/)).toBeVisible();
  expect(screen.getByText(/Recovery proposed · apr_draft/)).toBeVisible();
  expect(screen.getByText(/The recovery has its own review/)).toBeVisible();
  expect(screen.queryByText(/Next check due/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("identifies a recovery before the owner approves it", () => {
  const history = { ...scenarioApproval.decision_history, recovery_of: "apr_parent", monitor: { every_hours: 1, checks: 4, recover: true } };
  render(<ApprovalCard approval={{ ...scenarioApproval, decision_history: history }} onDecision={vi.fn()} />);
  expect(screen.getByText("Recovery for decision apr_parent")).toBeVisible();
  expect(screen.getByText(/Any change requires fresh approval/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Approve" })).toBeEnabled();
});
