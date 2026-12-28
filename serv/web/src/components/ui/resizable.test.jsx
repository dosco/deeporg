import React from "react";
import { afterEach, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { InspectorSplit } from "./resizable";

afterEach(cleanup);

it("preserves the chat when opening the inspector and bounds keyboard resizing", () => {
  const view = inspector => <InspectorSplit inspector={inspector}><input aria-label="Draft" /></InspectorSplit>;
  const { rerender } = render(view(null));
  const draft = screen.getByLabelText("Draft");
  fireEvent.change(draft, { target: { value: "working" } });
  rerender(view(<aside>Details</aside>));
  const divider = screen.getByRole("separator", { name: "Chat width" });
  expect(document.getElementById(divider.getAttribute("aria-controls"))).toContainElement(draft);
  const press = key => fireEvent.keyDown(divider, { key });
  press("ArrowLeft");
  expect(divider).toHaveAttribute("aria-valuenow", "64");
  press("End");
  press("ArrowRight");
  expect(divider).toHaveAttribute("aria-valuenow", "76");
  press("Home");
  press("ArrowLeft");
  expect(divider).toHaveAttribute("aria-valuenow", "48");
  fireEvent.doubleClick(divider);
  expect(divider).toHaveAttribute("aria-valuenow", "65");
  rerender(view(null));
  expect(screen.queryByRole("separator")).toBeNull();
  expect(screen.getByLabelText("Draft")).toHaveValue("working");
});
