import React from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ConsoleProvider } from "../components/Layout/console-context";
import { ReviewInbox } from "./Reviews";
import { WorkMetric } from "./WorkMetric";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const team = { id: "rev1", name: "MRR", team: "Finance", calculation: "Sum active subscriptions" };
const org = { id: "rev2", name: "MRR", calculation: "Monthly recurring revenue" };
const row = { id: "binding_task_23", kind: "work_metric", direction: "incoming", version: "original",
  status: "unbound", actions: ["bind_metric"], detail: { task_id: "23" } };

function show(element, initial = row) {
  let current = initial;
  const commands = [];
  vi.stubGlobal("fetch", vi.fn(async (url, req) => {
    if (String(url).endsWith("/agent/metrics")) return Response.json({
      team_defaults: [team], organization_defaults: [org], metrics: [{ id: "personal", name: "Personal" }],
    });
    const { query, variables } = JSON.parse(req.body);
    if (query.startsWith("mutation")) {
      commands.push(variables);
      current = variables.input.action === "bind_metric"
        ? { ...initial, status: "active", version: "linked", detail: { ...initial.detail, current: team }, actions: ["bind_metric", "unbind_metric"] }
        : { ...row, version: "removed" };
      return Response.json({ data: { gj_review: current } });
    }
    return Response.json({ data: { gj_review: variables.id === current.id ? [current] : [] } });
  }));
  const bootstrap = { workspaces: [{ id: "user", capabilities: ["gj_review"] }] };
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter><ConsoleProvider value={{ bootstrap }}>
    {element}
  </ConsoleProvider></MemoryRouter></QueryClientProvider>);
  return commands;
}

it("selects only a published calculation for an open task and confirms removal separately", async () => {
  const user = userEvent.setup();
  const commands = show(<WorkMetric task={{ id: "23", status: "open" }} />);
  expect(fetch).not.toHaveBeenCalled();
  await user.click(screen.getByText("Published definition"));
  const select = await screen.findByRole("combobox");
  expect([...select.options].map((o) => o.text)).toEqual(["Choose a definition", "MRR · Finance team", "MRR · Organization"]);
  await user.selectOptions(select, "rev1");
  expect(screen.getByText(team.calculation)).toBeVisible();
  await user.click(screen.getByText("Check and use"));
  expect(await screen.findByText("In use · MRR · Finance team")).toBeVisible();
  await user.click(screen.getByText("Remove link"));
  expect(commands).toEqual([{ id: row.id, input: { action: "bind_metric", target: "rev1", expected_version: "original" } }]);
  await user.click(screen.getByText("Confirm removal"));
  await waitFor(() => expect(screen.queryByText(team.calculation)).toBeNull());
  expect(commands[1]).toEqual({ id: row.id, input: { action: "unbind_metric", expected_version: "linked" } });
});

it("offers a new check on a changed routine in the existing Inbox", async () => {
  const user = userEvent.setup();
  const change = { ...row, id: "binding_routine_31", status: "changed", title: "Weekly update",
    actions: ["bind_metric", "unbind_metric"], detail: { watch_id: "31", current: org } };
  const commands = show(<ReviewInbox query={{ data: [change] }} />, change);
  expect(screen.getByText(/published calculation changed/)).toBeVisible();
  expect(screen.getByText(/without a live team sign-in/)).toBeVisible();
  expect(screen.getByRole("link", { name: "Open routine" })).toHaveAttribute("href", "/user/watches?watch_id=31");
  await user.selectOptions(await screen.findByRole("combobox"), "rev2");
  await user.click(screen.getByText("Check and use"));
  expect(commands).toEqual([{ id: change.id, input: { action: "bind_metric", target: "rev2", expected_version: "original" } }]);
});

it("shows a healthy routine link without revealing a former team's formula", async () => {
  const user = userEvent.setup();
  const watch = { id: "31", delivery_json: { kind: "agent" } };
  const linked = { ...row, id: "binding_routine_31", status: "active", actions: ["unbind_metric"], detail: { watch_id: "31" } };
  const commands = show(<WorkMetric watch={watch} />, linked);
  await user.click(screen.getByText("Published definition"));
  expect(await screen.findByText(/current access doesn’t let you view/)).toBeVisible();
  expect(screen.queryByText(team.calculation)).toBeNull();
  await user.click(screen.getByText("Remove link"));
  await user.click(screen.getByText("Confirm removal"));
  expect(commands).toEqual([{ id: linked.id, input: { action: "unbind_metric", expected_version: "original" } }]);
});

it("excludes closed tasks, ordinary watches and one-time check-backs", () => {
  show(<>
    <WorkMetric task={{ id: "23", status: "closed" }} />
    <WorkMetric watch={{ id: "1", delivery_json: { kind: "notification" } }} />
    <WorkMetric watch={{ id: "2", delivery_json: { kind: "agent", agent: { once: true } } }} />
    <WorkMetric watch={{ id: "3", delivery_json: '{"kind":"agent"}' }} reviews={[{ id: "binding_routine_3" }]} />
  </>);
  expect(screen.getByRole("button", { name: "Review definition" })).toBeVisible();
  expect(screen.queryByText("Published definition")).toBeNull();
  expect(fetch).not.toHaveBeenCalled();
});
