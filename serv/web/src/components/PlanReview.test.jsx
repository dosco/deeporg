import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { fetchJSON } from "@/services/graphql";
import { PlanReview } from "./PlanReview";

let account = "one";
vi.mock("@/services/graphql", () => ({ fetchJSON: vi.fn() }));
vi.mock("@/services/identity", () => ({
  useOperatorIdentity: () => ({ accountId: account }),
  operatorIdentityKey: i => i.accountId,
}));

afterEach(() => {
  cleanup();
  fetchJSON.mockReset();
  account = "one";
});

const record = { id: "9007199254740993", table: "lots" };
const metric = { name: "m1", label: "Inspection", total: "80", unit: "minutes", delta: "60",
  check: { operator: "at_most", target: "90", met: true } };
const view = {
  snapshot: "current", matches: true, protection: { before: 1, remaining: 1, required: [record] },
  candidates: [record], max_steps: 4, best: "plan_1", choice: "plan_1", measure: "m1",
  formulas: { m1: "sum of minutes" }, limits: [{ name: "m1" }],
  choices: [{ name: "baseline", eligible: false, cost: "0", metrics: [{ ...metric, total: "20" }] },
    { name: "plan_1", assignments: ["Inspect a lot"], eligible: true, cost: "1", metrics: [metric] }],
  total_rows: 1, offset: 0, records: [{ id: record.id, after: "80", delta: "60" }],
};
const request = () => JSON.parse(fetchJSON.mock.lastCall[1].body);
const open = async (result = view) => {
  const user = userEvent.setup();
  const app = render(<PlanReview thread="t" message="m" />);
  expect(fetchJSON).not.toHaveBeenCalled();
  fetchJSON.mockResolvedValueOnce(result);
  await user.click(screen.getByText("Show me…"));
  await screen.findByText("Plan evidence");
  expect(request()).toEqual({ thread: "t", message: "m" });
  expect(fetchJSON.mock.lastCall[1].account).toBe("one");
  return { user, ...app };
};

it("keeps exact IDs, sends assumptions to Core and distinguishes a fresh check from a comparison", async () => {
  const { user } = await open();
  expect(screen.getByText(record.id)).toBeVisible();
  await user.click(screen.getByText("What if…"));
  const limit = screen.getByLabelText("Inspection");
  await user.clear(limit);
  await user.type(limit, "120");
  await user.click(screen.getByRole("checkbox"));
  expect(screen.getByText(/last checked inputs/)).toBeVisible();
  expect(fetchJSON).toHaveBeenCalledTimes(1);
  fetchJSON.mockResolvedValueOnce({ ...view, best: "", choice: "baseline", records: [], total_rows: 0,
    protection: { before: 1, remaining: 0, conflicts: [[record]], restore: [[record]] } });
  await user.click(screen.getByText("Compare"));
  expect(request()).toEqual({ thread: "t", message: "m", snapshot: "current",
    variation: { limits: { m1: "120" }, unavailable: [record] } });
  expect(screen.getByText(/0 feasible plans/)).toBeVisible();
  expect(screen.getByText(/restore a plan/)).toBeVisible();
  fetchJSON.mockResolvedValueOnce({ ...view, matches: false });
  await user.click(screen.getByText("Verify original again"));
  expect(request()).toEqual({ thread: "t", message: "m" });
  expect(screen.getByText(/Evidence changed/)).toBeVisible();
  await user.click(screen.getByText("What if…"));
  expect(screen.getByLabelText("Inspection")).toHaveValue("90");
  await user.click(screen.getByText("Close"));
  expect(screen.queryByText(record.id)).toBeNull();
});

it.each([409, 404])("drops all rows on stale or inaccessible evidence (%s)", async status => {
  const { user } = await open({ ...view, total_rows: 26, records: Array(25).fill(view.records[0]) });
  fetchJSON.mockRejectedValueOnce({ status });
  await user.click(screen.getByText("Next"));
  expect(request()).toMatchObject({ offset: 25, choice: "plan_1", measure: "m1", snapshot: "current" });
  expect(screen.getByRole("alert")).toHaveTextContent(status === 409 ? /records changed/ : /current data and access/);
  expect(screen.queryByText(record.id)).toBeNull();
});

it("cancels access to the old selection on an identity change", async () => {
  const { user, rerender } = await open();
  fetchJSON.mockReturnValueOnce(new Promise(() => {}));
  await user.selectOptions(screen.getByLabelText("Plan"), "baseline");
  expect(request()).toMatchObject({ choice: "baseline", snapshot: "current" });
  const { signal } = fetchJSON.mock.lastCall[1];
  account = "two";
  rerender(<PlanReview thread="t" message="m" />);
  expect(signal.aborted).toBe(true);
  expect(screen.queryByText(record.id)).toBeNull();
  expect(screen.getByText("Show me…")).toBeVisible();
});

it("compares priorities and failures without asking the model or issuing an extra query", async () => {
  const losing = { ...view.choices[1], name: "plan_2", assignments: ["Inspect different lots"],
    comparison: { reason: "preference", measure: "m1" }, metrics: [{ ...metric, total: "89" }] };
  const { user } = await open({ ...view, choices: [
    { ...view.choices[0], metrics: [{ ...metric, check: { met: false, gap: "5" } }] },
    view.choices[1], losing] });
  await user.click(screen.getByText("Why this plan?"));
  expect(screen.getByText(/Inspection misses by 5 minutes/)).toBeVisible();
  expect(screen.getByText(/Inspection is higher \(89 vs 80\)/)).toBeVisible();
  expect(fetchJSON).toHaveBeenCalledTimes(1);
});

it("remembers only a submitted comparison and rechecks past inputs without adding a duplicate", async () => {
  const { user } = await open({ ...view, can_remember: true });
  await user.click(screen.getByText("What if…"));
  await user.click(screen.getByRole("checkbox"));
  const variation = { unavailable: [record] };
  fetchJSON.mockResolvedValueOnce({ ...view, can_remember: true, history: [
    { at: "2026-12-01T10:00:00Z", variation, remaining: 1 },
    { at: "2026-10-01T10:00:00Z" }] });
  await user.click(screen.getByText("Compare"));
  expect(request()).toMatchObject({ remember: true, variation });
  await user.click(screen.getByText(/Previous comparisons/));
  expect(screen.getByText(/Earlier details are unavailable/)).toBeVisible();
  fetchJSON.mockResolvedValueOnce(view);
  await user.click(screen.getByText("Recheck comparison"));
  expect(request()).toMatchObject({ snapshot: "current", variation });
  expect(request().remember).toBeUndefined();
});
