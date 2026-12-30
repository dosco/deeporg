import React from "react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "@/test/MemoryRouter";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ConsoleProvider } from "@/components/Layout/console-context";
import MissionControl from "./MissionControl";
import { fetchMissionTasks, fetchMissionWatches } from "../services/mission";
import { listReviews } from "../services/agent";

vi.mock("../services/agent", async (importOriginal) => ({
  ...(await importOriginal()),
  listReviews: vi.fn(async () => []),
  listProfiles: vi.fn(async () => []),
}));

vi.mock("../services/mission", async (importOriginal) => ({
  ...(await importOriginal()),
  fetchMissionTasks: vi.fn(async () => []),
  fetchMissionWatches: vi.fn(async () => ({ watches: [], events: [] })),
  fetchMissionAnnotations: vi.fn(async () => []),
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
});

function renderTasks(bootstrap, section = "tasks") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ConsoleProvider value={{ bootstrap, isLoading: false, error: null }}>
        <MemoryRouter initialEntries={["/user/tasks"]}>
          <MissionControl section={section} />
        </MemoryRouter>
      </ConsoleProvider>
    </QueryClientProvider>
  );
}

describe("mission control identity", () => {
  it("treats a signed-in console session as the owner, even with no tasks yet", async () => {
    renderTasks({ identity: { role: "admin", authenticated: true, session: true, display_name: "Ana Ruiz" } });
    expect(await screen.findByText("No tasks")).toBeInTheDocument();
    expect(screen.queryByText(/Sign in/)).not.toBeInTheDocument();
  });

  it("asks for an identity when there is no verified session", async () => {
    renderTasks({ identity: { role: "anon", authenticated: false } });
    expect(await screen.findByText(/Sign in/)).toBeInTheDocument();
  });
});

it.each(["tasks", "watches"])("links only the owner's outstanding review from %s", async (section) => {
  fetchMissionTasks.mockResolvedValueOnce([{ id: "report", goal: "Check revenue", status: "open" }]);
  fetchMissionWatches.mockResolvedValueOnce({ watches: [{ id: "daily", name: "Every morning", enabled: true, status: "active" }], events: [] });
  const review = { id: "r", thread_id: "t", kind: "question", status: "needs_review", direction: "outgoing",
    detail: { task_id: "report", watch_id: "daily", question: "Include overdue payments?" } };
  listReviews.mockResolvedValueOnce([review, { ...review, id: "foreign", direction: "incoming" }]);
  renderTasks({ identity: { role: "user", authenticated: true, session: true }, workspaces: [{ id: "user", capabilities: ["gj_review"] }] }, section);
  expect(await screen.findByRole("link", { name: "Waiting for an answer · Include overdue payments?" })).toHaveAttribute("href", "/user/agent?thread=t");
});

it("keeps a stale metric watch draft until the editor explicitly loads the latest version", async () => {
  const watch = {
    id: "watch-1", name: "Open orders", enabled: true, edit_revision: "from-tab-open",
    query: "query { orders { count_id } }", schedule: { cron: "*/5 * * * *", timezone: "UTC" },
    metric: { path: "orders.0.count_id", op: "gt", threshold: 10 },
  };
  const latest = { ...watch, edit_revision: "from-other-tab", metric: { ...watch.metric, threshold: 20 } };
  fetchMissionWatches.mockReset().mockResolvedValue({ watches: [watch], events: [] });
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    const { query, variables } = JSON.parse(options.body);
    if (query.includes("query MissionMetricWatch")) {
      return new Response(JSON.stringify({ data: { gj_watch: [latest] } }));
    }
    requests.push(variables.input);
    if (variables.input.edit_revision === watch.edit_revision) {
      return new Response(JSON.stringify({ errors: [{ message: "revision precondition failed",
        extensions: { code: "PRECONDITION_FAILED" } }] }));
    }
    return new Response(JSON.stringify({ data: { gj_watch: { ...latest, edit_revision: "committed" } } }));
  }));
  renderTasks({ identity: { role: "user", authenticated: true, session: true } }, "watches");
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Open orders" }));
  const threshold = screen.getByLabelText("Threshold");
  await user.clear(threshold);
  await user.type(threshold, "30");
  await user.click(screen.getByRole("button", { name: "Save watch" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("This watch changed");
  expect(threshold).toHaveValue("30");
  expect(screen.getByRole("button", { name: "Save watch" })).toBeDisabled();
  expect(requests).toEqual([expect.objectContaining({ edit_revision: watch.edit_revision })]);
  await user.click(screen.getByRole("button", { name: "Discard draft and load latest" }));
  await waitFor(() => expect(threshold).toHaveValue("20"));
  await user.clear(threshold);
  await user.type(threshold, "25");
  await user.click(screen.getByRole("button", { name: "Save watch" }));
  await waitFor(() => expect(requests[1]).toMatchObject({ edit_revision: latest.edit_revision, metric: { threshold: 25 } }));
});
