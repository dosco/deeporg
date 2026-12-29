import React from "react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import { ConsoleProvider } from "../components/Layout/console-context";
import CatalogExplorer from "./CatalogExplorer";

const definitions = () => new Response(JSON.stringify({
  label: "Finance", revision: 1, teams: {}, items: [
    { version: "v1", state: "published", entry: { name: "Sensitive name", meaning: "Finance only", card_id: privateColumn.id }, actions: [] },
  ],
}));
const privateColumn = { id: "column:ops:tickets.internal_margin", kind: "column", title: "Internal margin" };

function page(client, id, accessRevision) {
  return (
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "casey", role: "analyst" }, account: { id }, scope: { access_revision: accessRevision } } }}>
        <CatalogExplorer />
      </ConsoleProvider>
    </QueryClientProvider>
  );
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it.each([
  { account: "2", revision: "access-two" },
  { account: "1", revision: "access-narrowed" },
])("closes stale catalog details when account $account uses access revision $revision", async ({ account, revision }) => {
  const publicColumn = { id: "column:ops:tickets.status", kind: "column", title: "Ticket status" };
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ data: { items: [privateColumn, publicColumn] } })))
    .mockResolvedValueOnce(definitions())
    .mockResolvedValueOnce(new Response(JSON.stringify({ data: { items: [publicColumn] } })));
  vi.stubGlobal("fetch", fetchMock);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const { rerender } = render(page(client, "1", "access-one"));
  fireEvent.click(await screen.findByRole("button", { name: /Internal margin/ }));
  expect(within(screen.getByRole("dialog")).getByText("Internal margin")).toBeInTheDocument();

  expect(await screen.findByText("Finance only")).toBeInTheDocument();
  rerender(page(client, account, revision));
  expect(screen.queryByText("Finance only")).not.toBeInTheDocument();

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(screen.queryByText("Internal margin")).not.toBeInTheDocument();
  expect(await screen.findByRole("button", { name: /Ticket status/ })).toBeInTheDocument();
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/accounts/1/graphql",
    "/api/v1/accounts/1/agent/definitions?card_id=" + encodeURIComponent(privateColumn.id),
    `/api/v1/accounts/${account}/graphql`,
  ]);
});

it("hides cached details and counts when a catalog refresh is denied", async () => {
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ data: { items: [privateColumn] } })))
    .mockResolvedValueOnce(definitions())
    .mockResolvedValueOnce(new Response(JSON.stringify({ message: "Account not found" }), { status: 404 })));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(page(client, "1", "access-one"));
  fireEvent.click(await screen.findByRole("button", { name: /Internal margin/ }));
  expect(screen.getByRole("dialog")).toBeInTheDocument();

  void client.invalidateQueries({ queryKey: ["catalog-explorer"] });

  expect(await screen.findByText("Account not found")).toBeInTheDocument();
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(screen.queryByText("Internal margin")).not.toBeInTheDocument();
  const filters = screen.getByRole("group", { name: "Catalog row kind" });
  expect(within(filters).queryByRole("button", { name: /Column/ })).not.toBeInTheDocument();
});
