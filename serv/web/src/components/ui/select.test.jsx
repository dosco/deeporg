import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";

import { Select } from "./select";

afterEach(cleanup);

it.each([false, true])("reserves space for one inset chevron and submits the selected value (compact=%s)", async compact => {
  const user = userEvent.setup();
  render(<form>
    <label>Order
      <Select name="order" compact={compact} defaultValue="recent">
        <option value="recent">Recent</option>
        <option value="title">Title A–Z</option>
      </Select>
    </label>
  </form>);
  const field = screen.getByRole("combobox", { name: "Order" });
  expect(field).toHaveClass("appearance-none", "pe-9");
  const icon = field.nextElementSibling;
  expect(icon).toHaveClass("end-3", "size-4", "pointer-events-none");
  expect(icon).toHaveAttribute("aria-hidden", "true");
  await user.selectOptions(field, "title");
  expect(new FormData(field.form).get("order")).toBe("title");
});

it("uses the shared Select wherever the console renders a dropdown", () => {
  const sources = import.meta.glob(["../../**/*.jsx", "!../../**/*.test.jsx", "!./select.jsx"], {
    eager: true, query: "?raw", import: "default",
  });
  const bypasses = Object.keys(sources).filter(path => /<select[\s>]/.test(sources[path]));
  expect(bypasses).toEqual([]);
});
