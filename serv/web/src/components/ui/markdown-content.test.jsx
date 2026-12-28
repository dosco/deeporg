import React from "react";
import { afterEach, expect, it } from "vitest";
import { cleanup, render, screen, within } from "@testing-library/react";
import { MarkdownContent } from "./markdown-content";

afterEach(cleanup);

it("preserves GFM tables, checklists, reference links and footnotes", async () => {
  const { container } = render(<MarkdownContent value={[
    "# Summary", "", "| Plan | Amount |", "| --- | ---: |", "| Basic | **20** |", "",
    "- [x] Reviewed", "- [ ] ~~Deferred~~", "", "[Source][ref] and https://example.org [^1]",
    "", "[ref]: /report", "[^1]: Only paid accounts.",
  ].join("\n")} />);
  const table = await screen.findByRole("table");
  expect(within(table).getByRole("cell", { name: "20" })).toHaveStyle({ textAlign: "right" });
  expect(screen.getAllByRole("checkbox")[0]).toBeChecked();
  expect(screen.getAllByRole("checkbox")[1]).toBeDisabled();
  expect(container.querySelector("del")).toHaveTextContent("Deferred");
  expect(screen.getByRole("link", { name: "Source" })).toHaveAttribute("href", "/report");
  expect(screen.getByRole("link", { name: "https://example.org" })).toHaveAttribute("href", "https://example.org");
  expect(screen.getByText(/Only paid accounts/)).toBeInTheDocument();
});

it("renders HTML as text, blocks active URLs and never loads images from answers", async () => {
  const { container } = render(<MarkdownContent value={[
    '<img src="x" onerror="alert(1)">', "", "<script>alert(2)</script>", "",
    "[one](javascript:alert(3)) [two](data:text/html,hi) [three](//example.org) [four](javascript&#58;alert(4))",
    "", "![chart](https://example.org/image.png)", "", "[![report](https://example.org/chart.png)](/report)", "", "~~~html", "<b>copy as text</b>", "~~~",
  ].join("\n")} />);
  const chart = await screen.findByRole("link", { name: "chart" });
  expect(chart).toHaveAttribute("href", "https://example.org/image.png");
  expect(chart).toHaveAttribute("rel", "noreferrer noopener");
  expect(screen.getByRole("link", { name: "report" })).toHaveAttribute("href", "/report");
  expect(container.querySelector("img,script,b,a a")).toBeNull();
  expect(container).toHaveTextContent('<img src="x" onerror="alert(1)">');
  expect(container).toHaveTextContent("<b>copy as text</b>");
  for (const name of ["one", "two", "three", "four"]) {
    expect(screen.getByRole("link", { name })).toHaveAttribute("href", "#");
  }
});

it("preserves report labels, escaped pipes, numeric alignment and identifiers", async () => {
  const { container } = render(<MarkdownContent value={[
    "# Evaluation summary `agent_eval_run`", "", "> **Safety checks** passed.", "",
    "Task ID | Failure category | Count", "--- | :---: | ---:",
    "task\\|2 | invalid_oracle_details | 10", "", "Safety **and** _accuracy_",
  ].join("\n")} />);
  const table = await screen.findByRole("table");
  expect(within(table).getByRole("cell", { name: "task|2" })).toBeVisible();
  expect(within(table).getByText("invalid_oracle_details")).toHaveStyle({ textAlign: "center" });
  expect(within(table).getByText("10")).toHaveStyle({ textAlign: "right" });
  expect(container.querySelector("blockquote strong")).toHaveTextContent("Safety checks");
  expect(container.querySelector("h1 code")).toHaveTextContent("agent_eval_run");
  expect(container.querySelector("em")).toHaveTextContent("accuracy");
});

it("keeps nested and numbered lists, links and inline code separate", async () => {
  const { container } = render(<MarkdownContent value={[
    "2. Orders", "   - ***First***", "   - See **https://example.org**.",
    "3. Read [the **report**][id]  ", "   `a * b &amp; c`",
    "", '[ID]: /report "Technical report"',
  ].join("\n")} />);
  const report = await screen.findByRole("link", { name: "the report" });
  expect(report).toHaveAttribute("href", "/report");
  expect(container.querySelector("ol")).toHaveAttribute("start", "2");
  expect(container.querySelector("ol ul em strong")).toHaveTextContent("First");
  expect(container.querySelector("strong a")).toHaveAttribute("href", "https://example.org");
  expect(container.querySelector("li br")).toBeInTheDocument();
  expect(container.querySelector("code")).toHaveTextContent("a * b &amp; c");
});

it("keeps an incomplete stream readable and its fenced text literal", async () => {
  const { container, rerender } = render(<MarkdownContent value={"## Results\n\n**pending [details]("} />);
  await screen.findByRole("heading", { name: "Results" });
  expect(container).toHaveTextContent("**pending [details](");
  expect(container.querySelector("strong,a")).toBeNull();
  const body = "~~~\n[ref]: /private\n**plain**\n";
  rerender(<MarkdownContent value={"~~~~json\r\n" + body} />);
  expect(container.querySelector("pre code").textContent).toBe(body);
  rerender(<MarkdownContent value={"~~~~json\n" + body + "~~~~\n\n[ref]"} />);
  expect(container.querySelector("pre code").textContent).toBe(body);
  expect(container.querySelector("a")).toBeNull();
});

it("scopes footnotes to their message and leaves unsafe destinations inert", async () => {
  const text = "First[^a]\n\n[^a]: note\n\n[escaped](/&#47;example.org) [control](java&#9;script:bad)";
  const { container } = render(<><MarkdownContent value={text} /><MarkdownContent value={text} /></>);
  await screen.findAllByRole("list", { name: "Footnotes" });
  const refs = Array.from(container.querySelectorAll("sup a"), a => a.getAttribute("href").slice(1));
  expect(new Set(refs).size).toBe(2);
  for (const id of refs) expect(document.getElementById(id)).toHaveTextContent("note");
  for (const link of screen.getAllByRole("link", { name: /escaped|control/ })) {
    expect(link).toHaveAttribute("href", "#");
  }
});

it("bounds deep nesting and keeps unsupported content visible", async () => {
  const { container } = render(<MarkdownContent value={"> ".repeat(2000) + "deep"} />);
  expect(await screen.findByText(/deep/)).toBeVisible();
  expect(container.querySelectorAll("blockquote").length).toBeLessThan(20);
});
