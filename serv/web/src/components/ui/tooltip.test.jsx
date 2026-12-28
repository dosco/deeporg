import React from "react";
import { afterEach, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Tooltip } from "./tooltip";

afterEach(cleanup);

it("shows the tooltip on keyboard focus and hover, dismisses on Escape and scroll", async () => {
  const user = userEvent.setup();
  render(<Tooltip label="Search · ⌘K"><button aria-label="Search" /></Tooltip>);
  const button = screen.getByRole("button", { name: "Search" });
  await user.tab();
  expect(screen.getByText("Search · ⌘K")).toBeVisible();
  await user.keyboard("{Escape}");
  expect(screen.queryByText("Search · ⌘K")).toBeNull();
  expect(button).toHaveFocus();
  await user.hover(button);
  expect(screen.getByText("Search · ⌘K")).toBeVisible();
  fireEvent.scroll(document);
  expect(screen.queryByText("Search · ⌘K")).toBeNull();
});
