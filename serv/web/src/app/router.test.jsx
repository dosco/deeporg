import React from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";
import AccountLink from "@/components/Layout/AccountLink";
import { setActiveAccount } from "@/services/accounts";
import { navigate } from "./history";
import { BrowserRouter, Link, useLocation, useSearchParams } from "./router";

afterEach(() => {
  cleanup();
  setActiveAccount("");
  window.history.replaceState(null, "", "/");
});

function Page() {
  const { pathname, search, hash } = useLocation();
  const [, setParams] = useSearchParams();
  return <>
    <output>{pathname}{search}{hash}</output>
    <Link to="/user/agent?thread=a%2Bb">Open thread</Link>
    <button onClick={() => setParams(params => {
      params.set("task_id", "123");
      return params;
    }, { replace: true })}>Inspect</button>
  </>;
}

it("tracks Back and Forward without adding entries for query replacements", async () => {
  window.history.replaceState(null, "", "/invite/account#token=AbC");
  render(<BrowserRouter><Page /></BrowserRouter>);
  expect(screen.getByText("/invite/account#token=AbC")).toBeInTheDocument();
  fireEvent.click(screen.getByText("Open thread"));
  fireEvent.click(screen.getByText("Inspect"));
  const thread = "/user/agent?thread=a%2Bb&task_id=123";
  expect(screen.getByText(thread)).toBeInTheDocument();
  window.history.back();
  await screen.findByText("/invite/account#token=AbC");
  window.history.forward();
  await screen.findByText(thread);
});

it("keeps consumed account IDs out of subsequent URL edits", () => {
  window.history.replaceState(null, "", "/user/agent?account=9007199254740993&thread=Hi");
  render(<BrowserRouter><Page /></BrowserRouter>);
  act(() => setActiveAccount("9007199254740993"));
  expect(screen.getByText("/user/agent?thread=Hi")).toBeInTheDocument();
  fireEvent.click(screen.getByText("Inspect"));
  expect(window.location.search).toBe("?thread=Hi&task_id=123");
});

it("ignores invalid and external programmatic destinations", () => {
  for (const to of ["http://[", "//example.org/user/agent", "mailto:someone@example.org"]) {
    navigate(to);
    expect(window.location.pathname).toBe("/");
  }
});

it("leaves account changes, external destinations and modified clicks to the browser", () => {
  render(<BrowserRouter>
    <AccountLink account="9007199254740993" to="/user/inbox">Account</AccountLink>
    <Link to="https://example.org/">External</Link>
    <Link to="/user/inbox" target="_blank">New tab</Link>
    <Link to="/admin/runtime">Internal</Link>
    <Link to="/admin/setup" onClick={event => event.preventDefault()}>Cancelled</Link>
  </BrowserRouter>);
  expect(screen.getByText("Account")).toHaveAttribute("href", "/user/inbox?account=9007199254740993");
  function intercepted(label, options) {
    let handled;
    document.addEventListener("click", event => {
      handled = event.defaultPrevented;
      event.preventDefault(); // Avoid real document navigation in jsdom.
    }, { once: true });
    fireEvent.click(screen.getByText(label), options);
    return handled;
  }
  expect(intercepted("Account")).toBe(false);
  expect(intercepted("External")).toBe(false);
  expect(intercepted("New tab")).toBe(false);
  expect(intercepted("Internal", { metaKey: true })).toBe(false);
  expect(intercepted("Internal", { ctrlKey: true })).toBe(false);
  expect(intercepted("Cancelled")).toBe(true);
  expect(window.location.pathname).toBe("/");
  expect(intercepted("Internal")).toBe(true);
  expect(window.location.pathname).toBe("/admin/runtime");
});
