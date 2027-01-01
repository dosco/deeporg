import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { fetchJSON } from "@/services/graphql";
import { PermissionReview } from "./PermissionReview";

vi.mock("@/services/graphql", () => ({ fetchJSON: vi.fn() }));
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

const review = {
  title: "Review status access",
  effects: [
    { label: "Access added", text: "Maya can open the fixed report five times." },
    { label: "Work that stops", text: "One bounded task loses permission." },
  ],
  draft: { kind: "temporary", person: "maya@example.test", report: "fixed" },
  review: "reviewed",
};

it("sends only the reviewed draft after an explicit request", async () => {
  fetchJSON.mockResolvedValue({ id: "apr_access_test" });
  render(<PermissionReview review={review} />);
  expect(screen.getByText("Work that stops")).toBeVisible();
  expect(fetchJSON).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Request approval" }));
  expect(await screen.findByRole("status")).toHaveTextContent("Sent to Inbox");
  expect(fetchJSON).toHaveBeenCalledExactlyOnceWith("/api/v1/access/requests", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ draft: review.draft, review: review.review }),
  });
});

it("shows stale-preview feedback without claiming a request was sent", async () => {
  fetchJSON.mockRejectedValue(new Error("Access changed. Ask for a fresh preview."));
  render(<PermissionReview review={review} />);
  await userEvent.click(screen.getByRole("button", { name: "Request approval" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Ask for a fresh preview.");
  expect(screen.queryByRole("status")).toBeNull();
});
