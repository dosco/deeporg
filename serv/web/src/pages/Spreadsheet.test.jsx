import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { calculateSheet, fillFormula } from "../../../../agent/document_formula.mjs";
import { cellInput, displayCell, pasteCells } from "@/lib/document-sheet";
import { DocumentSheet } from "./DocumentSheet";
import forecast from "../../../testdata/documents/order-forecast.json";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const target = { id: "private", revision: 1 };
const rows = [{ status: "closed", count_id: 1 }, { status: "open", count_id: 2 }];
const block = forecast.patch.put[0];
function view(revision = 1, growth = 0.25) {
  const sheet = { ...block.sheet, cells: { ...block.sheet.cells, B2: growth } };
  return {
    document: { ...target, revision, title: "Order forecast", blocks: [{ ...block, sheet }] },
    head: revision, snapshot: {
      execution_id: "exec", mode: "live", digest: "reviewed",
      results: { counts: { rows } }, sheets: { forecast: calculateSheet(sheet, rows) },
    },
  };
}
const cell = (addr) => screen.getByRole("button", { name: addr });
function mount(failure) {
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (_, options) => {
    const req = JSON.parse(options.body);
    calls.push(req);
    if (req.action === "history") return Response.json({ head: req.revision });
    if (req.action === "edit") {
      if (failure) return Response.json({ error: "Refresh before saving" }, { status: failure });
      return Response.json(view(2, 1));
    }
    if (req.action === "capture") {
      const v = view(2, 1);
      v.snapshot.mode = "frozen";
      v.capture = "captured";
      v.snapshot.sheets.forecast.values.B4 = 88;
      return Response.json(v);
    }
    return Response.json(view());
  }));
  render(<DocumentSheet target={target} onClose={vi.fn()} writable />);
  return calls;
}
async function changeGrowth(user) {
  await user.click(await screen.findByRole("button", { name: "B2" }));
  const input = screen.getByLabelText("Demand plan cell B2");
  await user.clear(input);
  await user.type(input, "100%{Enter}");
  expect(cell("B4")).toHaveTextContent("4");
}
it("calculates locally, sends one sparse edit and uses captured values on reopen", async () => {
  const user = userEvent.setup();
  const calls = mount();
  expect(await screen.findByRole("button", { name: "B4" })).toHaveTextContent("3");
  await changeGrowth(user);
  expect(calls).toHaveLength(2);
  expect(screen.getByText("Save report")).toBeDisabled();
  await user.click(screen.getByText("Save revision"));
  await screen.findByText(/Revision 2/);
  expect(calls[2]).toEqual({ ...target, action: "edit", patch: { sheets: [{ id: "forecast", cells: { B2: 1 } }] } });
  await user.click(screen.getByText("Save report"));
  await screen.findByText("Compare with current data");
  expect(cell("B4")).toHaveTextContent("88");
  expect(screen.queryByText("Fill down")).toBeNull();
  expect(screen.getByLabelText("Demand plan cell A1")).toHaveAttribute("readonly");
});
it("pastes a rectangle, adjusts fill references and discards without making a request", async () => {
  const user = userEvent.setup();
  const calls = mount();
  await user.click(await screen.findByRole("button", {name:"C1"}));
  fireEvent.paste(cell("C1"), { clipboardData: { getData: () => "1\t=C1*$B$2\n2\t" } });
  expect(cell("D1")).toHaveTextContent("0.25");
  await user.click(cell("D1"));
  await user.click(screen.getByText("Fill down"));
  expect(cell("D2")).toHaveTextContent("0.5");
  await user.click(cell("D2"));
  expect(screen.getByLabelText("Demand plan cell D2")).toHaveValue("=C2*$B$2");
  await user.selectOptions(screen.getByLabelText("Cell format"), "percent");
  expect(cell("D2")).toHaveTextContent("50.00%");
  await user.click(screen.getByText("Discard changes"));
  expect(cell("D2")).toHaveTextContent("");
  expect(calls).toHaveLength(2);
});
it("retains a conflicted draft and clears it when authorization is lost", async () => {
  const user = userEvent.setup();
  mount(409);
  await changeGrowth(user);
  await user.click(screen.getByText("Save revision"));
  expect(await screen.findByRole("alert")).toHaveTextContent("Refresh");
  expect(cell("B4")).toHaveTextContent("4");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: "Unavailable" }, {status:404})));
  await user.click(screen.getByText("Refresh"));
  await waitFor(() => expect(screen.queryByText("Demand plan")).toBeNull());
  expect(screen.queryByText("Save revision")).toBeNull();
});
it("sorts and searches the source preview without changing the named ranges", async () => {
  const user = userEvent.setup();
  const calls = mount();
  await user.click(await screen.findByText(/Query ranges/));
  const sort = screen.getByRole("button",{name:/Statuses/});
  await user.click(sort);
  await user.click(sort);
  await user.type(screen.getByLabelText("Find query rows"), "closed");
  const preview = within(screen.getByRole("table", { name: "Read-only query rows" }));
  expect(preview.queryByRole("cell", { name: "open" })).toBeNull();
  expect(preview.getByRole("cell", { name: "closed" })).toBeInTheDocument();
  expect(cell("B3")).toHaveTextContent("2");
  expect(cell("B5")).toHaveTextContent("3");
  expect(calls).toHaveLength(2);
});
it("shares deterministic reference, rounding, date and error behavior with Goja", () => {
  const sheet = { cells: {
    A1: 3, A2: 5, A3: "=SUM(A1:A2)", A4: "=ROUND(-1.005,2)", A5: "=IF(FALSE,1/0,A3)",
    B1: "=DATE(2026,5,31)", B2: "=MONTH(B1)", B3: "=IFERROR(B4,9)", B4: "=1/0",
    C1: "=SUMIF(Labels,\"open\",Volumes)", C2: "=COUNTIF(Volumes,\">1\")", C3: "=COUNTA(A1:A6)", C4: "=SUMPRODUCT(Volumes,Volumes)",
  }, ranges: { Labels:"status",Volumes:"count_id" } };
  const {values,errors}=calculateSheet(sheet, rows);
  expect(values).toMatchObject({ A3:8,A4:-1.01,A5:8,B2:5,B3:9,B4:"#DIV/0!",C1:2,C2:1,C3:5,C4:5 });
  expect(errors).toEqual({ B4:"#DIV/0!" });
  expect(displayCell(values.B1,"date")).toBe("2026-05-31");
  expect(fillFormula('=IF($A1="A1",B$2,0)',1,1)).toBe('=IF($A2="A1",C$2,0)');
  expect(() => pasteCells("Z100","1\t2")).toThrow();
  expect(cellInput("0.75%")).toBe(0.0075);
  for (const x of ["=A1", "=B1+1", "=NOW()", "=INDIRECT(A2)", "=window.open()", "=SUM(A1:A101)"]) {
    expect(() => calculateSheet({ cells: { A1:x, B1:"=A1" } })).toThrow();
  }
  expect(calculateSheet({cells:{A1:'=COUNT(Values)'},ranges:{Values:"text"}},[{text:"=1+1"}]).values.A1).toBe(0);
});
it("rejects an invalid local formula before a revision can be saved", async () => {
  const user = userEvent.setup();
  const calls = mount();
  await user.click(await screen.findByRole("button", { name: "B2" }));
  const bar = screen.getByLabelText("Demand plan cell B2");
  await user.clear(bar);
  await user.type(bar, "=B4{Enter}");
  expect(await screen.findByRole("alert")).toHaveTextContent("Circular reference");
  expect(cell("B4")).toHaveTextContent("3");
  expect(screen.queryByText("Save revision")).toBeNull();
  expect(calls).toHaveLength(2);
});
