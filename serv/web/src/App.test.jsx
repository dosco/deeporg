import React from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import App from "./App";
import { navigate } from "./app/history";
import { ConsoleProvider } from "./components/Layout/console-context";

vi.mock("./components/Layout/Layout", () => ({ default: ({ children }) => children }));
vi.mock("./pages/MissionControl", () => ({ default: ({ section }) => <p>{section}</p> }));
vi.mock("./pages/QueryEditor", () => ({ default: () => <p>Workbench</p> }));
vi.mock("./pages/AgentChat", () => ({ default: () => <p>Agent</p> }));
vi.mock("./pages/CatalogExplorer", () => ({
  default: ({ title = "Catalog" }) => <input aria-label={title} />,
}));

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", "/");
});

it.each([
  ["/workbench?name=Ab%2BC", "/admin/workbench?name=Ab%2BC", "Workbench"],
  ["/mission?tab=watches&watch_id=42", "/user/watches?watch_id=42", "watches"],
  ["/mission?tab=annotations", "/user/artifacts", "annotations"],
  ["/mission?task_id=5", "/user/tasks?task_id=5", "tasks"],
  ["/setup?token=spent", "/user/agent", "Agent"],
])("replaces the history entry for %s", async (from, to, label) => {
  window.history.replaceState(null, "", from);
  const length = window.history.length;
  render(<ConsoleProvider value={{ bootstrap: {}, isLoading: false }}><App /></ConsoleProvider>);
  await screen.findByText(label);
  expect(window.location.pathname + window.location.search).toBe(to);
  expect(window.history.length).toBe(length);
});

it("keeps local state for query changes and resets it when a different route uses the same page", async () => {
  window.history.replaceState(null, "", "/admin/catalog");
  render(<App />);
  fireEvent.change(await screen.findByLabelText("Catalog"), { target: { value: "customers" } });
  act(() => navigate("/admin/catalog?view=1"));
  expect(screen.getByLabelText("Catalog")).toHaveValue("customers");
  act(() => navigate("/admin/workflows"));
  expect(screen.getByLabelText("Workflows")).toHaveValue("");
});

vi.mock("./pages/Pulse", () => ({ default: () => <p>Pulse</p> }));
vi.mock("./pages/Inbox", () => ({ default: () => <p>Inbox</p> }));
vi.mock("./pages/MRRGuide", () => ({ default: () => <p>Guide</p> }));

const home = { workspaces: [{ id: "user", capabilities: ["pulse"] }, { id: "admin" }] };

it.each([
  ["/", home, "/user/pulse", "Pulse"],
  ["/user", home, "/user/pulse", "Pulse"],
  ["/setup?token=spent", home, "/user/pulse", "Pulse"],
  ["/", {}, "/user/agent", "Agent"],
  ["/", { mrr_guide: true }, "/user/demo", "Guide"],
  ["/user/demo", { ...home, mrr_guide: true }, "/user/demo", "Guide"],
  ["/user/agent?thread=x&message=43", home, "/user/agent?thread=x&message=43", "Agent"],
  ["/user/inbox?review=approval_1", home, "/user/inbox?review=approval_1", "Inbox"],
])("opens %s at the permitted home or preserves its target", async (from, bootstrap, target, label) => {
  window.history.replaceState(null, "", from);
  render(<ConsoleProvider value={{ bootstrap, isLoading: false }}><App /></ConsoleProvider>);
  await screen.findByText(label);
  expect(window.location.pathname + window.location.search).toBe(target);
});

it("waits for sign-in before choosing the home page", async () => {
  const app = bootstrap => <ConsoleProvider value={{ bootstrap, isLoading: false }}><App /></ConsoleProvider>;
  const view = render(app({ identity: { sign_in: { password: true } } }));
  expect(screen.getByText(/Sign in to open/)).toBeVisible();
  expect(window.location.pathname).toBe("/");
  view.rerender(app(home));
  await screen.findByText("Pulse");
  expect(window.location.pathname).toBe("/user/pulse");
});
