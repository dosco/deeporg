import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ConsoleProvider } from "@/components/Layout/console-context";
import QueryEditor from "./QueryEditor";

function page(id = "71", revision = "one") {
  const bootstrap = { identity: { user_ref: "sam" }, account: { id }, scope: { access_revision: revision } };
  return <ConsoleProvider value={{ bootstrap }}><QueryEditor /></ConsoleProvider>;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("opens without introspection, sends variables, and clears results and history on a new grant", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data: { total: 42 } })));
  const { rerender } = render(page());
  expect(fetch).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Variables" }));
  fireEvent.change(screen.getByLabelText("Variables JSON"), { target: { value: '{"id": 1}' } });
  fireEvent.keyDown(screen.getByLabelText("GraphQL query"), { key: "Enter", ctrlKey: true });
  await waitFor(() => expect(screen.getByLabelText("Response JSON")).toHaveTextContent("42"));
  expect(fetch).toHaveBeenCalledOnce();
  const [url, request] = fetch.mock.calls[0];
  expect(url).toBe("/api/v1/accounts/71/graphql");
  expect(JSON.parse(request.body)).toMatchObject({ variables: { id: 1 } });
  expect(screen.getByLabelText("Recent operations")).toBeEnabled();
  rerender(page("71", "two"));
  expect(screen.queryByLabelText("Response JSON")).toBeNull();
  expect(screen.getByLabelText("Recent operations")).toBeDisabled();
  expect(screen.queryByLabelText("Variables JSON")).toBeNull();
});

it("cancels running queries and pending completions on account change", async () => {
  vi.stubGlobal("fetch", vi.fn((_, { signal }) => new Promise((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason));
  })));
  const { rerender } = render(page());
  fireEvent.click(screen.getByRole("button", { name: /^Run/ }));
  const field = screen.getByLabelText("GraphQL query");
  const pos = field.value.indexOf("order_by") + 5;
  field.setSelectionRange(pos, pos);
  fireEvent.click(screen.getByRole("button", { name: "Suggest" }));
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/accounts/71/graphql/complete");
  rerender(page("72"));
  for (const [, request] of fetch.mock.calls) expect(request.signal.aborted).toBe(true);
  expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
});

function suggestAt(query, pos = query.length) {
  const view = screen.getByLabelText("GraphQL query");
  fireEvent.change(view, { target: { value: query } });
  view.setSelectionRange(pos, pos);
  fireEvent.click(screen.getByRole("button", { name: "Suggest" }));
  return view;
}

function suggestions() {
  return within(screen.getByRole("listbox", { name: "Suggestions" })).getAllByRole("option");
}

it("narrows the open menu locally and drops it when access changes", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([{ label: "accounts" }, { label: "assets" }])));
  const { rerender } = render(page());
  const view = suggestAt("{ a");
  await waitFor(() => expect(suggestions()).toHaveLength(2));
  fireEvent.change(view, { target: { value: "{ ac" } });
  expect(suggestions().map(x => x.textContent)).toEqual(["accounts"]);
  expect(fetch).toHaveBeenCalledOnce();
  rerender(page("71", "changed"));
  expect(screen.queryByRole("option", { name: /accounts/ })).toBeNull();
  suggestAt("{ ac");
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
});

it("requests a narrower prefix after a full response so later matches stay reachable", async () => {
  const full = Array.from({ length: 40 }, (_, i) => ({ label: "aa_" + i }));
  vi.stubGlobal("fetch", vi.fn(async (_, { body }) => Response.json(JSON.parse(body).prefix === "a" ? full : [{ label: "az" }])));
  render(page());
  const view = suggestAt("{ a");
  await waitFor(() => expect(suggestions()).toHaveLength(40));
  fireEvent.change(view, { target: { value: "{ az" } });
  await waitFor(() => expect(suggestions().map(x => x.textContent)).toEqual(["az"]));
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("replaces the rest of an argument and keeps its existing colon and value", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([{ label: "limit", kind: "argument" }])));
  render(page());
  const view = suggestAt("{ orders(liXX: 3) { id } }", "{ orders(li".length);
  await screen.findByRole("option", { name: /limit/ });
  fireEvent.keyDown(view, { key: "Enter" });
  expect(view).toHaveValue("{ orders(limit: 3) { id } }");
  expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ operation: "query", scope: "argument", path: ["orders"], prefix: "li" });
});

it("uses the keyboard to browse, dismiss, and accept suggestions without running a query", async () => {
  vi.stubGlobal("fetch", vi.fn());
  render(page());
  const field = suggestAt("s");
  const press = (key, ctrlKey = false) => fireEvent.keyDown(field, { key, ctrlKey });
  expect(suggestions()[0]).toHaveTextContent("subscription");
  press("Escape");
  expect(screen.queryByRole("listbox")).toBeNull();
  fireEvent.change(field, { target: { value: "" } });
  press(" ", true);
  press("ArrowDown");
  const selected = suggestions()[1];
  expect(selected).toHaveAttribute("aria-selected", "true");
  expect(field).toHaveAttribute("aria-activedescendant", selected.id);
  press("Tab");
  expect(field).toHaveValue("mutation");
  expect(screen.queryByRole("listbox")).toBeNull();
  expect(press("Tab")).toBe(true);
  expect(fetch).not.toHaveBeenCalled();
});

it("cancels completion when the cursor moves away from the requested word", () => {
  vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
  render(page());
  const field = suggestAt("{ ord");
  const { signal } = fetch.mock.calls[0][1];
  field.setSelectionRange(0, 0);
  fireEvent.select(field);
  expect(signal.aborted).toBe(true);
});

it("keeps the DOM bounded for large responses and folds nested JSON without interpreting markup", async () => {
  const rows = Array.from({ length: 2500 }, (_, i) => i || "<img src=x> [");
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data: { rows } })));
  render(page());
  fireEvent.click(screen.getByRole("button", { name: /^Run/ }));
  const output = await screen.findByLabelText("Response JSON");
  expect(output.querySelector("img")).toBeNull();
  expect(output).toHaveTextContent("<img src=x> [");
  expect(output.querySelectorAll(".code-line").length).toBeLessThan(200);
  fireEvent.click(within(output).getByRole("button", { name: "Collapse line 3" }));
  expect(output).not.toHaveTextContent("<img");
  fireEvent.click(within(output).getByRole("button", { name: "Expand line 3" }));
  fireEvent.scroll(output, { target: { scrollTop: 2500 * 22 } });
  expect(output).toHaveTextContent("2499");
});

it("keeps large pasted documents editable without rendering an unbounded highlight layer", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([{ label: "orders" }])));
  render(page());
  const before = "\n".repeat(2100) + "{ ord";
  const field = suggestAt(before);
  expect(field.parentElement.querySelector("pre")).toBeNull();
  fireEvent.click(await screen.findByRole("option", { name: "orders" }));
  expect(field).toHaveValue(before + "ers");
});
