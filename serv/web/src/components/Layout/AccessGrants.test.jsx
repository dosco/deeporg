import React from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";

import MyAccess from "./MyAccess";
import AccessGrants from "./AccessGrants";
import { PermissionPanelAction } from "./PermissionPanelAction";
import { BrowserRouter } from "@/app/router";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const url = "/api/v1/accounts/17/access/grants";
const grant = { id: "permission", kind: "temporary", name: "Ticket status", state: "active",
  recipient_id: "9007199254740993", issuer_id: "10", authority: 2, revision: 3,
  starts_at: 100, expires_at: 4102444800, limit: 4, used: 0, can_use: true };
const click = async (name) => fireEvent.click(await screen.findByRole("button", { name }));
const edit = (name, value) => fireEvent.change(screen.getByLabelText(name), { target: { value } });
function mount(page, handler) {
  vi.stubGlobal("fetch", vi.fn(handler));
  render(<QueryClientProvider client={new QueryClient()}><BrowserRouter>{page}</BrowserRouter></QueryClientProvider>);
}

it("opens a fresh, private result with only the grant identity, and clears on tab change", async () => {
  let call;
  mount(<AccessGrants url={url} />, async (path, options) => {
    if (path === url + "/use") {
      call = JSON.parse(options.body);
      return Response.json({ data: { status: "Pending" } });
    }
    return Response.json({ grants: [grant], membership_id: grant.recipient_id });
  });
  fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click("Open report");
  await screen.findByText("Pending");
  expect(call).toEqual({ id: grant.id, authority: 2, action: "open", request_id: expect.any(String) });
  fireEvent(document, new Event("visibilitychange"));
  expect(screen.queryByText("Pending")).not.toBeInTheDocument();
});

it.each(["panel", "grants"])("discards an in-flight %s open across page restoration", async surface => {
  let resolve;
  const delayed = new Promise(done => { resolve = done; });
  const use = vi.fn(() => delayed);
  const page = surface === "panel" ?
    <PermissionPanelAction account="17" review={{panel_action:"open",draft:grant,effects:[],title:"Open report"}}
      onSending={() => {}} onSettled={() => {}} /> : <AccessGrants url={url} />;
  mount(page, async path => path.endsWith("/use") ? use() : Response.json({grants:[grant],membership_id:grant.recipient_id}));
  if (surface === "grants") fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click(surface === "panel" ? "Open private report" : "Open report");
  await waitFor(() => expect(use).toHaveBeenCalledOnce());
  fireEvent(window, new Event("pagehide"));
  fireEvent(window, new Event("pageshow"));
  resolve(Response.json({data:{text:"Stale private result"}}));
  if (surface === "panel") await screen.findByText("One view used.");
  else await waitFor(() => expect(screen.getByRole("button",{name:"Open report"})).toBeEnabled());
  expect(screen.queryByText("Stale private result")).not.toBeInTheDocument();
});

it("reviews an unused permission without revoking it and discards a stale preview", async () => {
  const managed = "/api/v1/accounts/17/account-access/grants";
  const item = { ...grant, can_use: false, can_edit: true, observation: "unused", coverage: "complete", window_days: 30 };
  const calls = [];
  mount(<AccessGrants manage url={managed} />, async (path, options) => {
    if (!options.body) return Response.json({ grants: [item], membership_id: "10" });
    const body = JSON.parse(options.body);
    calls.push(body);
    if (path === managed + "/preview") return Response.json({ grant: { ...item, decision: body.decision }, review: "proof" });
    return Response.json({ error: "Access changed" }, { status: 409 });
  });
  fireEvent.click(screen.getByText("Temporary access and usage"));
  await screen.findByText(/No uses claimed through this permission in 30 days/);
  await click("Review usage");
  edit("Review decision", "prepare");
  edit("Reason", "Follow up");
  await click("Review decision");
  expect(await screen.findByText(/Access stays unchanged/)).toBeInTheDocument();
  expect(calls).toHaveLength(1);
  await click("Save review");
  await screen.findByRole("alert");
  expect(screen.queryByRole("button", { name: "Save review" })).not.toBeInTheDocument();
  expect(calls[1]).toEqual({ action: "review", request_id: calls[0].request_id, id: "permission", revision: 3,
    decision: { choice: "prepare", reason: "Follow up" }, review: "proof" });
});

it("carries the checked record into a scheduled task and caps its deadline at the schedule end", async () => {
  const end = Math.floor(Date.now() / 1000) + 1800;
  let body;
  mount(<MyAccess account={{ id: "17" }} />, async (path, options) => {
    if (path.endsWith("/me")) return Response.json({ sources: [{ name: "ops" }], teams: [], can_pause_work: true,
      temporary_work: [{ id: "check", name: "Daily check", active: true, clock: true, expires_at: new Date(end * 1000).toISOString() }] });
    if (path.endsWith("/explain")) return Response.json({ status: "allowed", reasons: [], fields: ["status"] });
    if (path.endsWith("/preview")) {
      body = JSON.parse(options.body);
      return Response.json({ grant: { ...grant, ...body, kind: "record" }, review: "proof" });
    }
    return Response.json({ grants: [], membership_id: "42" });
  });
  await click("My access");
  await screen.findByLabelText("Table");
  edit("Table", "tickets");
  edit("Record ID", "42");
  await click("Check access");
  await click("Delegate a check on this record");
  await screen.findByLabelText("Run this task");
  edit("Teammate email or membership ID", "55");
  edit("Run this task", "check");
  await click("Preview access");
  await waitFor(() => expect(body).toMatchObject({ action: "delegate", expires_at: end, recipient_id: "", trigger: "check",
    scope: { table: "tickets", source: "ops", record: "42", fields: ["status"] } }));
  expect(await screen.findByText(/Pausing or editing it stops this task/)).toBeInTheDocument();
});

it("offers a report request with the exact reference and reviewer without including private fields", async () => {
  const report = { id: "fixed-report", kind: "report", name: "Ticket status", state: "active", max_hours: 12,
    scope: { source: "ops", table: "tickets", record: "123", fields: ["private_status"] } };
  mount(<AccessGrants manage url="/api/v1/accounts/17/account-access/grants" />, async () =>
    Response.json({ can_issue: true, membership_id: "9007199254740993", grants: [report] }));
  fireEvent.click(screen.getByText("Temporary access and usage"));
  fireEvent.click(await screen.findByText("Let a teammate request this report"));
  const request = screen.getByLabelText("report request");
  expect(request).toHaveTextContent("report fixed-report");
  expect(request).toHaveTextContent("admin 9007199254740993");
  expect(request).not.toHaveTextContent(/private_status|123/);
  expect(fetch).toHaveBeenCalledTimes(1);
});

it("reviews separate shift windows and sends the same batch for confirmation", async () => {
  const managed = "/api/v1/accounts/17/account-access/grants";
  const report = { id: "fixed-report", kind: "report", name: "Ticket status", state: "active" };
  const calls = [];
  mount(<AccessGrants manage url={managed} teams={[{ id: "support", name: "Support", members: { "55": {}, "72": {} } }]} />, async (path, options) => {
    if (!options.body) return Response.json({ grants: [report], membership_id:"10", can_issue:true, workflows:{ team_reports:true } });
    const body = JSON.parse(options.body);
    calls.push(body);
    const grants = body.recipients.map(p => ({ ...p, id:p.membership_id, recipient_id:p.membership_id, name:"Ticket status" }));
    return Response.json({ grants, review: path.endsWith("/preview") ? "proof" : "" });
  });
  fireEvent.click(screen.getByText("Temporary access and usage"));
  await click("Give a team temporary access");
  edit("Published report", "fixed-report");
  edit("Team", "support");
  edit("Reason", "Shift handover");
  const starts=screen.getAllByLabelText("Start");
  const ends=screen.getAllByLabelText("End");
  fireEvent.change(starts[0], { target:{ value:"2030-01-15T08:00" } });
  fireEvent.change(starts[1], { target:{ value:"2030-01-15T11:00" } });
  fireEvent.change(ends[0], { target:{ value:"2030-01-15T12:00" } });
  fireEvent.change(ends[1], { target:{ value:"2030-01-15T16:00" } });
  await click("Preview team access");
  await screen.findByText("Review each recipient");
  expect(calls[0].recipients[0].starts_at).toBeLessThan(calls[0].recipients[1].starts_at);
  expect(calls[0].recipients[0].expires_at).toBeLessThan(calls[0].recipients[1].expires_at);
  await click("Grant team access");
  await screen.findByText("Team access granted.");
  expect(calls[1]).toEqual({ ...calls[0], review:"proof" });
});

it("uses a section preview reference to ask for one view without attaching document content", async () => {
  const section = { ...grant, kind:"section_preview_v1", name:"Report section preview" };
  const requests = [];
  mount(<AccessGrants url={url} />, async (path, options) => {
    if (!options.body) return Response.json({ grants:[section], membership_id:grant.recipient_id });
    const body = JSON.parse(options.body);
    requests.push({ path, body });
    if (path.endsWith("/preview")) return Response.json({ title:"Private section", draft:body.draft, review:"proof" });
    return Response.json({ id:"pending" });
  });
  fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click("Request section access");
  edit("Why you need the section", "Shift handover");
  await click("Preview request");
  await click("Request approval");
  await screen.findByText(/Sent to Inbox/);
  expect(requests[0].body.draft).toEqual({
    kind:"section", grant:grant.id, nonce:expect.any(String), purpose:"Shift handover", limit:1, expires_at:expect.any(String),
  });
  expect(requests[1].body).toEqual({ ...requests[0].body, review:"proof" });
});

it("shows the shift cutoff and never silently shortens a section request", async () => {
  const end = Math.floor(Date.now() / 1000) + 10 * 60;
  const section = { ...grant, kind:"section_preview_v1", expires_at:end };
  const previews = [];
  mount(<AccessGrants url={url} />, async (_path, options) => {
    if (!options.body) return Response.json({ grants:[section], membership_id:grant.recipient_id });
    const { draft } = JSON.parse(options.body);
    previews.push(draft);
    return Response.json({ title:"Private section", draft, review:"proof" });
  });
  fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click("Request section access");
  const cutoff = screen.getByRole("checkbox", { name:/Until the preview ends/ });
  expect(cutoff).toBeChecked();
  fireEvent.click(cutoff);
  edit("Minutes to open once", "30");
  edit("Why you need the section", "Shift handover");
  expect(screen.getByText("Preview request")).toBeDisabled();
  expect(previews).toHaveLength(0);
  fireEvent.click(cutoff);
  await click("Preview request");
  await screen.findByText("Private section");
  expect(previews).toHaveLength(1);
  expect(previews[0].expires_at).toBe(new Date(end * 1000).toISOString());
});

it("reviews and saves a personal policy without carrying over the previous record, teammate or schedule", async () => {
  const calls = [];
  mount(<AccessGrants url={url} sources={[{ name: "app" }]} clocks={[{ id: "check", name: "Daily check", expires_at: "2031-01-01" }]} />, async (path, options) => {
    if (!options.body) return Response.json({ grants: [], membership_id: "10" });
    const body = JSON.parse(options.body);
    calls.push(body);
    return Response.json({ grant: { ...grant, ...body, kind: "record_policy" }, review: "proof" });
  });
  fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click("Delegate a task");
  edit("Task name", "US collections");
  edit("Table name", "invoices");
  edit("Teammate email or membership ID", "56");
  edit("Record key", "123");
  edit("Run this task", "check");
  edit("What can this task do?", "policy");
  expect(screen.queryByLabelText("Record key")).toBeNull();
  expect(screen.getByLabelText("Approval for each change")).toHaveValue("ask");
  edit("Filter field", "region");
  edit("Equals", "US");
  edit("Field to change", "priority");
  edit("Current value", "normal");
  edit("Proposed value", "high");
  edit("Daily limit (UTC)", "3");
  edit("Maximum uses", "20");
  edit("Approval for each change", "auto");
  await click("Review policy");
  expect(await screen.findByRole("button", { name: "Save policy" })).toBeVisible();
  expect(screen.getByText(/Automatic when installation rules allow/)).toBeVisible();
  fireEvent.click(await screen.findByText("Record changes, approval and limits"));
  expect(screen.getByText(/Allow automatic changes/)).toBeVisible();
  expect(screen.getByText(/3 per UTC day and 20 in total/)).toBeVisible();
  expect(calls[0]).toMatchObject({ action: "delegate", recipient_id: "", limit: 20,
    scope: { source: "app", table: "invoices", record: "", fields: ["priority"], from: "normal", to: "high" },
    action_policy: { field: "region", equals: "US", daily: 3, automatic: true } });
  expect(calls[0].trigger).toBeUndefined();
  await click("Save policy");
  await waitFor(() => expect(calls[1]).toEqual({ ...calls[0], review: "proof" }));
  await click("Create action policy");
  expect(screen.getByLabelText("Policy name")).toHaveValue("");
  expect(screen.getByLabelText("What can this task do?")).toHaveValue("policy");
});

it("keeps an ordered policy in review mode and invalidates the old proof on edit", async () => {
  const calls = [];
  mount(<AccessGrants url={url} sources={[{ name: "app" }]} />, async (path, options) => {
    if (!options.body) return Response.json({ grants: [], membership_id: "10" });
    const body = JSON.parse(options.body);
    calls.push(body);
    return Response.json({ grant: { ...grant, ...body, kind: "record_policy" }, review: "proof-" + calls.length });
  });
  fireEvent.click(screen.getByText("Delegated tasks and temporary access"));
  await click("Create action policy");
  edit("Policy name", "West support escalation");
  edit("Table name", "tickets");
  edit("Filter field", "region");
  edit("Equals", "west");
  edit("Field to change", "priority");
  edit("Current value", "normal");
  edit("Proposed value", "high");
  edit("Approval for each change", "auto");
  await click("Add condition");
  edit("Filter field 2", "queue");
  edit("Equals 2", "support");
  await click("Add step");
  expect(screen.queryByLabelText("Approval for each change")).toBeNull();
  fireEvent.click(screen.getByLabelText("Remove step 2"));
  expect(screen.getByLabelText("Approval for each change")).toHaveValue("ask");
  await click("Add step");
  edit("Field to change 2", "status");
  edit("Current value 2", "open");
  edit("Proposed value 2", "escalated");
  await click("Review policy");
  expect(await screen.findByText("Record changes, approval and limits")).toBeVisible();
  expect(screen.getByText("Changes in order")).not.toBeVisible();
  fireEvent.click(await screen.findByText("Record changes, approval and limits"));
  expect(screen.getByText("Changes in order")).toBeVisible();
  expect(calls[0].action_policy).toMatchObject({ automatic: false, and: [{ field: "queue", equals: "support" }],
    then: [{ field: "status", from: "open", to: "escalated" }] });
  await click("Edit policy");
  expect(screen.queryByText("Save policy")).toBeNull();
  expect(screen.getByLabelText("Proposed value 2")).toHaveValue("escalated");
  fireEvent.click(screen.getByLabelText("Remove condition 2"));
  await click("Review policy");
  await click("Save policy");
  await waitFor(() => expect(calls[2]).toEqual({ ...calls[1], review: "proof-2" }));
  expect(calls[2].action_policy.and).toBeUndefined();
});
