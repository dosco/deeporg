import React from "react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "@/test/MemoryRouter";
import { afterEach, expect, it, vi } from "vitest";
import { ConsoleProvider } from "@/components/Layout/console-context";
import FirstRoutine from "./FirstRoutine";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it("invalidates the preview on edits and sends only the plan the requester previewed", async () => {
  const calls = [];
  const query = "query { invoices { count_id } }";
  let review;
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    if (options.method !== "POST") return Response.json(url.includes("review=") ? review : { local_reviewers: true, timezone: "Asia/Tokyo", week_start: 3 });
    const body = JSON.parse(options.body);
    calls.push(body);
    if (body.action === "draft") return Response.json({ query });
    if (body.action === "preview") return Response.json({ plan: body.plan, value: "8", next: "2030-01-07T09:00:00Z" });
    review = {
      id: "question_fixture", version: "1", status: "needs_review", actions: ["cancel"],
      detail: { route: body.reviewer, routine_setup: body.plan },
    };
    return Response.json(review);
  }));
  render(<QueryClientProvider client={new QueryClient()}>
    <MemoryRouter><ConsoleProvider value={{ bootstrap: { first_routine: true } }}><FirstRoutine /></ConsoleProvider></MemoryRouter>
  </QueryClientProvider>);
  const user = userEvent.setup();
  const name = await screen.findByRole("textbox", { name: "Routine name" });
  expect(screen.getByLabelText("Time zone")).toHaveValue("Asia/Tokyo");
  await user.type(name, "Invoices");
  await user.type(screen.getByRole("textbox", { name: "What should it report?" }), "Count invoices");
  await user.type(screen.getByRole("textbox", { name: "Teammate’s email in this account" }), "finance@example.com");
  await user.click(screen.getByRole("button", { name: "Draft with DeepORG" }));
  const preview = screen.getByRole("button", { name: "Preview calculation" });
  expect(screen.getByRole("button", { name: "Send for review" })).toBeDisabled();
  await user.click(preview);
  expect(await screen.findByText("Current database value")).toBeVisible();
  await user.type(name, " by week");
  expect(screen.queryByText("Current database value")).toBeNull();
  expect(screen.getByRole("button", { name: "Send for review" })).toBeDisabled();
  await user.click(preview);
  await user.click(await screen.findByRole("button", { name: "Send for review" }));
  expect(await screen.findByText("Waiting for the reviewer to answer in Inbox.")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Schedule routine" })).toBeNull();
  expect(calls.map((body) => body.action)).toEqual(["draft", "preview", "preview", "send"]);
  expect(calls.at(-1).plan).toEqual(calls.at(-2).plan);
  expect(calls.at(-1).plan.day).toBe("3");
  expect(calls.at(-1).reviewer).toBe("finance@example.com");
});
