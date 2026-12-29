import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { ApprovalCard } from "./ApprovalCard";

afterEach(cleanup);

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
