import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ApprovalCard } from "./ApprovalCard";

afterEach(cleanup);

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
