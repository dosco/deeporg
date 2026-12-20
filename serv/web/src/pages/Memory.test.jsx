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
