import React from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { setActiveAccount } from "@/services/accounts";
import { ConsoleProvider } from "@/components/Layout/console-context";
import AgentChat from "./AgentChat";
import { ShareThread } from "./SharedThread";

afterEach(() => {
  cleanup();
  setActiveAccount("");
  vi.unstubAllGlobals();
});

function show(child) {
  setActiveAccount("7");
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ConsoleProvider value={{ bootstrap: { account: { id: "7" }, identity: { user_ref: "member" } } }}>
        <MemoryRouter initialEntries={["/user/agent?shared=th_1&grant=key"]}>{child}</MemoryRouter>
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

it("uses only the shared endpoint and clears preceding pages after revocation", async () => {
  const user = userEvent.setup();
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url) => {
    calls.push(url);
    if (calls.length === 1) return Response.json({
      version: "9", through: 4,
      messages: [{ seq: 1, role: "user", content: "Shared question" }, { seq: 2, role: "assistant", content: "Answer one", response: { data: "secret" } }],
    });
    return Response.json({ error: "unavailable" }, { status: 404 });
  }));
  show(<AgentChat />);
  expect(await screen.findByText("Answer one")).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByText("secret")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Show more replies" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
  expect(screen.queryByText("Answer one")).toBeNull();
  const base = "/api/v1/accounts/7/agent/shares?thread=th_1&grant=key";
  expect(calls).toEqual([base, base + "&after=2&version=9"]);
});

it("refreshes links for an open share panel and keeps the retired share in history", async () => {
  const user = userEvent.setup();
  const old = { member: "2", label: "m@example.org", through: 2, grant: "retired" };
  const history = [{ ...old, action: "share", at: "2026-12-28T18:00:00Z" }];
  let recipients = [old];
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ version: "1", recipients, history })));
  show(<ShareThread thread="th_1" messages={[{ threadID: "th_1", role: "assistant", seq: 2 }]} />);
  await user.click(screen.getByRole("button", { name: "Share chat" }));
  const copy = { name: "Copy link for m@example.org" };
  expect(await screen.findByRole("button", copy)).toBeVisible();

  recipients = [{ ...old, needs_review: true }];
  window.dispatchEvent(new Event("online"));
  expect(await screen.findByText(/Access settings changed/)).toBeVisible();
  expect(screen.queryByRole("button", copy)).toBeNull();
  expect(screen.getByRole("button", { name: "Remove access" })).toBeEnabled();

  recipients = [];
  window.dispatchEvent(new Event("online"));
  await waitFor(() => expect(screen.queryByText("People with a link")).toBeNull());
  expect(screen.queryByRole("button", copy)).toBeNull();
  await user.click(screen.getByText("Sharing history"));
  expect(screen.getByText(/Shared with m@example.org/)).toBeVisible();

  recipients = [{ ...old, member: "3", grant: "fresh" }];
  window.dispatchEvent(new Event("online"));
  const active = await screen.findByRole("button", copy);
  expect(screen.getAllByRole("button", copy)).toHaveLength(1);
  await user.click(active);
  expect(new URL(await navigator.clipboard.readText()).searchParams.get("grant")).toBe("fresh");
  expect(screen.getByText(/Shared with m@example.org/)).toBeVisible();
});

it("reviews the pinned reply before inviting a teammate and permits revocation", async () => {
  const user = userEvent.setup();
  const changes = [];
  let recipients = [];
  vi.stubGlobal("fetch", vi.fn(async (url, init) => {
    expect(url).toBe("/api/v1/accounts/7/agent/shares?thread=th_1");
    if (!init.body) return Response.json({ version: recipients.length ? "1" : "new", recipients });
    const body = JSON.parse(init.body);
    changes.push(body);
    if (body.action === "analyze") return Response.json({ through: body.through, readable_through: body.through, member: "2", steps: [] });
    if (body.action === "preview") return Response.json({ preview: "proof", messages: [{ seq: 2, role: "assistant", content: "Exact text" }] });
    recipients = body.action === "share" ? [{ member: "2", label: "m@example.org", through: 2, grant: "key" }] : [];
    return Response.json({});
  }));
  show(<ShareThread thread="th_1" messages={[2, 4].map((seq) => ({ threadID: "th_1", role: "assistant", seq, content: "Reply" }))} />);
  await user.click(screen.getByRole("button", { name: "Share chat" }));
  await user.type(await screen.findByRole("textbox"), "m@example.org");
  await user.selectOptions(screen.getByRole("combobox"), "2");
  await user.click(screen.getByRole("button", { name: "Check access" }));
  await user.click(await screen.findByRole("button", { name: "Preview as recipient" }));
  expect(await screen.findByText("Exact text")).toBeVisible();
  expect(changes[0]).toEqual({ version: "new", action: "analyze", recipient: "m@example.org", through: 2 });
  expect(changes[1]).toMatchObject({ version: "new", action: "preview", recipient: "m@example.org", member: "2", through: 2 });
  await user.click(screen.getByRole("button", { name: "Confirm share" }));
  expect(await screen.findByText(/through reply 1/)).toBeVisible();
  expect(changes[2]).toMatchObject({ preview: "proof", through: 2, action: "share" });
  await user.click(screen.getByRole("button", { name: "Share latest replies" }));
  expect(await screen.findByText("m@example.org can read all 2 replies")).toBeVisible();
  expect(changes[3]).toMatchObject({ action: "analyze", recipient: "2", through: 4 });
  await user.click(screen.getByRole("button", { name: "Back" }));
  await user.click(screen.getByRole("button", { name: "Remove access" }));
  await waitFor(() => expect(screen.queryByText(/through reply 1/)).toBeNull());
  expect(changes[4]).toMatchObject({ action: "revoke", version: "1", grant: "key" });
});

async function partialAccess({ readable = 2, stop, modelError } = {}) {
  const user = userEvent.setup();
  const requests = [];
  vi.stubGlobal("fetch", vi.fn(async (_url, init) => {
    if (!init.body) return Response.json({ version: "3", recipients: [] });
    const request = JSON.parse(init.body);
    requests.push(request);
    switch (request.action) {
      case "analyze": return Response.json({
        member: "42", analysis: "access-review", through: 6, readable_through: readable, can_release: !stop, stop,
        steps: [2, 4, 6].map((through) => ({
          through, issue: through === readable + 2 ? { kind: "column", source: "app", table: "commissions", column: "amount" } : null,
        })),
      });
      case "draft": return modelError
        ? Response.json({ error: "Write your own summary." }, { status: 422 })
        : Response.json({ summary: request.instruction ? "Revised draft" : "Draft text" });
      case "preview": return Response.json({
        preview: "approval", messages: request.mode === "summary" ? [] : [{ seq: 4, role: "assistant", content: "Sensitive answer" }],
        summary: request.summary, mode: request.mode, through: request.through,
      });
      case "share": return Response.json({});
      default: throw Error("Unexpected share request");
    }
  }));
  show(<ShareThread thread="th_1" messages={[2, 4, 6].map((seq) => ({ threadID: "th_1", role: "assistant", seq, content: "Reply" }))} />);
  await user.click(screen.getByRole("button", { name: "Share chat" }));
  await user.type(await screen.findByRole("textbox"), "sarah@example.org");
  await user.click(screen.getByRole("button", { name: "Check access" }));
  await screen.findByText(/What should they see/);
  return { user, requests };
}

it("explains the boundary, supports revisions and binds explicit consent to the exact summary", async () => {
  const { user, requests } = await partialAccess();
  expect(screen.getByText(/read through reply 1 of 3/)).toBeVisible();
  expect(screen.getByText(/app.commissions.amount/, { selector: "p.leading-relaxed" })).toBeVisible();
  expect(screen.getByRole("radio", { name: /Share through reply 1/ })).toBeChecked();
  await user.click(screen.getByText("Check each reply"));
  expect(screen.getByText(/Reply 3 · Uses earlier context/)).toBeVisible();
  await user.click(screen.getByRole("radio", { name: /Add a summary/ }));
  await user.click(screen.getByRole("button", { name: /Draft with AI/ }));
  expect(await screen.findByDisplayValue("Draft text")).toBeVisible();
  expect(screen.getByText(/AI checked this draft/)).toBeVisible();
  expect(screen.getByText(/still miss a disclosure/)).toBeVisible();
  await user.type(screen.getByLabelText("Editing instructions"), "Shorter");
  await user.click(screen.getByRole("button", { name: /Revise with AI/ }));
  await user.type(await screen.findByDisplayValue("Revised draft"), " edited");
  expect(screen.queryByText(/AI checked this draft/)).toBeNull();
  expect(screen.getByText(/AI hasn’t checked this wording/)).toBeVisible();
  expect(requests[2]).toMatchObject({ instruction: "Shorter", summary: "Draft text", member: "42", analysis: "access-review" });
  await user.click(screen.getByRole("button", { name: "Preview as recipient" }));
  expect(await screen.findByText("Revised draft edited")).toBeVisible();
  expect(screen.getByText(/AI hasn’t checked this wording/)).toBeVisible();
  expect(screen.queryByText("Sensitive answer")).toBeNull();
  const share = screen.getByRole("button", { name: "Share with summary" });
  expect(share).toBeDisabled();
  await user.click(screen.getByRole("checkbox"));
  await user.click(share);
  expect(requests.at(-1)).toMatchObject({ action: "share", member: "42", mode: "summary", through: 6, approved: true, preview: "approval", summary: "Revised draft edited" });
});

it("requires fresh approval for full text and allows a manual summary if drafting fails", async () => {
  const { user } = await partialAccess({ readable: 0, modelError: true });
  expect(screen.queryByRole("button", { name: "Preview as recipient" })).toBeNull();
  await user.click(screen.getByRole("radio", { name: /Share a summary only/ }));
  await user.click(screen.getByRole("button", { name: /Draft with AI/ }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Write your own");
  await user.type(screen.getByRole("textbox", { name: /Summary for/ }), "Next steps");
  expect(screen.getByText(/AI hasn’t checked this wording/)).toBeVisible();
  expect(screen.getByRole("button", { name: "Preview as recipient" })).toBeEnabled();
  await user.click(screen.getByRole("radio", { name: /Explicitly share/ }));
  await user.click(screen.getByRole("button", { name: "Preview as recipient" }));
  expect(await screen.findByText("Sensitive answer")).toBeVisible();
  expect(screen.getByRole("button", { name: "Share full text" })).toBeDisabled();
  await user.click(screen.getByRole("checkbox"));
  await user.click(screen.getByRole("button", { name: "Back" }));
  await user.click(screen.getByRole("button", { name: "Preview as recipient" }));
  expect(await screen.findByRole("checkbox")).not.toBeChecked();
});

it("does not offer a release for protected data", async () => {
  await partialAccess({ stop: "protected" });
  expect(screen.getAllByRole("radio")).toHaveLength(1);
  expect(screen.getByText(/Your organization requires normal access/)).toBeVisible();
});

it("renders only the approved plain text of a summary-only invitation", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ through: 0, messages: [], summary: "Review <b>changes</b>" })));
  show(<AgentChat />);
  expect(await screen.findByText("Review <b>changes</b>")).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "Show more replies" })).toBeNull();
});
