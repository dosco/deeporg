import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { WorkflowLauncher } from "./WorkflowLauncher";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

function show(code) {
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, req) => {
    const { variables, query } = JSON.parse(req.body);
    if (query.startsWith("query")) return Response.json({ data: { gj_workflow: [{ name: "first", code, source_hash: "v1" }] } });
    requests.push(variables.input);
    return Response.json({ data: { gj_workflow_execution: requests.length === 1
      ? { error: "Connection interrupted" }
      : { result_json: { thread_id: "th_1", status: "draft" } } } });
  }));
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter><WorkflowLauncher name="first" /></MemoryRouter></QueryClientProvider>);
  return requests;
}

it("retains the run key across retries and opens the resulting chat", async () => {
  const requests = show('// @deeporg-checkpoint {"question":"Which step?","next":"second","route":"Ops","options":["A","B"]}');
  const user = userEvent.setup();
  const button = await screen.findByRole("button", { name: "Create private draft" });
  const variables = screen.getByLabelText("Variables (JSON object)");
  await user.clear(variables);
  expect(button).toBeDisabled();
  await user.paste('{"count":1}');
  await user.type(screen.getByLabelText("Task ID (optional)"), "task-one");
  await user.click(button);
  await screen.findByText("Connection interrupted");
  await user.click(button);
  expect(await screen.findByRole("link", { name: "Open workflow in chat" })).toHaveAttribute("href", "/user/agent?thread=th_1");
  expect(requests[0]).toEqual({ workflow_name: "first", expected_source_hash: "v1", checkpoint_key: expect.stringMatching(/^web-/), task_id: "task-one", variables: { count: 1 } });
  expect(requests[1]).toEqual(requests[0]);
});

it("does not launch a continuation directly", async () => {
  show("// @deeporg-resume");
  await screen.findByText(/only after a team answers/);
  expect(screen.queryByRole("button")).toBeNull();
});
