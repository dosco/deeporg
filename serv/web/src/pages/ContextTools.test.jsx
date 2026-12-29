import React, { useState } from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { EventEditor, ContextInspector, LegacyInventory } from "./ContextTools";

vi.mock("@/services/graphql", () => ({ fetchJSON: vi.fn() }));
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.resetAllMocks(); });

it("changes a date range to a repeating event without leaving a hidden end date", () => {
  function Editor() {
    const [events, change] = useState([{ name: "Community meal", date: "2026-07-01", through: "2026-07-05" }]);
    return <EventEditor events={events} change={change} scope="label" />;
  }
  render(<Editor />);
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "weekly" } });
  expect(screen.queryByLabelText("Last date")).toBeNull();
  expect(screen.getByLabelText("Repeat through").min).toBe("2026-07-01");
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "" } });
  expect(screen.getByLabelText("Last date").value).toBe("");
  fireEvent.click(screen.getByText("Remove event"));
  expect(screen.queryByLabelText("Event name")).toBeNull();
});

it("does not infer any settings for a run whose context is withheld", () => {
  const { rerender } = render(<ContextInspector audit={{}} />);
  expect(screen.queryByText("Inspect run context")).toBeNull();
  rerender(<ContextInspector audit={{ context: [{ agent: "worker", role: "member", facts: { zone: "Europe/Rome" }, origins: { zone: "label" }, sources: { studies: false } }] }} />);
  expect(screen.getByText("Europe/Rome")).toBeTruthy();
  expect(screen.getByText("label")).toBeTruthy();
  expect(screen.getByText(/studies \(read\)/)).toBeTruthy();
});

it("asks for confirmation and assigns just the selected item with its revision", async () => {
  const view = { label: "Lab", access_revision: "v3", items: [{ kind: "memory", id: "legacy123", revision: 2 }] };
  fetchJSON.mockResolvedValueOnce(view).mockResolvedValue({ ...view, items: [] });
  const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValue(true);
  render(<QueryClientProvider client={new QueryClient()}>
    <LegacyInventory identity="lab" account="12" />
  </QueryClientProvider>);
  fireEvent.click(screen.getByText("Unclassified private items"));
  const assign = await screen.findByText("Assign to Lab");
  fireEvent.click(assign);
  expect(confirm).toHaveBeenCalledTimes(1);
  expect(fetchJSON.mock.calls.some(([, opts]) => opts.method === "POST")).toBe(false);
  fireEvent.click(assign);
  expect(await screen.findByText("Assigned to Lab.")).toBeTruthy();
  const [, opts] = fetchJSON.mock.calls.find(([, o]) => o.method === "POST");
  expect(opts.account).toBe("12");
  expect(JSON.parse(opts.body)).toEqual({ id: "legacy123", revision: 2, access_revision: "v3" });
});
