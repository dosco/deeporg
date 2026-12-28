import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it } from "vitest";
import { Tabs, TabsList, TabsContent, TabsTrigger } from "./tabs";

afterEach(cleanup);

it("moves focus and selection together, skipping disabled tabs and linking the active panel", async () => {
  const user = userEvent.setup();
  render(
    <Tabs defaultValue="a">
      <TabsList aria-label="Report">
        <TabsTrigger value="a">Summary</TabsTrigger>
        <TabsTrigger value="b" disabled>Unavailable</TabsTrigger>
        <TabsTrigger value="c">Details</TabsTrigger>
      </TabsList>
      <TabsContent value="a">First page</TabsContent>
      <TabsContent value="b">Second page</TabsContent>
      <TabsContent value="c">Third page</TabsContent>
    </Tabs>
  );
  const active = () => screen.getByRole("tab", { selected: true });
  await user.tab();
  expect(active()).toHaveFocus();
  await user.keyboard("{ArrowRight}");
  expect(active()).toHaveTextContent("Details");
  expect(active()).toHaveFocus();
  const panel = screen.getByRole("tabpanel", { name: "Details" });
  expect(active()).toHaveAttribute("aria-controls", panel.id);
  expect(panel).toHaveTextContent("Third page");
  expect(screen.queryByText("First page")).toBeNull();
  await user.keyboard("{ArrowRight}");
  expect(active()).toHaveTextContent("Summary");
  await user.keyboard("{End}");
  expect(active()).toHaveTextContent("Details");
  await user.keyboard("{Home}");
  expect(active()).toHaveTextContent("Summary");
});
