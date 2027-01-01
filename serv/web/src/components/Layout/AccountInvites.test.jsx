import React from "react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

import AccountInvites from "./AccountInvites";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("issues a labeled invite and revokes it in the selected account", async () => {
  const url = "/api/v1/accounts/17/account-invites";
  const invite = { id: "finance-link", email: "casey@example.test", expires_at: 1800000000 };
  const link = "https://deeporg.example.test/invite/account#token=secret";
  let pending = [];
  const response = (value) => new Response(JSON.stringify(value));
  const fetchMock = vi.fn((path, { method, body } = {}) => {
    if (path === url + "/preview") return response({ ...JSON.parse(body), review: "review", version: "revision" });
    if (method === "POST") {
      pending = [invite];
      return response({ ...invite, link });
    }
    if (method === "DELETE") {
      pending = [];
      return new Response(null, { status: 204 });
    }
    return response({ invites: pending });
  });
  vi.stubGlobal("fetch", fetchMock);
  const client = new QueryClient();
  render(<QueryClientProvider client={client}>
    <AccountInvites account="17" labels={[{ id: "reader", name: "Finance reader" }]}
      teams={[{ id: "finance", name: "Finance team" }, { id: "retired", name: "Old team", archived: true }]} />
  </QueryClientProvider>);

  fireEvent.click(screen.getByText("Invite to account"));
  expect(await screen.findByLabelText("Teammate email")).toBeInTheDocument();
  expect(screen.queryByRole("option", { name: "Old team" })).not.toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Teammate email"), { target: { value: invite.email } });
  fireEvent.change(screen.getByLabelText("Access profile"), { target: { value: "reader" } });
  fireEvent.change(screen.getByLabelText("Team"), { target: { value: "finance" } });
  fireEvent.click(screen.getByRole("button", { name: "Review invitation" }));
  const issue = await screen.findByRole("button", { name: "Create invite link" });
  expect(pending).toEqual([]);
  fireEvent.click(issue);
  expect(await screen.findByLabelText("Account invite link")).toHaveTextContent(link);
  const [postURL, post] = fetchMock.mock.calls.find(([path]) => path === url + "/confirm");
  expect(postURL).toBe(url + "/confirm");
  expect(JSON.parse(post.body)).toMatchObject({ email: invite.email, role: "member", label_id: "reader", team_id: "finance" });

  fireEvent.click(await screen.findByRole("button", { name: "Revoke invitation" }));
  fireEvent.change(screen.getByLabelText("Revocation comment"), { target: { value: "Wrong recipient" } });
  fireEvent.click(screen.getByRole("button", { name: "Revoke link" }));
  await waitFor(() => expect(screen.queryByLabelText("Account invite link")).not.toBeInTheDocument());
  const [deleteURL, request] = fetchMock.mock.calls.find(([, options]) => options.method === "DELETE");
  expect(deleteURL).toBe(url + "?id=" + invite.id);
  expect(JSON.parse(request.body)).toEqual({ comment: "Wrong recipient" });
});
