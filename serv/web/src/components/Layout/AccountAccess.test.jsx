import React from "react";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";

import AccountAccess from "./AccountAccess";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("moves a person between profiles and lets the admin remove a surviving team right from the same view", async () => {
  const base = "/api/v1/accounts/17/account-access";
  const reviews = [];
  let applied;
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    if (url === base + "/preview") {
      const draft = JSON.parse(options.body);
      reviews.push(draft);
      const right = { name: "Escalations", review: true };
      return Response.json({
        review: "transfer-" + reviews.length, affected_members: 1, changed_profiles: [], retired_profiles: [],
        members: [{
          user_id: "23", profile_before: "Support", profile_after: "Finance", sources_lost: ["ops"],
          ...(draft.team_members ? { team_rights_lost: [right] } : { retained_team_rights: [right] }),
        }],
      });
    }
    if (options.method === "PATCH") {
      applied = JSON.parse(options.body);
      return Response.json({ version: "2" });
    }
    return Response.json({
      policy: {
        version: "1", assignments: { 42: "support" }, source_ceiling: { ops: true, billing: false },
        labels: [
          { id: "support", name: "Support", role: "user", sources: { ops: true } },
          { id: "finance", name: "Finance", role: "user", sources: { billing: false } },
        ],
        teams: [{ id: "escalations", name: "Escalations", members: { 42: { review: true } } }],
      },
      members: [{ membership_id: "42", user_id: "23", email: "casey@example.test", role: "member" }],
      sources: [{ name: "ops" }, { name: "billing" }],
    });
  }));
  render(<QueryClientProvider client={new QueryClient()}><AccountAccess account="17" canAsk /></QueryClientProvider>);
  expect(await screen.findByRole("textbox", { name: "What do you need to do?" })).toBeVisible();
  const people = screen.getByText("People, profiles and teams");
  expect(people.closest("details").open).toBe(false);
  fireEvent.click(people);
  const summary = (await screen.findByText("casey@example.test")).closest("summary");
  expect(screen.getByRole("link", { name: "Ask about account access" })).toHaveAttribute("href", "/user/agent?permissions=account&account=17");
  fireEvent.click(summary);
  const person = within(summary.parentElement);
  expect(person.getByText("ops · Write eligible")).toBeInTheDocument();
  expect(person.getByText("Escalations · reviewer")).toBeInTheDocument();
  fireEvent.change(person.getByLabelText("Access profile for user 23"), { target: { value: "finance" } });
  expect(person.getByText("billing · Read eligible")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  expect(await screen.findByText("Still assigned · Escalations reviewer")).toBeInTheDocument();
  fireEvent.click(person.getByText("Change team responsibilities"));
  fireEvent.click(person.getByLabelText("Review for Escalations"));
  expect(screen.queryByRole("button", { name: "Apply changes" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  expect(await screen.findByText("Removed · Escalations reviewer")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Apply changes" }));
  await screen.findByText("Account access saved.");
  expect(applied).toEqual({
    version: "1", comment: "", review: "transfer-2", assignments: { 42: "finance" },
    team_members: [{ team_id: "escalations", membership_id: "42", rights: { review: false } }],
  });
});

it("reviews a profile edit before applying the same draft", async () => {
  const base = "/api/v1/accounts/17/account-access";
  const fetchMock = vi.fn(async (url, options) => {
    if (url === base + "/preview") {
      expect(options.method).toBe("POST");
      return Response.json({
        review: "reviewed", permissions_stopped: { tasks: 2, temporary: 1, reports: 0, reasons: { source_access_lost: 2, data_role_changed: 1 } },
        teams_without_reviewers: ["Escalations"], affected_members: 1, changed_profiles: [], retired_profiles: [],
        members: [{ user_id: "23", profile_before: "Support", sources_lost: ["ops"] }],
      });
    }
    if (options.method === "PATCH") return Response.json({ version: "2" });
    return Response.json({
      policy: {
        version: "1", assignments: { 42: "support" }, source_ceiling: { ops: false },
        labels: [{ id: "support", name: "Support", role: "user", sources: { ops: false } }],
      },
      members: [{ membership_id: "42", user_id: "23", role: "member" }],
      sources: [{ name: "ops", read_only: true }],
    });
  });
  vi.stubGlobal("fetch", fetchMock);
  render(<QueryClientProvider client={new QueryClient()}><AccountAccess account="17" /></QueryClientProvider>);
  fireEvent.change(await screen.findByLabelText("Access profile for user 23"), { target: { value: "" } });
  expect(screen.queryByRole("button", { name: "Apply changes" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  expect(await screen.findByText("Source access removed · ops")).toBeInTheDocument();
  expect(screen.getByText(/2 delegated tasks · 1 temporary grant/)).toBeInTheDocument();
  fireEvent.click(screen.getByText("Why this work will stop"));
  expect(screen.getByText("Required source access ends · 2")).toBeInTheDocument();
  expect(screen.getByText("Teams that would have no assigned reviewers")).toBeInTheDocument();
  expect(screen.getByText("Escalations")).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Change comment"), { target: { value: "Transfer" } });
  expect(screen.queryByRole("button", { name: "Apply changes" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  fireEvent.click(await screen.findByRole("button", { name: "Apply changes" }));
  expect(await screen.findByText("Account access saved.")).toBeInTheDocument();
  const apply = fetchMock.mock.calls.find(([, options]) => options.method === "PATCH");
  expect(apply[0]).toBe(base);
  expect(JSON.parse(apply[1].body)).toEqual({ review: "reviewed", version: "1", comment: "Transfer", assignments: { 42: null } });
});

it("opens the matching membership from usage evidence without changing its rights", async () => {
  const load = vi.fn(async (path) => Response.json(path.endsWith("?review=standing") ? {
    usage_coverage: "observed", usage_days: 90,
    usage: [{ membership_id: "42", user_id: "23", source: "ops", write_eligible: true,
      activity: [{ actor: "Bot 81a5", via: "schedule", read: "2026-12-20", cached: true }] }],
  } : {
    policy: { version: "1", labels: [], teams: [] },
    members: [{ membership_id: "42", user_id: "23", email: "casey@example.test", role: "member" }],
    sources: [],
  }));
  vi.stubGlobal("fetch", load);
  render(<QueryClientProvider client={new QueryClient()}><AccountAccess account="17" /></QueryClientProvider>);
  fireEvent.click(await screen.findByText("Review standing access"));
  fireEvent.click(screen.getByRole("button", { name: "Run access review" }));
  await screen.findByText(/We can’t tell whether they wrote here/);
  expect(screen.getByText("Bot 81a5")).toBeInTheDocument();
  expect(screen.getByText(/Schedule or watch · Cached · Read 2026-12-20/)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Review access for casey@example.test" }));
  const panel = screen.getByText("casey@example.test").closest("details");
  expect(panel.open).toBe(true);
  expect(panel.querySelector("summary")).toHaveFocus();
  expect(screen.getByRole("button", { name: "Review changes" })).toBeDisabled();
  expect(load.mock.calls.every(([, options]) => !options.body)).toBe(true);
});
