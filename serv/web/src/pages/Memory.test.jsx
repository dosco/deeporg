import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { PersonalMetrics } from "./PersonalMetrics";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("manages and verifies a private metric without sharing a memory", async () => {
  const user = userEvent.setup();
  const entry = { id: "r1", name: "Open orders", calculation: 'count of id on orders where status = "open"', question: "How many open orders?" };
  const replies = [{ writable: true, metrics: [] }, { ...entry, value: "7" }, { writable: true, metrics: [entry] }, { verdict: "passed" }, { undone: true }, { writable: true, metrics: [] }];
  const fetch = vi.fn(async () => new Response(JSON.stringify(replies.shift())));
  vi.stubGlobal("fetch", fetch);
  const client = new QueryClient();
  render(<QueryClientProvider client={client}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  const calculation = "Define open orders as count orders where status = open";
  await user.click(await screen.findByRole("button", { name: "New metric" }));
  await user.type(screen.getByLabelText("Metric name"), "open orders");
  await user.type(screen.getByLabelText("Calculation"), "count orders where status = open");
  await user.click(screen.getByRole("button", { name: "Save metric" }));
  expect(await screen.findByText(entry.question)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Run check" }));
  expect(await screen.findByText("The calculation matches.")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Remove" }));
  await user.click(screen.getByRole("button", { name: "Confirm removal" }));
  expect(await screen.findByText("Definition updated.")).toBeInTheDocument();
  expect(screen.queryByText(entry.question)).toBeNull();
  expect(fetch.mock.calls.every(([url]) => url === "/api/v1/agent/metrics")).toBe(true);
  expect(fetch.mock.calls.filter(([, options]) => options.body).map(([, options]) => JSON.parse(options.body))).toEqual([
    { action: "learn", correction: calculation }, { action: "check", id: "r1" }, { action: "undo", id: "r1" },
  ]);
});

it("edits the displayed revision, surfaces a failed check and restores the previous definition", async () => {
  const user = userEvent.setup();
  const entry = { id: "r1", name: "MRR", calculation: "sum of mrr_cents on accounts", question: "What is my MRR?" };
  const edit = { ...entry, id: "r2", can_restore: true, calculation: "sum mrr_cents on subscriptions where status = active" };
  const original = { writable: true, metrics: [entry] };
  const hidden = { id: edit.id, name: "Unavailable definition", can_restore: true };
  const replies = [original, { ...edit, value: "$14,600.00" }, { writable: true, metrics: [edit] }, { verdict: "blocked" }, { writable: true, metrics: [hidden] }, { undone: true }, original];
  const fetch = vi.fn(async () => new Response(JSON.stringify(replies.shift())));
  vi.stubGlobal("fetch", fetch);
  render(<QueryClientProvider client={new QueryClient()}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Edit" }));
  expect(screen.getByLabelText("Metric name")).toBeDisabled();
  const field = screen.getByLabelText("Calculation");
  expect(field).toHaveValue(entry.calculation);
  await user.clear(field);
  await user.type(field, edit.calculation);
  await user.click(screen.getByRole("button", { name: "Save changes" }));
  expect(await screen.findByText(/14,600/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Run check" }));
  expect(await screen.findByText(/Couldn't verify/)).toBeInTheDocument();
  expect(screen.queryByText(edit.calculation)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Restore previous" }));
  expect(await screen.findByText(entry.calculation)).toBeInTheDocument();
  expect(fetch.mock.calls.filter(([, options]) => options.body).map(([, options]) => JSON.parse(options.body))).toEqual([
    { action: "learn", id: "r1", correction: "Define MRR as " + edit.calculation },
    { action: "check", id: "r2" }, { action: "undo", id: "r2" },
  ]);
});

it("keeps checks available while editing is locked", async () => {
  const metrics = [{ id: "r1", name: "Open orders", calculation: "count orders" }];
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ writable: false, metrics }))));
  render(<QueryClientProvider client={new QueryClient()}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  expect(await screen.findByRole("button", { name: "Run check" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: /Edit|Remove|New metric/ })).toBeNull();
});

it("clears a previous pass when the next check fails to run", async () => {
  const user = userEvent.setup();
  const metrics = [{ id: "r1", name: "Open orders", calculation: "count orders" }];
  const fetch = vi.fn()
    .mockResolvedValueOnce(new Response(JSON.stringify({ writable: true, metrics })))
    .mockResolvedValueOnce(new Response(JSON.stringify({ verdict: "passed" })))
    .mockResolvedValueOnce(new Response(JSON.stringify({ error: "Check failed" }), { status: 500 }));
  vi.stubGlobal("fetch", fetch);
  render(<QueryClientProvider client={new QueryClient()}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Run check" }));
  expect(await screen.findByText("The calculation matches.")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Run check" }));
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  expect(screen.queryByText("The calculation matches.")).toBeNull();
});

const monthly = { id: "own-1", name: "MRR", calculation: 'sum of mrr_cents on subscriptions where status = "active"' };
const suggestion = { ...monthly, id: "idea-1", team: "Finance", contributors: 3 };
const teamPage = { teams: ["Sales", "Finance"], threshold: 3, writable: true, can_share: true, metrics: [], suggestions: [] };

function renderTeamPage(...replies) {
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    if (options.body) requests.push(JSON.parse(options.body));
    const next = replies.shift();
    if (next instanceof Response) return next;
    return Response.json(next);
  }));
  render(<QueryClientProvider client={new QueryClient()}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  return requests;
}

it("requires an explicit team choice and confirmation before contributing, and supports withdrawal", async () => {
  const user = userEvent.setup();
  const original = { ...teamPage, metrics: [monthly] };
  const requests = renderTeamPage(original, { shared: true }, { ...teamPage, metrics: [{ ...monthly, shared_with: ["Finance"] }] }, { shared: false }, original);
  await user.click(await screen.findByRole("button", { name: "Contribute to a team" }));
  await user.selectOptions(screen.getByRole("combobox", { name: "Team" }), "Finance");
  expect(screen.getByText(/filter values and contributor count/)).toBeInTheDocument();
  expect(requests).toEqual([]);
  await user.click(screen.getByRole("button", { name: "Contribute to Finance" }));
  expect(await screen.findByText("Contributed to Finance")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Withdraw" }));
  expect(await screen.findByText(/Contribution withdrawn/)).toBeInTheDocument();
  expect(screen.queryByText("Contributed to Finance")).toBeNull();
  expect(requests).toEqual([
    { action: "share", id: monthly.id, team: "Finance" },
    { action: "withdraw", id: monthly.id, team: "Finance" },
  ]);
});

it("previews with the reader's access and adopts only the selected suggestion", async () => {
  const user = userEvent.setup();
  const ideas = { ...teamPage, suggestions: [suggestion] };
  const adopted = { ...monthly, adopted: true };
  const requests = renderTeamPage(ideas, { preview: "$14,600.00" }, { ...adopted, value: "$14,600.00" }, { ...teamPage, metrics: [adopted] });
  expect(await screen.findByText(/Finance · 3 contributors/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("$14,600.00")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Adopt" }));
  expect(await screen.findByText(/Saved for your chats/)).toBeInTheDocument();
  expect(screen.getByText(/doesn't add to the contributor count/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Contribute to a team" })).toBeNull();
  expect(requests).toEqual([{ action: "preview", id: suggestion.id }, { action: "adopt", id: suggestion.id }]);
});

it("removes stale suggestions and preview values when consent changes", async () => {
  const user = userEvent.setup();
  const requests = renderTeamPage({ ...teamPage, suggestions: [suggestion] }, { preview: "$14,600.00" },
    Response.json({ error: "Suggestion expired" }, { status: 409 }), teamPage);
  await user.click(await screen.findByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("$14,600.00")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Adopt" }));
  expect(await screen.findByText("Suggestion expired")).toBeInTheDocument();
  expect(screen.queryByText("$14,600.00")).toBeNull();
  expect(screen.queryByText(suggestion.calculation)).toBeNull();
  expect(requests[1]).toEqual({ action: "adopt", id: suggestion.id });
});

it("does not switch the audience of an open contribution when membership changes", async () => {
  const user = userEvent.setup();
  const initial = { ...teamPage, metrics: [monthly] };
  const client = new QueryClient();
  const fetch = vi.fn().mockResolvedValueOnce(Response.json(initial))
    .mockResolvedValueOnce(Response.json({ ...initial, teams: ["Sales"] }));
  vi.stubGlobal("fetch", fetch);
  render(<QueryClientProvider client={client}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Contribute to a team" }));
  await user.selectOptions(screen.getByRole("combobox", { name: "Team" }), "Finance");
  expect(screen.getByRole("button", { name: "Contribute to Finance" })).toBeEnabled();
  await client.invalidateQueries({ queryKey: ["personal-metrics"] });
  expect(await screen.findByRole("button", { name: "Contribute to a team" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "Contribute to Sales" })).toBeNull();
  expect(fetch.mock.calls.every(([, options]) => !options.body)).toBe(true);
});

it("refreshes membership after a forbidden contribution", async () => {
  const user = userEvent.setup();
  const requests = renderTeamPage({ ...teamPage, teams: ["Finance"], metrics: [monthly] },
    Response.json({ error: "Sharing unavailable" }, { status: 403 }),
    { ...teamPage, can_share: false, teams: [], metrics: [monthly] });
  await user.click(await screen.findByRole("button", { name: "Contribute to a team" }));
  await user.click(screen.getByRole("button", { name: "Contribute to Finance" }));
  expect(await screen.findByText("Sharing unavailable")).toBeInTheDocument();
  expect(screen.queryByText("Finance")).toBeNull();
  expect(screen.queryByRole("button", { name: "Contribute to a team" })).toBeNull();
  expect(requests).toEqual([{ action: "share", id: monthly.id, team: "Finance" }]);
});

it("ignores a delayed preview that started before permissions were refreshed", async () => {
  const user = userEvent.setup();
  const client = new QueryClient();
  let finishPreview;
  const pending = new Promise((resolve) => { finishPreview = resolve; });
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(Response.json({ ...teamPage, suggestions: [suggestion] }))
    .mockReturnValueOnce(pending)
    .mockResolvedValueOnce(Response.json({ ...teamPage, suggestions: [{ ...suggestion, contributors: 4 }] })));
  render(<QueryClientProvider client={client}><PersonalMetrics identityKey="alice" /></QueryClientProvider>);
  await user.click(await screen.findByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("Calculating…")).toBeInTheDocument();
  await client.invalidateQueries({ queryKey: ["personal-metrics"] });
  expect(await screen.findByText(/Finance · 4 contributors/)).toBeInTheDocument();
  finishPreview(Response.json({ preview: "$19,800.00" }));
  expect(await screen.findByRole("button", { name: "Preview value" })).toBeEnabled();
  expect(screen.queryByText("$19,800.00")).toBeNull();
});

const edition = {
  id: "pub1", name: "MRR", calculation: monthly.calculation, team: "Finance", published_at: "2026-07-02T10:00:00Z",
};
const pendingReview = {
  name: "MRR", team: "Finance", version: "v1", candidates: [suggestion],
  pending: { id: "endorsement", suggestion_id: suggestion.id, endorsed_at: "2026-07-01T10:00:00Z" },
};
const publishing = { ...teamPage, publishing_teams: ["Finance"] };

it("keeps endorsement separate from publishing and checks the active team revision", async () => {
  const user = userEvent.setup();
  const review = { ...pendingReview, version: "", pending: undefined };
  const requests = renderTeamPage({ ...publishing, reviews: [review] },
    { preview: "$14,600.00" }, { action: "endorse" }, { ...publishing, reviews: [pendingReview] },
    { action: "publish" }, { ...publishing, reviews: [{ ...review, version: "v2", current: edition, candidates: [] }], team_defaults: [edition] },
    { verdict: "passed" });
  await user.click(await screen.findByRole("button", { name: "Preview value" }));
  expect(await screen.findByText("$14,600.00")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Endorse" }));
  expect(await screen.findByRole("button", { name: "Publish for Finance" })).toBeEnabled();
  expect(screen.queryByText("Team defaults")).toBeNull();
  expect(screen.queryByText("$14,600.00")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Publish for Finance" }));
  await user.click(await screen.findByRole("button", { name: "Check default" }));
  expect(await screen.findByText("The calculation matches.")).toBeInTheDocument();
  expect(requests).toEqual([
    { action: "preview_review", team: "Finance", id: suggestion.id, version: "" },
    { action: "endorse", team: "Finance", id: suggestion.id, version: "" },
    { action: "publish", team: "Finance", id: "endorsement", version: "v1" },
    { action: "check_default", team: "Finance", id: "pub1" },
  ]);
});

it("keeps publication actions out of ordinary members' views", async () => {
  renderTeamPage({ ...teamPage, team_defaults: [edition], reviews: [pendingReview], publishing_teams: [] });
  expect(await screen.findByRole("button", { name: "Check default" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: /Publish|Endorse|Unpublish/i })).toBeNull();
});

it("allows a publisher to cancel a proposal after support drops", async () => {
  const user = userEvent.setup();
  const requests = renderTeamPage({ ...publishing, reviews: [{ ...pendingReview, candidates: [] }] },
    { action: "cancel_endorsement" }, { ...publishing, reviews: [] });
  await screen.findByText(/no longer eligible/);
  expect(screen.queryByRole("button", { name: "Publish for Finance" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Cancel endorsement" }));
  expect(await screen.findByText("Endorsement cancelled.")).toBeInTheDocument();
  expect(requests).toEqual([{ action: "cancel_endorsement", team: "Finance", id: "endorsement", version: "v1" }]);
});

it("confirms rollback and drops stale publishing controls on a conflict", async () => {
  const user = userEvent.setup();
  const current = { ...edition, id: "pub2", calculation: "sum of mrr_cents on accounts" };
  const requests = renderTeamPage({ ...publishing, reviews: [{ name: "MRR", team: "Finance", version: "v3", current, previous: edition, candidates: [] }] },
    Response.json({ error: "Definition changed" }, { status: 409 }), teamPage);
  await user.click(await screen.findByRole("button", { name: "Restore previous default" }));
  expect(requests).toHaveLength(0);
  expect(screen.getByText(edition.calculation)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Confirm restore" }));
  expect(await screen.findByText("Definition changed")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Unpublish" })).toBeNull();
  expect(requests).toEqual([{ action: "rollback", team: "Finance", id: "pub1", version: "v3" }]);
});

it("lets a reader without team membership check an organization default", async () => {
  const entry = { id: "org1", name: "MRR", calculation: "sum of mrr_cents on subscriptions" };
  const fetch = vi.fn(async (url, options) => Response.json(options?.body
    ? { verdict: "passed" } : { metrics: [], organization_defaults: [entry] }));
  vi.stubGlobal("fetch", fetch);
  render(<QueryClientProvider client={new QueryClient()}><PersonalMetrics identityKey="reader" /></QueryClientProvider>);
  expect(await screen.findByText(entry.calculation)).toBeVisible();
  await userEvent.setup().click(screen.getByRole("button", { name: "Check organization default" }));
  expect(await screen.findByText("The calculation matches.")).toBeVisible();
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({ action: "check_organization", id: entry.id });
});
