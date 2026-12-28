import React from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ConsoleProvider } from "@/components/Layout/console-context";
import MRRGuide from "./MRRGuide";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it("shows the model draft and sends the displayed comparison only on confirmation", async () => {
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, request) => {
    if (request.method === "POST") {
      calls.push(JSON.parse(request.body));
      return Response.json({ step: "authorize", draft: calls[0].question });
    }
    return Response.json({
      step: "send", thread: "th_demo_mrr", draft: "Do past-due subscriptions count?", route: "Finance",
    });
  }));
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <ConsoleProvider value={{ bootstrap: { mrr_guide: true } }}>
          <MRRGuide />
        </ConsoleProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  expect(await screen.findByText("Do past-due subscriptions count?")).toBeVisible();
  const question = screen.getByRole("textbox", { name: "Comparison to send to Finance" }).value;
  expect(question).toMatch(/sum of mrr_cents/);
  expect(calls).toEqual([]);
  await userEvent.click(screen.getByRole("button", { name: "Send to Finance" }));
  expect(await screen.findByRole("button", { name: "Allow one background continuation" })).toBeVisible();
  expect(calls).toEqual([{ action: "send", question }]);
});
