import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { accountPage, accountURL, inboxMemberships, inboxRows, preferredAccount, setActiveAccount } from "./accounts";
import { fetchConsoleBootstrap } from "./console";
import { pulseResultLink } from "./pulse";

const workspace = { id: "9007199254740993", name: "Finance", role: "member" };

describe("console account selection", () => {
  beforeEach(() => {
    sessionStorage.clear();
    setActiveAccount("");
    window.history.replaceState(null, "", "/user/inbox");
  });

  afterEach(() => vi.unstubAllGlobals());

  it("ignores v3 account preferences and clears the v4 selection on sign-out", () => {
    sessionStorage.setItem("deeporg.account", workspace.id);
    expect(preferredAccount()).toBe("");
    setActiveAccount("15");
    expect(preferredAccount()).toBe("15");
    setActiveAccount("");
    expect(preferredAccount()).toBe("");
    expect(accountURL("/api/v1/graphql")).toBe("/api/v1/graphql");
  });

  it("invalidates Inbox results on removal and re-enrollment in the same account", () => {
    const before = inboxMemberships([{ ...workspace, membership_id: "1" }]);
    const after = inboxMemberships([{ ...workspace, membership_id: "2" }]);
    expect(before).not.toEqual(after);
  });

  it("uses the account path for work and leaves sign-in and the combined Inbox at their own endpoints", async () => {
    const fetcher = vi.fn()
      .mockResolvedValueOnce(Response.json({ account_directory: true, identity: { authenticated: true } }))
      .mockResolvedValueOnce(Response.json({ user_id: "8", accounts: [{ id: "1", name: "Default account" }, workspace] }))
      .mockResolvedValueOnce(Response.json({ identity: { user_ref: "finance-user" } }));
    vi.stubGlobal("fetch", fetcher);
    window.history.replaceState(null, "", accountPage(workspace.id, "/user/inbox"));
    const boot = await fetchConsoleBootstrap();
    expect(boot.account).toEqual(workspace);
    expect(fetcher.mock.calls.map(([url]) => url)).toEqual([
      "/api/v1/console/bootstrap", "/api/v1/accounts", "/api/v1/accounts/9007199254740993/console/bootstrap",
    ]);
    expect(accountURL("/api/v1/graphql")).toBe("/api/v1/accounts/9007199254740993/graphql");
    expect(accountURL("/api/v1/access/requests")).toBe("/api/v1/accounts/9007199254740993/access/requests");
    expect(accountURL("/api/v1/auth/session")).toBe("/api/v1/auth/session");
    expect(accountURL("/api/v1/inbox/notifications")).toBe("/api/v1/inbox/notifications");
    expect(accountURL("/api/v1/notifications/abc/seen", "1")).toBe("/api/v1/accounts/1/notifications/abc/seen");
  });

  it("preserves the originating account when reloading a Pulse decision result", async () => {
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce(Response.json({ account_directory: true, identity: { authenticated: true } }))
      .mockResolvedValueOnce(Response.json({ accounts: [{ id: "1" }, workspace] }))
      .mockResolvedValueOnce(Response.json({ identity: { user_ref: "finance-user" } })));
    const link = pulseResultLink("approval_1", workspace.id);
    window.history.replaceState(null, "", link);
    expect((await fetchConsoleBootstrap()).account).toEqual(workspace);
    expect(window.location.pathname + window.location.search).toBe(link);
  });

  it("does not switch accounts on refresh when the initial membership is revoked", async () => {
    const initial = { account_directory: true, identity: { authenticated: true } };
    const fallback = { id: "12", name: "Support" };
    const fetcher = vi.fn()
      .mockResolvedValueOnce(Response.json(initial))
      .mockResolvedValueOnce(Response.json({ user_id: "8", accounts: [workspace, fallback] }))
      .mockResolvedValueOnce(Response.json({ identity: { user_ref: "finance-user" } }))
      .mockResolvedValueOnce(Response.json(initial))
      .mockResolvedValueOnce(Response.json({ user_id: "8", accounts: [fallback] }));
    vi.stubGlobal("fetch", fetcher);
    expect((await fetchConsoleBootstrap()).account).toEqual(workspace);
    expect((await fetchConsoleBootstrap()).accountUnavailable).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(5);
  });

  it("keeps a revoked account visible as unavailable until the user picks another", async () => {
    sessionStorage.setItem("deeporg.v4.account", workspace.id);
    const fetcher = vi.fn()
      .mockResolvedValueOnce(Response.json({ account_directory: true, identity: { authenticated: true } }))
      .mockResolvedValueOnce(Response.json({ user_id: "8", accounts: [{ id: "1", name: "Default account" }] }));
    vi.stubGlobal("fetch", fetcher);
    expect((await fetchConsoleBootstrap()).accountUnavailable).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("retains the originating account on Inbox rows after a membership changes", async () => {
    const rows = await inboxRows([workspace, { id: "4", name: "Support" }], async (id) => {
      if (id === "4") throw Object.assign(new Error("unavailable"), { status: 404 });
      return [{ id: "review-1", created_at: "2026-12-25T00:00:00Z" }];
    });
    expect(rows).toEqual([{ id: "review-1", created_at: "2026-12-25T00:00:00Z", workspace_id: workspace.id, workspace_name: workspace.name }]);
  });
});
