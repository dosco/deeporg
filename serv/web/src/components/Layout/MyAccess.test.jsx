import React from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { BrowserRouter } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";

import MyAccess from "./MyAccess";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("checks a record under the selected account and clears the result when access changes", async () => {
  const fetchMock = vi.fn(async (url, options) => {
    if (url.endsWith("/explain")) {
      expect(options.method).toBe("POST");
      expect(JSON.parse(options.body)).toEqual({ action: "update", database: "ops", table: "tickets", id: "42" });
      return Response.json({ status: "allowed", fields: ["status"], reasons: ["row_update_permitted"] });
    }
    return Response.json({
      account_role: "member", profile: "Support", sources: [{ name: "ops", write_eligible: true }],
      teams: [{ name: "Escalations", review: true }],
    });
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new QueryClient();
  function page(revision) {
    return <QueryClientProvider client={client}>
      <BrowserRouter><MyAccess key={revision} account={{ id: "17", membership_id: "9007199254740993" }} revision={revision} /></BrowserRouter>
    </QueryClientProvider>;
  }
  const panel = render(page("a"));
  fireEvent.click(screen.getByRole("button", { name: "My access" }));
  expect(await screen.findByText("Escalations · Reviewer")).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Table"), { target: { value: "tickets" } });
  fireEvent.change(screen.getByLabelText("Record ID"), { target: { value: "42" } });
  fireEvent.click(screen.getByRole("button", { name: "Check access" }));
  expect(await screen.findByText("Editable fields · status")).toBeInTheDocument();
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/accounts/17/access/me", "/api/v1/accounts/17/access/explain",
  ]);
  panel.rerender(page("b"));
  expect(screen.queryByText("Editable fields · status")).not.toBeInTheDocument();
});

it("pauses time-limited work in the account that owns it", async () => {
  let active = true;
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    if (options.method === "POST") {
      expect(url).toBe("/api/v1/accounts/17/graphql");
      expect(JSON.parse(options.body).variables).toEqual({ id: "watch-1", enabled: false });
      active = false;
      return Response.json({ data: { gj_watch: { id: "watch-1", enabled: false } } });
    }
    return Response.json({
      account_role: "member", sources: [], teams: [], can_pause_work: true,
      temporary_work: [{ id: "watch-1", name: "Orders", active, expires_at: "2100-02-02T12:00:00Z" }],
    });
  }));
  render(<QueryClientProvider client={new QueryClient()}>
    <BrowserRouter><MyAccess account={{id: "17", membership_id: "42"}} revision="a" /></BrowserRouter>
  </QueryClientProvider>);
  fireEvent.click(screen.getByRole("button", { name: "My access" }));
  fireEvent.click(await screen.findByRole("button", { name: "Pause Orders" }));
  expect(await screen.findByText("Orders paused.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Pause Orders" })).not.toBeInTheDocument();
});
