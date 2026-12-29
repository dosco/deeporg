import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";

import { CopyLine } from "./copy-button";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it("copies the displayed value and clears feedback when it changes", async () => {
  const user = userEvent.setup();
  const { rerender } = render(<CopyLine label="Address" text="one" />);
  await user.click(screen.getByRole("button", { name: "Copy Address" }));
  expect(await navigator.clipboard.readText()).toBe("one");
  expect(screen.getByRole("button", { name: "Copied" })).toBeInTheDocument();
  rerender(<CopyLine label="Address" text="two" />);
  expect(screen.getByRole("button", { name: "Copy Address" })).toBeInTheDocument();
});

it.each([true, false])("reports the actual result of fallback copying inside a dialog (%s)", async success => {
  const user = userEvent.setup();
  vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("Denied"));
  const fallback = vi.fn(() => success);
  const original = document.execCommand;
  document.execCommand = fallback;
  try {
    render(<dialog open><CopyLine label="Command" text="example" /></dialog>);
    const button = screen.getByRole("button", { name: "Copy Command" });
    await user.click(button);
    expect(fallback).toHaveBeenCalledWith("copy");
    expect(button).toHaveAccessibleName(success ? "Copied" : "Copy failed");
    expect(button).toHaveFocus();
    expect(screen.getByLabelText("Command")).toHaveTextContent("example");
    expect(document.querySelector("textarea")).toBeNull();
  } finally {
    if (original) document.execCommand = original;
    else delete document.execCommand;
  }
});
