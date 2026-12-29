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

it("keeps agent suggestions editable and unpublished until a person submits", async () => {
  fetchJSON.mockResolvedValue({ ...base, can_suggest: true });
  show(card);
  const button = await screen.findByText("Draft with agent");
  fetchJSON.mockResolvedValueOnce({ suggestion: { entry, question: "Which records qualify?" } });
  fireEvent.click(button);
  expect((await screen.findByLabelText("Name")).value).toBe("Backlog");
  expect(screen.getByText(/Which records qualify/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Unfilled requests" } });
  const posts = fetchJSON.mock.calls.filter(([, opts]) => opts?.method === "POST");
  expect(posts).toHaveLength(1);
  expect(JSON.parse(posts[0][1].body)).toEqual({ action: "suggest", revision: 2, access_revision: "a" });
});

it("loads active label quality findings on the review screen", async () => {
  fetchJSON.mockResolvedValue({ ...base, quality: { checked_at: "2026-05-06", tables: 1, total: 1,
    issues: [{ subject: "Volunteers", message: "Describe what one row represents.", card_id: "table:volunteers" }] } });
  const onSelect = vi.fn();
  render(<QueryClientProvider client={new QueryClient()}>
    <BusinessDefinitions identity="east" cards={[]} onSelect={onSelect} />
  </QueryClientProvider>);
  fireEvent.click(await screen.findByText("Open card"));
  expect(onSelect).toHaveBeenCalledWith("table:volunteers");
  expect(fetchJSON.mock.calls[0][0]).toContain("quality=1");
});

it("shows verification warnings and restores only a historic version for review", async () => {
  const current = { entry, team: "team:ops", state: "published", version: "v2", actions: [], provenance: { warning: "Review due", citation: "Handbook" } };
  const previous = { ...current, entry: { ...entry, meaning: "Earlier meaning" }, version: "v1", provenance: { revision: 1 }, actions: ["restore"] };
  fetchJSON.mockImplementation(async url => ({ ...base, items: [current], history: url.includes("&history=Backlog") ? [previous] : [] }));
  show(card);
  expect(await screen.findByText("Review due")).toBeTruthy();
  fireEvent.click(screen.getByText("View history"));
  expect(await screen.findByText("Earlier meaning")).toBeTruthy();
  fireEvent.click(screen.getByText("Propose this version for review"));
  expect(await screen.findByText("Previous version submitted for independent review.")).toBeTruthy();
  const [, opts] = fetchJSON.mock.calls.find(([, opts]) => opts?.method === "POST");
  expect(JSON.parse(opts.body)).toEqual({ action: "restore", revision: 2, access_revision: "a", restore_revision: 1, version: "v1" });
});

it("submits an edited answer with the pinned question and evidence", async () => {
  const question = { id: "question_a", version: "v7" };
  fetchJSON.mockImplementation(async url => url.endsWith("/documents") ? [{ id: "doc", title: "Handbook", revision: 7 }] : base);
  render(<QueryClientProvider client={new QueryClient()}>
    <BusinessDefinitions community account="9" identity="east" seed={{ category: "Practice", meaning: "Draft only" }} question={question} />
  </QueryClientProvider>);
  fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "Gathering" } });
  fireEvent.change(screen.getByLabelText("Meaning or practice"), { target: { value: "Shared version" } });
  fireEvent.click(screen.getByLabelText("Link a supporting document"));
  fireEvent.change(await screen.findByLabelText("Supporting document"), { target: { value: "doc" } });
  fireEvent.click(screen.getByText("Send for review"));
  expect(await screen.findByText("Sent for independent review.")).toBeTruthy();
  const [, opts] = fetchJSON.mock.calls.find(([, opts]) => opts?.method === "POST");
  expect(opts.account).toBe("9");
  expect(JSON.parse(opts.body)).toMatchObject({ action: "propose", question, entry: { name: "Gathering", meaning: "Shared version" }, document_id: "doc", document_revision: 7 });
  expect(opts.body).not.toContain("Draft only");
});
