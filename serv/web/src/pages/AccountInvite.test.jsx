import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import AccountInvite from "./AccountInvite";

const response = (value, status = 200) => new Response(JSON.stringify(value), { status });
const token = "finance-invite-token";

function show(onDone) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><AccountInvite hash={"#token=" + token} onDone={onDone} /></QueryClientProvider>);
}

afterEach(() => {
  cleanup();
  sessionStorage.clear();
  vi.unstubAllGlobals();
});

it("lets a new password user join the invited account", async () => {
  const fetchMock = vi.fn((url, options) => {
    if (url === "/api/v1/console/bootstrap") return response({ identity: { sign_in: { methods: ["password"] } } });
    const body = JSON.parse(options.body);
    if (body.action === "preview") {
      return response({ account_name: "Finance", email: "casey@example.test", role: "member", can_create_login: true });
    }
    return response({ account_id: "17" });
  });
  vi.stubGlobal("fetch", fetchMock);
  const onDone = vi.fn();
  show(onDone);

  expect(await screen.findByRole("heading", { name: "Join Finance" })).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText(/Choose a password/), { target: { value: "a long test password" } });
  fireEvent.click(screen.getByRole("button", { name: "Create login and join" }));
  await waitFor(() => expect(onDone).toHaveBeenCalledWith("17"));
  const [url, options] = fetchMock.mock.calls.at(-1);
  expect(url).toBe("/api/v1/account-invite");
  expect(JSON.parse(options.body)).toEqual({ action: "accept", token, password: "a long test password" });
});

it("stops a member from joining when an opened invitation is revoked", async () => {
  vi.stubGlobal("fetch", vi.fn((url, options) => {
    if (url === "/api/v1/console/bootstrap") return response({ identity: { session: true } });
    if (JSON.parse(options.body).action === "preview") {
      return response({ account_name: "Ops", email: "casey@example.test", role: "member", can_accept: true });
    }
    return response({ error: "This link is not valid any more." }, 404);
  }));
  const onDone = vi.fn();
  show(onDone);
  fireEvent.click(await screen.findByRole("button", { name: "Accept invitation" }));

  expect(await screen.findByRole("alert")).toHaveTextContent("This link is not valid any more.");
  expect(screen.queryByRole("button", { name: "Accept invitation" })).not.toBeInTheDocument();
  expect(onDone).not.toHaveBeenCalled();
  expect(sessionStorage.getItem("deeporg.accountInvite")).toBeNull();
});

it("lets a teammate clear an expired session without losing the invitation", async () => {
  let expired = true;
  vi.stubGlobal("fetch", vi.fn((url) => {
    if (url === "/api/v1/auth/session") {
      expired = false;
      return new Response(null, { status: 204 });
    }
    if (expired) return new Response("401 unauthorized", { status: 401 });
    if (url === "/api/v1/console/bootstrap") return response({ identity: { sign_in: { methods: ["password"] } } });
    return response({ account_name: "Finance", email: "casey@example.test", role: "member", can_create_login: true });
  }));
  show(vi.fn());
  fireEvent.click(await screen.findByRole("button", { name: "Sign out and continue" }));
  expect(await screen.findByLabelText(/Choose a password/)).toBeInTheDocument();
});
