import React from "react";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vitest";

import { AnswerDisplays, chartPlan, niceTicks, valueAt } from "./AnswerDisplay";

afterEach(cleanup);

const barHint = {
  root: "accounts",
  kind: "bar",
  columns: [
    { name: "id", role: "key" },
    { name: "name", role: "text", type: "text" },
    { name: "mrr", role: "measure", type: "numeric" },
  ],
  rows: [
    { id: 3, name: "Meridian Robotics", mrr: 12000 },
    { id: 9, name: "Northwind", mrr: 9500.5 },
    { id: 4, name: "Contoso", mrr: 4000 },
  ],
  row_count: 3,
};

const lineHint = {
  root: "invoices",
  kind: "line",
  columns: [
    { name: "month", role: "time", type: "date" },
    { name: "sum_amount", role: "measure", aggregate: "sum" },
  ],
  // Out of order on purpose: a line is drawn in time order.
  rows: [
    { month: "2026-03-01", sum_amount: "300" },
    { month: "2026-01-01", sum_amount: "100" },
    { month: "2026-02-01", sum_amount: "250" },
  ],
  row_count: 3,
};

describe("answer displays", () => {
  it("draws a ranked bar list in the query's order with each value", () => {
    render(<AnswerDisplays hints={[barHint]} />);
    const list = screen.getByRole("list", { name: "Mrr by name" });
    const items = within(list).getAllByRole("listitem");
    expect(items.map((item) => item.textContent)).toEqual([
      expect.stringContaining("Meridian Robotics"),
      expect.stringContaining("Northwind"),
      expect.stringContaining("Contoso"),
    ]);
    expect(items[1].textContent).toContain("9,500.5");
  });

  it("switches a chart to its table and hides key columns", async () => {
    const user = userEvent.setup();
    render(<AnswerDisplays hints={[barHint]} />);
    await user.click(screen.getByRole("button", { name: "Table" }));
    const headers = screen.getAllByRole("columnheader").map((header) => header.textContent);
    expect(headers).toEqual(["Name", "Mrr"]);
    expect(screen.getAllByRole("row")).toHaveLength(4);
    await user.click(screen.getByRole("button", { name: "Chart" }));
    expect(screen.getByRole("list", { name: "Mrr by name" })).toBeTruthy();
  });

  it("orders a line by time and reads points from the keyboard", () => {
    const plan = chartPlan(lineHint);
    expect(plan.chart).toBe("line");
    expect(plan.points.map((point) => point.values[0])).toEqual([100, 250, 300]);
    render(<AnswerDisplays hints={[lineHint]} />);
    const chart = screen.getByRole("img", { name: /Sum amount over month, 3 points/ });
    fireEvent.keyDown(chart, { key: "ArrowRight" });
    expect(screen.getByRole("status").textContent).toContain("100");
    fireEvent.keyDown(chart, { key: "ArrowRight" });
    expect(screen.getByRole("status").textContent).toContain("250");
  });

  it("opens trends in 3D and keeps the selected date and series values in 2D", async () => {
    const user = userEvent.setup();
    const hint = {
      ...lineHint,
      columns: [...lineHint.columns, { name: "refunds", role: "measure" }],
      rows: lineHint.rows.map((row) => ({ ...row, refunds: 10 })),
    };
    render(<AnswerDisplays hints={[hint]} />);
    const chart = screen.getByRole("img", { name: /3D view/ });
    expect(within(chart).getByText("Refunds")).toBeTruthy();
    expect(screen.getByRole("button", { name: "3D", pressed: true })).toBeTruthy();
    chart.focus();
    await user.keyboard("{ArrowRight}");
    const selected = screen.getByRole("status").textContent;
    expect(selected).toMatch(/Jan 1.*100.*Refunds10/);
    await user.click(screen.getByRole("button", { name: "2D" }));
    expect(screen.getByRole("img", { name: /2D view/ })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe(selected);
    await user.click(screen.getByRole("button", { name: "3D" }));
    expect(screen.getByRole("img", { name: /3D view/ })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe(selected);
  });

  it("draws nothing for a single value the answer already states", () => {
    const { container } = render(<AnswerDisplays hints={[{ root: "tickets", kind: "value", columns: [{ name: "count_id", role: "measure", aggregate: "count" }], rows: [{ count_id: 7 }], row_count: 1 }]} />);
    expect(container.textContent).toBe("");
  });

  it("keeps a table behind a toggle and pages long tables", async () => {
    const user = userEvent.setup();
    const rows = Array.from({ length: 12 }, (_, index) => ({ subject: `Ticket ${index}`, status: "open" }));
    render(<AnswerDisplays hints={[{ root: "support_tickets", kind: "table", columns: [{ name: "subject", role: "text" }, { name: "status", role: "text" }], rows, row_count: 60, truncated: true }]} />);
    expect(screen.queryByRole("table")).toBeNull();
    await user.click(screen.getByRole("button", { name: /Show table · first 12 of 60 rows/ }));
    expect(screen.getAllByRole("row")).toHaveLength(9);
    await user.click(screen.getByRole("button", { name: "Show all 12 rows" }));
    expect(screen.getAllByRole("row")).toHaveLength(13);
  });

  it("falls back to a table when values don't fit the suggested form", () => {
    expect(chartPlan({ ...barHint, rows: [{ name: "A", mrr: -5 }, { name: "B", mrr: 3 }] }).chart).toBe("");
    expect(chartPlan({ ...lineHint, rows: [{ month: "not a date", sum_amount: 1 }, { month: "later", sum_amount: 2 }] }).chart).toBe("");
  });

  it("captions each display with its question when a lead reply has several", () => {
    render(<AnswerDisplays hints={[{ ...barHint, question: "Top accounts by MRR?" }, { ...lineHint, question: "Invoice totals by month?" }]} />);
    expect(screen.getByText("Top accounts by MRR?")).toBeTruthy();
    expect(screen.getByText("Invoice totals by month?")).toBeTruthy();
  });

  it("reads nested paths and picks clean ticks", () => {
    expect(valueAt({ owner: { name: "Ana" } }, "owner.name")).toBe("Ana");
    expect(niceTicks(0, 12000)).toEqual([0, 5000, 10000, 15000]);
    expect(niceTicks(0, 300)).toEqual([0, 100, 200, 300]);
    expect(niceTicks(0, 0.01, 4, 0.01)).toEqual([0, 0.01]);
    expect(niceTicks(0, Number.MIN_VALUE)).toEqual([0, Number.MIN_VALUE]);
    expect(chartPlan({ ...lineHint, rows: [
      { month: "2026-01-01", sum_amount: -Number.MAX_VALUE },
      { month: "2026-02-01", sum_amount: Number.MAX_VALUE },
    ] }).chart).toBe("");
  });
});

describe("money and chart selection", () => {
  const hint = {
    kind: "bar", root: "accounts", label: "account.name",
    columns: [
      { name: "plan", role: "text" },
      { name: "account.name", role: "text" },
      { name: "net_sales_cents", role: "measure" },
    ],
    rows: [
      { plan: "Large", account: { name: "Alpha" }, net_sales_cents: 610000 },
      { plan: "Large", account: { name: "Beta" }, net_sales_cents: "3250" },
    ],
  };

  it("uses the selected label, preserves context in the table and never rewrites raw rows", async () => {
    const user = userEvent.setup();
    const columns = [...hint.columns, { name: "currency", role: "text" }];
    const rows = hint.rows.map((row) => ({ ...row, currency: "USD" }));
    render(<AnswerDisplays hints={[{ ...hint, columns, rows }]} />);
    const bars = screen.getByRole("list", { name: /Net sales/ });
    expect(within(bars).getByText("Alpha")).toBeTruthy();
    expect(within(bars).getByText("$6,100")).toBeTruthy();
    expect(within(bars).getByText("$32.50")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Table" }));
    expect(screen.getByRole("columnheader", { name: "Net sales" })).toBeTruthy();
    expect(screen.getAllByText("Large")).toHaveLength(2);
    expect(screen.getByText("$32.50")).toBeTruthy();
    expect(rows[1].net_sales_cents).toBe("3250");
  });

  it("respects table hints, rejects stale labels, partial results and duplicate categories", () => {
    for (const patch of [{ kind: "table" }, { label: "missing" }, { label: "plan" }, { label: undefined }, { truncated: true }]) {
      expect(chartPlan({ ...hint, ...patch }).chart).toBe("");
    }
  });

  it("only converts explicit units and never divides counts", async () => {
    const columns = ["amount_pence", "total_eur_cents", "total_usd", "amount", "count_amount_cents"].map((name) => ({ name, role: "measure" }));
    columns[1].unit = "eur_cents";
    columns[2].unit = "usd_major_units";
    columns.push({ name: "fees_cents", role: "measure", aggregate: "count" });
    const row = { amount_pence: -2525, total_eur_cents: 3045, total_usd: 375, amount: 4545, count_amount_cents: 7, fees_cents: 12 };
    render(<AnswerDisplays hints={[{ kind: "table", columns, rows: [row] }]} />);
    await userEvent.setup().click(screen.getByRole("button", { name: /Show table/ }));
    expect(screen.getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["-£25.25", "€30.45", "$375", "4,545", "7", "12"]);
  });

  it("honors a shared currency and avoids comparing incompatible raw values", () => {
    const columns = [...hint.columns, { name: "currency_code", role: "text" }];
    const rows = hint.rows.map((row) => ({ ...row, currency_code: "EUR" }));
    expect(chartPlan({ ...hint, columns, rows }).measure.currency).toBe("EUR");
    const aliased = [...hint.columns, { name: "denomination", unit: "currency_code", role: "text" }];
    expect(chartPlan({ ...hint, columns: aliased, rows: rows.map((r) => ({ ...r, denomination: "GBP" })) }).measure.currency).toBe("GBP");
    for (const currency_code of ["USD", null, "?", "JPY"]) {
      expect(chartPlan({ ...hint, columns, rows: [rows[0], { ...rows[1], currency_code }] }).chart).toBe("");
    }
  });

  it("formats line axes and keyboard values in the same units, without mixing counts", () => {
    const amount = { name: "sum_amount_cents", role: "measure", unit: "usd_cents", aggregate: "sum" };
    const line = { ...lineHint, columns: [lineHint.columns[0], amount], rows: lineHint.rows.map((row) => ({ ...row, sum_amount_cents: 100 * row.sum_amount })) };
    render(<AnswerDisplays hints={[line]} />);
    const chart = screen.getByRole("img");
    expect(within(chart).getByText("$200")).toBeTruthy();
    fireEvent.keyDown(chart, { key: "ArrowRight" });
    expect(screen.getByRole("status").textContent).toContain("$100");
    expect(chartPlan({ ...line, columns: [...line.columns, lineHint.columns[1]] }).chart).toBe("");
    expect(chartPlan({ ...line, rows: [line.rows[0], line.rows[0]] }).chart).toBe("");
  });
});

it("retains schema units through query aliases and ignores deceptive suffixes", () => {
  const columns = [{ name: "name", role: "text" }, { name: "monthly_amount", role: "measure", unit: "usd_cents" }];
  const rows = [{ name: "First", monthly_amount: 610000 }, { name: "Second", monthly_amount: 520000 }];
  render(<AnswerDisplays hints={[{ kind: "bar", root: "accounts", columns, rows }]} />);
  expect(screen.getByText("$6,100")).toBeTruthy();
  expect(screen.getByText("$5,200")).toBeTruthy();
  const measure = { role: "measure", name: "amount_cents", unit: "number" };
  const plan = chartPlan({ kind: "bar", columns: [columns[0], measure], rows: rows.map((r) => ({ name: r.name, amount_cents: 120 })) });
  expect(plan.bars[0].value).toBe(120);
  expect(plan.measure.currency).toBeUndefined();
});

it("keeps unknown cents unscaled and formats ISO currencies with their actual minor units", () => {
  const columns = [{ name: "species", role: "text" }, { name: "fee", role: "measure", unit: "cents" }];
  const rows = [{ species: "Oak", fee: 4850 }, { species: "Elm", fee: 6250 }];
  const hint = { kind: "bar", label: "species", root: "nursery", columns, rows };
  const raw = chartPlan(hint);
  expect(raw.measure.currency).toBeUndefined();
  expect(raw.caption).toMatch(/cents/);
  expect(raw.bars[0].value).toBe(4850);
  for (const [code, expected] of [["JPY", 4850], ["BHD", 4.85], ["CHF", 48.5]]) {
    const result = chartPlan({ ...hint, columns: [columns[0], { ...columns[1], unit: "minor_units" }, { name: "currency", role: "text" }],
      rows: rows.map((row) => ({ ...row, currency: code })) });
    expect(result.measure.currency).toBe(code);
    expect(result.bars[0].value).toBe(expected);
  }
});
