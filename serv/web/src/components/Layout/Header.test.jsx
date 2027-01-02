import React from "react";
import axe from "axe-core";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MemoryRouter } from "@/test/MemoryRouter";

import { ThemeProvider } from "@/components/theme-provider";
import Header, { RAIL_COLLAPSED_KEY } from "./Header";
import { ConsoleProvider } from "./console-context";

afterEach(() => {
  cleanup();
  localStorage.clear();
  vi.unstubAllGlobals();
});

function renderHeader(bootstrap, route = "/user/agent") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ThemeProvider defaultTheme="light">
        <ConsoleProvider value={{ bootstrap, isLoading: false, error: null }}>
          <MemoryRouter initialEntries={[route]}>
            <Header />
          </MemoryRouter>
        </ConsoleProvider>
      </ThemeProvider>
    </QueryClientProvider>
  );
}

describe("console header", () => {
  it("keeps the mobile menu if the window narrows while the header mounts", () => {
    let wide = true;
    vi.stubGlobal("matchMedia", query => ({
      get matches() { return query.includes("min-width") && wide; },
      addEventListener() { wide = false; },
      removeEventListener() {},
    }));
    renderHeader({ workspaces: [{ id: "user" }] }, "/user/documents");
    const nav = within(screen.getByRole("navigation", { name: "User workspace" }));
    expect(nav.getAllByRole("link")).toHaveLength(3);
    expect(nav.getByRole("button", { name: "More" })).toBeInTheDocument();
  });

  it("keeps the current mobile view and only available destinations in More", () => {
    renderHeader({ workspaces: [{ id: "admin" }] }, "/admin/config");
    fireEvent.click(screen.getByRole("button", { name: "More" }));
    const menu = within(screen.getByRole("navigation", { name: "All views" }));
    expect(menu.getByRole("link", { name: "Config" })).toHaveAttribute("aria-current", "page");
    expect(menu.queryByRole("link", { name: /Setup|Security/ })).toBeNull();
    fireEvent.click(menu.getByRole("link", { name: "Workflows" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(localStorage.getItem("graphjin-console-last-route:admin")).toBe("/admin/workflows");
  });

  it("omits the switch when only one workspace is available", () => {
    renderHeader({ scope: { environment: "agentic" }, identity: { role: "user" }, workspaces: [{ id: "user" }] });
    expect(screen.queryByRole("group", { name: "Workspace" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Admin" })).not.toBeInTheDocument();
    expect(screen.getByRole("navigation", { name: "User workspace" })).toBeInTheDocument();
  });

  it("groups desktop links and keeps the current page accessible when folded", () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
    renderHeader({ workspaces: [{ id: "user" }, { id: "admin" }] }, "/user/documents");
    const tabs = within(screen.getByRole("group", { name: "Workspace" }));
    expect(tabs.getByRole("button", { name: "User" })).toHaveAttribute("aria-current", "page");
    expect(tabs.getByRole("button", { name: "Admin" })).toBeInTheDocument();
    expect(tabs.queryByRole("button", { name: "Trainer" })).toBeNull();
    const nav = within(screen.getByRole("navigation", { name: "User workspace" }));
    expect(nav.getAllByRole("heading").map(node => node.textContent)).toEqual(["Workspace", "Agent tools"]);
    fireEvent.click(screen.getByRole("button", { name: "Collapse menu" }));
    expect(nav.queryByRole("heading")).toBeNull();
    expect(nav.getByRole("link", { name: "Documents" })).toHaveAttribute("aria-current", "page");
  });

  it("keeps account and appearance choices accessible from the compact controls", () => {
    const account = { id: "7", name: "Default account", role: "user" };
    renderHeader({ account, scope: { environment: "agentic" }, directory: { accounts: [account] }, workspaces: [{ id: "user" }] });
    const switcher = screen.getByRole("button", { name: "Accounts and access" });
    expect(switcher).toHaveAccessibleDescription(account.name);
    expect(switcher.textContent).toBe("");
    fireEvent.click(switcher);
    expect(screen.getByRole("combobox", { name: "Active account" })).toHaveValue("7");
    expect(screen.getByRole("textbox", { name: "What do you need to do?" })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Close" }));

    expect(screen.queryByRole("radiogroup", { name: "Appearance" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /Light theme .* Switch to system/ }));
    fireEvent.click(screen.getByRole("button", { name: /System theme .* Switch to dark/ }));
    fireEvent.click(screen.getByRole("button", { name: "Identity" }));
    expect(screen.getByRole("radio", { name: "Dark" })).toHaveAttribute("aria-checked", "true");
    fireEvent.click(screen.getByRole("radio", { name: "Light" }));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.getByRole("button", { name: /Light theme/ })).toBeInTheDocument();
  });

  it("has no detectable accessibility violations in the default shell", async () => {
    const { container } = renderHeader({
      scope: { environment: "dev" },
      identity: { role: "admin" },
      workspaces: [{ id: "user" }, { id: "admin" }],
    });
    const result = await axe.run(container);
    expect(result.violations).toEqual([]);
  });

  it("searches just the available commands and navigates by keyboard", async () => {
    renderHeader({ workspaces: [{ id: "user" }, { id: "admin" }] });
    fireEvent.keyDown(window, { key: "k", ctrlKey: true });
    const menu = screen.getByRole("dialog", { name: "Command menu" });
    const search = screen.getByRole("combobox", { name: /Search console/ });
    const selected = () => document.getElementById(search.getAttribute("aria-activedescendant"));
    expect(screen.queryByRole("option", { name: /Security|Setup|Trainer/ })).toBeNull();
    expect(selected()).toHaveTextContent("Agent");
    fireEvent.keyDown(search, { key: "ArrowDown" });
    expect(selected()).toBe(screen.getAllByRole("option")[1]);
    expect(selected()).toHaveAttribute("aria-selected", "true");
    expect((await axe.run(menu)).violations).toEqual([]);
    fireEvent.change(search, { target: { value: "does not exist" } });
    expect(search).not.toHaveAttribute("aria-activedescendant");
    expect(screen.getByText("No matches")).toBeVisible();
    fireEvent.keyDown(search, { key: "Enter" });
    fireEvent.change(search, { target: { value: "wkb" } });
    expect(selected()).toHaveTextContent("Workbench");
    fireEvent.keyDown(search, { key: "Enter", isComposing: true });
    expect(menu).toBeInTheDocument();
    fireEvent.keyDown(search, { key: "Enter" });
    expect(menu).not.toBeInTheDocument();
    expect(localStorage.getItem("graphjin-console-last-route:admin")).toBe("/admin/workbench");
  });

  it("opens a sheet from a search action and clears the query after dismissal", () => {
    renderHeader({ workspaces: [{ id: "user" }] });
    const search = screen.getByRole("button", { name: "Search console" });
    fireEvent.click(search);
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "settings" } });
    fireEvent.click(screen.getByRole("option", { name: /Identity/ }));
    const sheet = screen.getByRole("dialog", { name: "Identity" });
    expect(sheet).toHaveAccessibleDescription("Your console session on this server.");
    fireEvent(sheet, new Event("cancel", { cancelable: true }));
    expect(screen.queryByRole("dialog")).toBeNull();
    fireEvent.click(search);
    expect(screen.getByRole("combobox")).toHaveValue("");
  });

  it("asks a JWT-only server's visitor to sign in instead of offering dev headers", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ user_id: "demo-operator" }), { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    renderHeader({
      scope: { environment: "agentic" },
      identity: { role: "anon", authenticated: false, sign_in: { methods: ["demo", "token"] } },
      workspaces: [{ id: "user" }],
    });

    expect(await screen.findByRole("heading", { name: "Sign in" })).toBeInTheDocument();
    expect(screen.queryByText("User ID")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Access token")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /demo operator/ }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    const [url, options] = fetchMock.mock.calls[0];
    expect(url).toBe("/api/v1/auth/session");
    expect(options.method).toBe("POST");
    expect(JSON.parse(options.body)).toEqual({ method: "demo" });
  });

  it("lets the walkthrough present its own sign-in on the demo landing page", () => {
    renderHeader({
      mrr_guide: true,
      scope: { environment: "agentic" },
      identity: { role: "anon", sign_in: { methods: ["demo", "token"] } },
      workspaces: [{ id: "user" }],
    }, "/user/demo");
    expect(screen.getByRole("link", { name: "SaaS Ops walkthrough" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Sign in" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
    expect(screen.getByRole("heading", { name: "Sign in" })).toBeInTheDocument();
  });

  it("shows the signed-in session and offers sign out", () => {
    renderHeader({
      scope: { environment: "agentic" },
      identity: { role: "admin", authenticated: true, session: true, display_name: "Ana Ruiz" },
      workspaces: [{ id: "user" }],
    });
    fireEvent.click(screen.getByRole("button", { name: "Signed in as Ana Ruiz" }));
    expect(screen.getByRole("button", { name: /Sign out/ })).toBeInTheDocument();
    expect(screen.getByText("admin")).toBeInTheDocument();
  });

  it("falls back to Runtime if the saved admin page was removed", () => {
    const key = "graphjin-console-last-route:admin";
    localStorage.setItem(key, "/admin/removed");
    renderHeader({ identity: { role: "admin" }, workspaces: [{ id: "user" }, { id: "admin" }] });
    fireEvent.click(screen.getByRole("button", { name: "Admin" }));
    expect(localStorage.getItem(key)).toBe("/admin/runtime");
  });

  it("folds the rail to icons and remembers it", () => {
    const bootstrap = { scope: { environment: "agentic" }, identity: { role: "admin" }, workspaces: [{ id: "user" }, { id: "admin" }] };
    const { container, unmount } = renderHeader(bootstrap);
    fireEvent.click(screen.getByRole("button", { name: "Collapse menu" }));
    expect(container.querySelector("header").dataset.collapsed).toBe("true");
    expect(localStorage.getItem(RAIL_COLLAPSED_KEY)).toBe("1");
    // Labels stay in the accessible name even when only icons show.
    expect(screen.getByRole("link", { name: "Agent" })).toBeInTheDocument();
    unmount();

    renderHeader(bootstrap);
    expect(screen.getByRole("button", { name: "Expand menu" })).toBeInTheDocument();
  });
});

it("keeps Pulse and Agent one tap away on phones and sends the logo home", () => {
  renderHeader({ workspaces: [{ id: "user", capabilities: ["pulse", "conversations", "gj_review"] }] });
  expect(screen.getByRole("link", { name: "DeepORG console home" })).toHaveAttribute("href", "/user/pulse");
  const nav = within(screen.getByRole("navigation", { name: "User workspace" }));
  expect(nav.getByRole("link", { name: "Pulse" })).toHaveAttribute("href", "/user/pulse");
  expect(nav.getByRole("link", { name: "Agent" })).toHaveAttribute("href", "/user/agent");
});
