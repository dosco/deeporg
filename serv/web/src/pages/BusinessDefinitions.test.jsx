import React from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import BusinessDefinitions from "./BusinessDefinitions";

vi.mock("@/services/graphql", () => ({ fetchJSON: vi.fn() }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });

const card = { id: "db:orders", table_name: "orders", kind: "table" };
const entry = { name: "Backlog", meaning: "Open orders", card_id: card.id, formula: "count orders where status = open" };
const base = { label: "East", teams: { "team:ops": "Operations" }, items: [], access_revision: "a", revision: 2 };
function show(selected) {
  render(<QueryClientProvider client={new QueryClient()}>
    <BusinessDefinitions identity="east" cards={[card]} card={selected} />
  </QueryClientProvider>);
}
it("pins the proposal to the visible card and access revision", async () => {
  fetchJSON.mockResolvedValue(base);
  show(card);
  fireEvent.click(await screen.findByText("Propose definition"));
  for (const [label, value] of [["Name", entry.name], ["What does it mean?", entry.meaning], [/Calculation/, entry.formula]]) {
    fireEvent.change(screen.getByLabelText(label), { target: { value } });
  }
  fetchJSON.mockResolvedValueOnce({ ...base, preview: "48" });
  fireEvent.click(screen.getByText("Send for review"));
  expect(await screen.findByText("Current result · 48")).toBeTruthy();
  const [url, options] = fetchJSON.mock.calls.find(([, opts]) => opts?.method === "POST");
  expect(url).toContain("card_id=db%3Aorders");
  expect(JSON.parse(options.body)).toEqual({ action: "propose", revision: 2, access_revision: "a", team: "team:ops", entry });
});

it("shows only authorized review actions and submits an immutable version", async () => {
  fetchJSON.mockResolvedValue({ ...base, items: [{ entry, state: "proposed", version: "v1", team: "team:ops", actions: ["review", "check"] }] });
  show();
  expect(await screen.findByText("Backlog")).toBeTruthy();
  expect(screen.queryByText("Publish")).toBeNull();
  fetchJSON.mockRejectedValueOnce(new Error("Access changed"));
  fireEvent.click(screen.getByText("Approve for publication"));
  await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("Access changed"));
  expect(JSON.parse(fetchJSON.mock.calls[1][1].body)).toEqual({ action: "review", revision: 2, access_revision: "a", version: "v1" });
});
