import React from "react";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { DocumentPlanBlock, DocumentPlanEditor } from "./DocumentPlans";
import { DocumentSheet } from "./DocumentSheet";

const doc = { id: "inspection", revision: 7 };
const block = { id: "plans", kind: "compare_plans", title: "Inspection plans", plan: { measures: [
  { metric_id: "queue", op: "lte", value: "44", prefer: "min" },
  { metric_id: "time", op: "lte", value: "90", reserve: "20" },
] } };
const options = [
  { id: "queue", name: "Queued panels", unit: "panels", source: "app" },
  { id: "time", name: "Inspection time", unit: "minutes", source: "app" },
  { id: "other", name: "Hours available", unit: "hours", source: "secondary" },
];
const baseline = { name: "baseline", metrics: [
  { name: "m1", label: "Queued panels", unit: "panels", total: "70", check: { operator: "at_most", target: "44", met: false } },
  { name: "m2", label: "Inspection time", unit: "minutes", total: "10", check: { operator: "at_most", target: "70", met: true } },
] };
const witness = {
  name: "choice_2",
  steps: [{ action: "assign", table: "lots", id: "9007199254740993" }],
  metrics: [
    { ...baseline.metrics[0], total: "42", check: { operator: "at_most", target: "44", met: true } },
    { ...baseline.metrics[1], total: "80", check: { operator: "at_most", target: "70", met: false } },
  ],
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("compares on demand and applies a reserve override without saving it", async () => {
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_, init) => {
    const command = JSON.parse(init.body);
    requests.push(command);
    if (command.action === "plan_metrics") return Response.json(options.slice(0, 2));
    const feasible = command.reserves.time === "10";
    return Response.json({
      status: feasible ? "feasible" : "infeasible", best: feasible ? witness.name : "",
      trials: 3, choices: [baseline, witness],
      conflicts: feasible ? [] : [["m1", "m2"]],
      limits: [{ name: "m2", attainable: "80", max_reserve: "10", gap: "10", required_limit: "100", witness: witness.name }],
    });
  }));
  const user = userEvent.setup();
  render(<DocumentPlanBlock doc={doc} block={block} />);
  const time = await screen.findByLabelText(/Reserve for Inspection time/);
  expect(time).toHaveValue("20");
  expect(requests).toEqual([{ ...doc, block: "plans", action: "plan_metrics" }]);
  await user.click(screen.getByRole("button", { name: "Compare plans" }));
  expect(await screen.findByText("No tested plan meets every limit")).toBeInTheDocument();
  await user.click(screen.getByText("Capacity and limit details"));
  expect(screen.getByText(/Maximum reserve 10 minutes/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Show plan for this limit" }));
  expect(screen.getByRole("list", { name: "Projected assignments" })).toHaveTextContent("9007199254740993");
  await user.clear(time);
  await user.type(time, "-1");
  expect(screen.getByRole("button", { name: "Compare plans" })).toBeDisabled();
  expect(screen.queryByText("No tested plan meets every limit")).toBeNull();
  await user.clear(time);
  await user.type(time, "10");
  await user.click(screen.getByRole("button", { name: "Compare plans" }));
  expect(await screen.findByText("A feasible plan is available")).toBeInTheDocument();
  expect(requests.at(-1)).toEqual({ ...doc, block: "plans", action: "compare_plans", reserves: { time: "10" } });
  expect(within(screen.getByRole("table")).getByText("42 panels")).toBeInTheDocument();
});

it("does not run from a frozen view", () => {
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  render(<DocumentPlanBlock doc={doc} block={block} frozen />);
  expect(screen.getByText("Open the live document to compare plans.")).toBeInTheDocument();
  expect(fetch).not.toHaveBeenCalled();
});

it("keeps an incomplete search from showing a recommended plan", async () => {
  vi.stubGlobal("fetch", vi.fn(async (_, init) => Response.json(JSON.parse(init.body).action === "plan_metrics"
    ? options.slice(0, 2) : { status: "limited", trials: 0 })));
  const user = userEvent.setup();
  render(<DocumentPlanBlock doc={doc} block={block} />);
  await screen.findByLabelText(/Reserve for Inspection time/);
  await user.click(screen.getByRole("button", { name: "Compare plans" }));
  expect(await screen.findByText(/Feasibility is unknown/)).toBeInTheDocument();
  expect(screen.queryByRole("table")).toBeNull();
});

it("saves structured criteria and blocks a mixed-source configuration", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(options)));
  const save = vi.fn();
  const user = userEvent.setup();
  render(<DocumentPlanEditor doc={doc} block={block} save={save} close={vi.fn()} />);
  const fields = await screen.findAllByLabelText("Saved metric");
  const button = screen.getByRole("button", { name: "Save plan criteria" });
  await user.selectOptions(fields[1], "other");
  expect(button).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("same source");
  await user.selectOptions(fields[1], "time");
  await user.click(button);
  expect(save).toHaveBeenCalledWith(block);
});

it("clears the old result before a denied refresh", async () => {
  let requests = 0;
  vi.stubGlobal("fetch", vi.fn(async () => {
    if (++requests === 1) return Response.json(options.slice(0, 2));
    if (requests === 2) return Response.json({ status: "feasible", best: "baseline", choices: [baseline], trials: 3 });
    return Response.json({ error: "Document unavailable" }, { status: 404 });
  }));
  const user = userEvent.setup();
  const denied = vi.fn();
  render(<DocumentPlanBlock doc={doc} block={block} onFailure={denied} />);
  await screen.findByLabelText(/Reserve for Inspection time/);
  const compare = screen.getByRole("button", { name: "Compare plans" });
  await user.click(compare);
  await screen.findByRole("table");
  await user.click(compare);
  await waitFor(() => expect(denied).toHaveBeenCalledWith(expect.objectContaining({ status: 404 })));
  expect(screen.queryByRole("table")).toBeNull();
});

it("adds a live block through the document editor and keeps preview requests separate", async () => {
  const user = userEvent.setup();
  const calls = [];
  const base = { ...doc, title: "Shift", blocks: [{ id: "note", kind: "markdown", text: "Shift notes" }] };
  const snapshot = { mode: "live", results: {}, execution_id: "execution", inputs: {} };
  let active = base;
  vi.stubGlobal("fetch", vi.fn(async (_, init) => {
    const cmd = JSON.parse(init.body);
    calls.push(cmd);
    if (cmd.action === "history") return Response.json({ head: active.revision, captures: [] });
    if (cmd.action === "plan_metrics") return Response.json(cmd.block ? options.slice(0, 1) : options);
    if (cmd.action === "compare_plans") {
      return Response.json({ status: "feasible", best: "baseline", choices: [baseline], trials: 0 });
    }
    if (cmd.action === "edit") {
      active = { ...base, revision: 8, blocks: [...base.blocks, ...cmd.patch.put] };
    }
    return Response.json({ document: active, access: { role: "owner" }, head: active.revision, snapshot });
  }));
  render(<DocumentSheet target={doc} writable onClose={vi.fn()} />);
  await user.click(await screen.findByRole("button", { name: "Add Compare plans" }));
  await user.selectOptions(await screen.findByLabelText("Saved metric"), "queue");
  await user.type(screen.getByLabelText("Limit value"), "90");
  await user.click(screen.getByRole("button", { name: "Save plan criteria" }));
  await screen.findByLabelText(/Reserve for Queued panels/);
  await user.click(screen.getByRole("button", { name: "Compare plans", exact: true }));
  expect(await screen.findByText("The current plan meets the limits")).toBeInTheDocument();
  const edits = calls.filter(call => call.action === "edit");
  expect(edits).toHaveLength(1);
  expect(edits[0].patch.put[0]).toMatchObject({
    kind: "compare_plans", plan: { measures: [{ metric_id: "queue", op: "lte", value: "90" }] },
  });
  expect(calls.find(call => call.action === "compare_plans")).toMatchObject({
    revision: 8, block: edits[0].patch.put[0].id,
  });
});
