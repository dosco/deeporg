import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ConsoleProvider } from "@/components/Layout/console-context";
import { ReportMonitor } from "./StandingBlueprint";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("binds scheduled posts to the reviewed audience and monitor revisions", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const bootstrap = { account_directory: true, identity: { user_ref: "alice" }, account: { id: "17" } };
  const destination = { room: "finance", version: "members-1" };
  const requests = [];
  let linked = false;
  vi.stubGlobal("fetch", vi.fn(async (url, options = {}) => {
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    expect(url).toMatch(/blueprints\?view=standing&task=report-1$/);
    if (options.body) {
      const command = JSON.parse(options.body);
      requests.push(command);
      linked = command.action === "link";
    }
    const monitor = {
      active: true, state: "monitoring", revision: linked ? "linked" : "count-1",
      mapping: { zone: "UTC", watch: "clock", mode: "draft", count: { direction: "above", threshold: 3, recovery: 0, checks: 1 } },
    };
    return Response.json(options.body ? monitor : {
      monitor, rooms: [{ ...destination, title: "Finance", linked }],
      watches: [{ id: "clock", name: "Hourly" }],
    });
  }));
  render(<QueryClientProvider client={client}>
    <ConsoleProvider value={{ bootstrap }}>
      <MemoryRouter><ReportMonitor task="report-1" monitoring /></MemoryRouter>
    </ConsoleProvider>
  </QueryClientProvider>);
  expect(await screen.findByText("Finance")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Post here" }));
  await user.click(await screen.findByRole("button", { name: "Stop posting" }));
  expect(await screen.findByRole("button", { name: "Post here" })).toBeVisible();
  expect(requests).toEqual([
    { action: "link", expected: "count-1", destination },
    { action: "unlink", expected: "linked", destination },
  ]);
  client.clear();
});
