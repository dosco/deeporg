import React, { createRef } from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";

import { SearchField } from "../ui";
import { Input } from "./input";
import { Textarea } from "./textarea";

afterEach(cleanup);

it("keeps checkbox, radio and editor semantics when fields share a form", async () => {
  const user = userEvent.setup();
  const note = createRef();
  render(<form>
    <label><Input type="checkbox" name="live" /> Live</label>
    <label><Input type="radio" name="scope" value="team" /> Team</label>
    <label><Input type="radio" name="scope" value="all" disabled /> All</label>
    <Textarea compose ref={note} aria-label="Note" name="note" />
  </form>);
  const live = screen.getByRole("checkbox", { name: "Live" });
  expect(live).toHaveClass("ui-choice");
  expect(live).not.toHaveClass("ui-input");
  await user.click(live);
  await user.click(screen.getByLabelText("Team"));
  await user.click(screen.getByLabelText("All"));
  await user.type(note.current, "Follow up");
  expect(Object.fromEntries(new FormData(note.current.form))).toEqual({ live: "on", scope: "team", note: "Follow up" });
});

it("leaves room for the search icon in compact fields", () => {
  render(<SearchField compact aria-label="Find rows" />);
  const field = screen.getByRole("searchbox", { name: "Find rows" });
  expect(field).toHaveClass("ui-input", "ui-compact", "ps-9");
  expect(field.previousElementSibling).toHaveClass("pointer-events-none", "start-3");
});

it("uses shared fields, dialogs and cards in pages and layout", () => {
  const files = import.meta.glob(["../../pages/**/*.jsx", "../Layout/**/*.jsx", "!../../**/*.test.jsx"], {
    eager: true, query: "?raw", import: "default",
  });
  // Hidden upload/autofill inputs have no visual treatment. The live document
  // editor must match the exact text metrics of the cursor overlay.
  const bypasses = Object.keys(files).filter(path => {
    const source = files[path];
    return /<dialog\b|\bui-(?:input|textarea|panel|button|filter)\b/.test(source)
      || /<input\b(?![^>]*\bhidden\b)/.test(source)
      || (/<textarea\b/.test(source) && !path.endsWith("/DocumentLive.jsx"))
      || /<Input\b[^>]*\btype=["']search["']/.test(source);
  });
  expect(bypasses).toEqual([]);
});
