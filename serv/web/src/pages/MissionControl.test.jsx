import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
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
    expect(screen.queryByText(/Set an identity/)).not.toBeInTheDocument();
  });

  it("asks for an identity when there is neither a session nor a dev identity", async () => {
    renderTasks({ identity: { role: "anon", authenticated: false } });
    expect(await screen.findByText(/Set an identity/)).toBeInTheDocument();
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
