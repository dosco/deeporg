import React from "react";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { ConsoleProvider } from "@/components/Layout/console-context";
import Bots from "./Bots";

const team = {
  id: "agent_profile:fin", name: "Finance", author_ref: "bob", tier: "approved", revision: 3,
  description: "Review financial reports", content: "Use invoices", bot_scope: "team",
  knowledge: "Sales exclude tax.", skill_ids: ["skill:sales"], starters: ["Show sales"],
  checks: [{ question: "What were our sales?", expected: "Exclude tax." }],
};
const update = {
  ...team, id: "agent_profile:draft", name: "Finance v2", target_ref: team.id, catalog_revision: "3",
  tier: "observed", revision: 2, status: "recommended", author_ref: "alice",
};
let client;
afterEach(() => {
  cleanup();
  client.clear();
  vi.unstubAllGlobals();
});

function directory({ bots = [team], route = "/user/bots", review = false, shared = false, changes = {} } = {}) {
  const user = userEvent.setup();
  const requests = [];
  const bootstrap = { account_directory: true, identity: { user_ref: "alice" }, account: { id: "17" } };
  vi.stubGlobal("fetch", vi.fn(async (url, options = {}) => {
    const payload = options.body ? JSON.parse(options.body) : {};
    if (url.endsWith("/console/bootstrap")) return Response.json(bootstrap);
    if (url.endsWith("/graphql")) {
      if (payload.query.includes("mutation")) {
        requests.push(payload.variables.input);
        return Response.json({ data: { gj_artifacts: { ...payload.variables.input, id: "new" } } });
      }
      return Response.json({ data: { gj_artifacts: payload.variables.kind === "skill"
        ? [{ id: "skill:sales", name: "Sales totals", tier: "approved" }] : bots } });
    }
    if (options.body) requests.push(payload);
    if (url.endsWith("/access")) {
      const lead = url.endsWith("/default/access");
      return Response.json({ items: [
        { kind: "mcp", scope: "account", credential_scope: "account", audience: "labels", name: "Docs", target: "selected", ...(lead ? { reason: "custom_only" } : { tool_count: 2, write_count: 1 }) },
        { kind: "skill", scope: "installation", name: "Handbook", target: "all" },
        ...(lead ? [] : [{ reason: "missing_pin" }]),
      ] });
    }
    if (url.includes("?view=activity")) return Response.json({ events: [
      { action: "call", bot: team.id, actor: "24", account: "17", tool: "read_page", outcome: "healthy", id: "ext_1", at: "2026-12-29T12:00:00Z" },
      { action: "suspend", actor: "11", account: "17", outcome: "saved", id: "ext_2", at: "2026-12-29T12:10:00Z" },
    ] });
    if (url.includes("?view=connections")) return Response.json({ connections: [{ owner: "unique", member: "24", account: "17", stamp: "s1" }] });
    if (url.endsWith("/extensions")) return Response.json({
      writes_enabled: true,
      kinds: ["skill", "mcp", "knowledge", "instruction", "builtin", "bot"].map((name) => ({ name, label: name })),
      catalog: [
        { kind: "mcp", name: "Linear", auth: "oauth", url: "https://mcp.linear.app/mcp", target: "selected", description: "Work with issues." },
        { kind: "skill", name: "Briefing", description: "Before a meeting", content: "Check dates.", target: "custom" },
        { kind: "builtin", name: "remember", description: "Remember facts", target: "all" },
      ],
      label_options: review ? { access_revision: "42", labels: [{ id: "ops", name: "Operations" }] } : undefined,
      editable: review ? ["personal", "account"] : ["personal"],
      extensions: [
        { ...(shared && { credential_scope: "account", connected: true, connection_locked: true }), id: "ext_1", kind: "mcp", target: "selected", scope: "account", name: "Docs", auth: "oauth", url: "https://docs.example/mcp", version: "1", ...changes },
        { id: "ext_2", kind: "skill", target: "default", scope: "personal", name: "Refunds", content: "Check receipts.", version: "2" },
      ],
      reviews: review ? [{ id: "ext_3", kind: "mcp", name: "Orders", target: "custom", url: "https://orders.example/mcp", auth: "oauth", version: "3" }] : [],
    });
    if (url.endsWith("/publication")) return Response.json({
      can_publish: review, recommendations: review ? [update] : [],
      published: [{ ...team, audiences: [{ account_id: "17", label_id: "fin" }] }],
      targets: [{ id: "17", name: "Retail", access_revision: "11", labels: [{ id: "fin", name: "Finance team" }] }],
    });
    if (url.endsWith("/memory?choices=1")) return Response.json({ choices: [{ selection: "time-v2", content: "Use Pacific time." }] });
    if (url.endsWith("/memory")) return Response.json({
      enabled: true, can_suggest: true, memories: [{ id: "n1", content: "Use euros." }, { id: "n2", content: "Other note." }],
    });
    if (url.endsWith("/test")) return Response.json({ answer: "Sales are up." });
    throw Error("Unexpected URL " + url);
  }));
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap }}>
        <MemoryRouter initialEntries={[route]}><Bots /></MemoryRouter>
      </ConsoleProvider>
    </QueryClientProvider>,
  );
  return { user, requests };
}

it("opens the same builder from the chat shortcut, pins skills and saves a private bot", async () => {
  const { user, requests } = directory({ route: "/user/bots?new=1", bots: [] });
  const form = within(await screen.findByRole("dialog"));
  await user.type(form.getByLabelText("Name"), "Revenue");
  await user.type(form.getByLabelText("Standing instructions"), "Use invoices");
  await user.click(await form.findByLabelText(/Sales totals/));
  await user.click(await form.findByLabelText(/Docs · MCP/));
  expect(form.queryByText(/Refunds/)).toBeNull();
  await user.click(form.getByText("Add a starter"));
  await user.type(form.getByLabelText("Starter 1"), "Show sales");
  await user.click(form.getByText("Save bot"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(requests).toEqual([expect.objectContaining({
    kind: "agent_profile", name: "Revenue", content: "Use invoices", skill_ids: ["skill:sales"], extension_ids: ["ext_1"], starters: ["Show sales"],
  })]);
  expect(requests[0]).not.toHaveProperty("tier");
});

it("keeps drafts out of the chat picker and copies only the chosen correction to a suggestion", async () => {
  const { user, requests } = directory({ bots: [team, update] });
  await screen.findByRole("heading", { name: team.name });
  expect(screen.queryByLabelText("Default bot")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Team" }));
  expect(screen.queryByText(update.name)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Details" }));
  await user.click((await screen.findAllByText("Suggest as bot knowledge"))[0]);
  expect(screen.getByLabelText("Knowledge")).toHaveValue("Sales exclude tax.\nUse euros.");
  await user.click(screen.getByText("Save draft"));
  await waitFor(() => expect(requests).toHaveLength(1));
  expect(requests[0]).toMatchObject({ target_ref: team.id, catalog_revision: "3", knowledge: "Sales exclude tax.\nUse euros." });
  expect(JSON.stringify(requests)).not.toContain("Other note.");
});

it("tests both revisions separately and publishes only the reviewed draft to the existing label", async () => {
  const { user, requests } = directory({ review: true });
  await user.click(await screen.findByRole("button", { name: "Review (1)" }));
  await user.click(screen.getByRole("button", { name: "Review" }));
  const panel = within(await screen.findByRole("dialog"));
  expect(panel.getByLabelText("Finance team")).toBeChecked();
  expect(panel.getByLabelText("Everyone in Retail")).not.toBeChecked();
  await user.click(panel.getByText("Run published"));
  await user.click(panel.getByText("Run draft"));
  await waitFor(() => expect(panel.getAllByText("Sales are up.")).toHaveLength(2));
  await user.click(panel.getByText("Approve and publish"));
  await waitFor(() => expect(requests).toEqual([
    { revision: 3, question: team.checks[0].question },
    { revision: 2, question: team.checks[0].question },
    { action: "publish", id: update.id, revision: 2, audiences: [{ account_id: "17", label_id: "fin", access_revision: "11" }] },
  ]));
});

it("lets a member recommend a private skill without changing the account connector", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  const dialog = within(await screen.findByRole("dialog"));
  expect(await dialog.findByText("Only you")).toBeInTheDocument();
  await user.click(dialog.getByText("Manage"));
  await user.click(await dialog.findByText("Recommend for account"));
  await waitFor(() => expect(requests).toEqual([{ action: "recommend", id: "ext_2", version: "2" }]));
  expect(dialog.getAllByText("Remove")).toHaveLength(1);
  expect(dialog.queryByText("Approve for account")).toBeNull();
});

it("shows the exact connector and target before approving a recommendation", async () => {
  const { user, requests } = directory({ review: true });
  await user.click(await screen.findByRole("button", { name: /Capabilities.*1 to review/ }));
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(await dialog.findByText("Review (1)"));
  expect(await dialog.findByText(/orders.example/)).toBeInTheDocument();
  await user.click(dialog.getByText("Approve for account"));
  await waitFor(() => expect(requests).toEqual([{ action: "publish", id: "ext_3", version: "3" }]));
});

it("keeps connector setup separate from private sign-in and warns before changing its target", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", review: true });
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(await dialog.findByText("Add"));
  await user.selectOptions(await dialog.findByLabelText(/^Type/), "mcp");
  await user.selectOptions(dialog.getByLabelText(/^Scope/), "account");
  await user.type(dialog.getByLabelText("Capability name"), "Tracker");
  await user.type(dialog.getByLabelText("MCP server URL"), "https://tracker.example/mcp");
  await user.selectOptions(dialog.getByLabelText(/^Sign-in method/), "bearer");
  expect(dialog.queryByLabelText("Bearer token")).toBeNull();
  await user.click(dialog.getByText("Add connector"));
  await waitFor(() => expect(requests).toEqual([{
    action: "create", kind: "mcp", scope: "account", name: "Tracker", url: "https://tracker.example/mcp", auth: "bearer", target: "selected",
  }]));
  await dialog.findByText("Saved.");
  await user.click(dialog.getByText("Set up connection"));
  await user.selectOptions(dialog.getByLabelText("Target for Docs"), "default");
  expect(dialog.getByText(/disconnects all members/)).toBeInTheDocument();
  await user.click(dialog.getByText("Save target"));
  await waitFor(() => expect(requests[1]).toEqual({ action: "retarget", id: "ext_1", version: "1", target: "default" }));
});

it("uses the saved account and definition for an OAuth return and consumes the continuation once", async () => {
  const pending = { accountId: "17", id: "ext_1", version: "1", continuation: "sealed" };
  sessionStorage.setItem("mcp-return", JSON.stringify(pending));
  const { requests } = directory({ route: "/user/bots?state=return&code=example&iss=https%3A%2F%2Fauth.example" });
  await screen.findByText(/Connected. Choose the tools/);
  expect(requests).toEqual([{ action: "exchange", id: "ext_1", version: "1", continuation: "sealed", state: "return", issuer: "https://auth.example", code: "example" }]);
  expect(sessionStorage.getItem("mcp-return")).toBeNull();
});

it("rejects OAuth returns after switching accounts", async () => {
  sessionStorage.setItem("mcp-changed", JSON.stringify({ accountId: "99", id: "ext_1", version: "1", continuation: "sealed" }));
  const { requests } = directory({ route: "/user/bots?state=changed&code=test" });
  await screen.findByText(/account changed/);
  expect(requests).toEqual([]);
  expect(sessionStorage.getItem("mcp-changed")).toBeNull();
});

it("lets an admin choose an account connection and access labels while approving", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1" });
  await user.click(await within(await screen.findByRole("dialog")).findByText("Review (1)"));
  const approve = await screen.findByRole("button", { name: "Approve for account" });
  const review = within(approve.closest("article"));
  const owner = review.getByLabelText(/^Who connects/);
  expect(within(owner).queryByText("Setup admin")).toBeNull();
  await user.selectOptions(owner, "account");
  await user.selectOptions(review.getByLabelText(/^Who can use it/), "labels");
  expect(approve).toBeDisabled();
  await user.click(review.getByLabelText("Operations"));
  await user.click(review.getByLabelText("Restrict tools before anyone connects"));
  await user.type(review.getByLabelText("Allowed tool names"), "read_orders, read_orders");
  await user.click(approve);
  await waitFor(() => expect(requests).toEqual([{
    action: "publish", id: "ext_3", version: "3", credential_scope: "account", limited: true, tools: ["read_orders"],
    audience: "labels", label_ids: ["ops"], access_revision: "42",
  }]));
});

it("shows shared connector readiness without credential controls", async () => {
  const { user } = directory({ shared: true, route: "/user/bots?extensions=1" });
  const card = within(await screen.findByRole("article", { name: "Docs" }));
  expect(card.getByText("Connected")).toBeInTheDocument();
  expect(card.getByText("Shared in this account")).toBeInTheDocument();
  expect(card.getByText("Account settings locked")).toBeInTheDocument();
  await user.click(card.getByText("View details"));
  expect(screen.queryByText("Sign in with OAuth")).toBeNull();
  expect(screen.queryByText("Disconnect")).toBeNull();
});

it("explains access for the selected bot and switches to the primary bot without editing either", async () => {
  const { user, requests } = directory();
  await user.click(await screen.findByRole("button", { name: "Details" }));
  const dialog = within(await screen.findByRole("dialog"));
  await user.click(dialog.getByRole("button", { name: "Effective access" }));
  expect(await dialog.findByText("Available (2)")).toBeInTheDocument();
  expect(dialog.getByText(/Limited by access label/)).toBeInTheDocument();
  expect(dialog.getByText("Account admin · Shared in this account · 2 tools · 1 write requires approval")).toBeInTheDocument();
  expect(dialog.getByText("Skill · Installation · Primary bot and all custom bots")).toBeInTheDocument();
  expect(dialog.getByText("Unavailable selection")).toBeInTheDocument();
  const select = dialog.getByRole("combobox", { name: "Preview access for" });
  expect(select).toHaveValue(team.id);
  await user.selectOptions(select, "default");
  expect(await dialog.findByText("Choose a custom bot to use this.")).toBeInTheDocument();
  expect(dialog.queryByText(/2 tools|Unavailable selection/)).toBeNull();
  await user.click(dialog.getByRole("button", { name: "Manage capabilities" }));
  expect(await dialog.findByRole("button", { name: "Library (2)" })).toBeInTheDocument();
  expect(requests).toEqual([]);
});

it("lets account admins narrow inherited tools and confirm membership revocation", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1",
    changes: { scope: "installation", can_govern: true, rule: { version: "rv" }, inherited: { limited: true, allowed: ["read_page"] } } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Connections"));
  await user.click(modal.getByText("Set up connection"));
  expect(modal.queryByLabelText("Target for Docs")).toBeNull();
  await user.click(modal.getByText(/Tool permissions ·/));
  expect(modal.getByText("Setup permits read_page.")).toBeInTheDocument();
  await user.click(modal.getByLabelText("Allow only listed tools"));
  const field = modal.getByLabelText("Allowed tool names");
  await user.type(field, "restricted");
  expect(modal.getByText("Save tool permissions")).toBeDisabled();
  await user.clear(field);
  await user.click(modal.getByLabelText("read_page"));
  await user.click(modal.getByText("Save tool permissions"));
  await modal.findByText("Tool permissions saved.");
  expect(requests[0]).toMatchObject({ action: "tool_policy", rule_version: "rv", limited: true, tools: ["read_page"] });
  await user.click(modal.getByText("Manage saved connections"));
  await user.click(await modal.findByText("Revoke"));
  expect(requests).toHaveLength(1);
  expect(modal.getByText(/Remove Docs access for Membership 24/)).toBeInTheDocument();
  await user.click(modal.getByText("Confirm revoke"));
  await waitFor(() => expect(requests[1]).toMatchObject({ action: "revoke", owner: "unique", stamp: "s1" }));
});

it("explains blocked tools to a member and checks or filters activity without exposing admin controls", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", changes: {
    revision: "g", available: ["read_page", "search"], tools: ["read_page"], connected: true, blocked_tools: ["search"],
    health: { status: "healthy", last_success: "2026-12-29T12:00:00Z" },
  } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Tools and settings"));
  expect(modal.getByRole("checkbox", { name: /search.*Blocked by admin/ })).toBeDisabled();
  expect(modal.queryByText("Suspend")).toBeNull();
  expect(modal.queryByText("Manage saved connections")).toBeNull();
  await user.click(modal.getByText("Check connection"));
  await waitFor(() => expect(requests[0]).toMatchObject({ action: "check", revision: "g" }));
  await user.click(modal.getByText("Activity"));
  expect(await modal.findByText("Docs · Tool call · read_page")).toBeInTheDocument();
  expect(modal.queryByText(/Member 24/)).toBeNull();
  await user.type(modal.getByLabelText("Filter activity on this page"), "finance");
  expect(modal.queryByText(/Refunds · Suspended/)).toBeNull();
  expect(modal.getByText(/Docs · Tool call/)).toBeInTheDocument();
});

it("explains when the admin policy blocks the entire selection", async () => {
  directory({ shared: true, route: "/user/bots?extensions=1", changes: { connected: false, tools_blocked: true } });
  const card = within(await screen.findByRole("article", { name: "Docs" }));
  expect(card.getByText("Tools blocked")).toBeInTheDocument();
  expect(card.getByText(/selected tools are blocked by admin policy/)).toBeInTheDocument();
  expect(card.queryByText(/Waiting for admin|Awaiting connection/)).toBeNull();
});

it("prefills a reviewed OAuth template without connecting or enabling writes automatically", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1" });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Catalog"));
  await user.type(modal.getByLabelText("Search catalog"), "issues");
  expect(modal.queryByText("Briefing")).toBeNull();
  await user.click(modal.getByText("Review template"));
  expect(modal.getByLabelText("MCP server URL")).toHaveValue("https://mcp.linear.app/mcp");
  expect(modal.getByLabelText(/^Scope/)).toHaveValue("account");
  const writes = modal.getByLabelText("Allow write tools with approval");
  expect(writes).not.toBeChecked();
  expect(requests).toEqual([]);
  await user.click(writes);
  await user.click(modal.getByText("Add connector"));
  await waitFor(() => expect(requests[0]).toMatchObject({ name: "Linear", kind: "mcp", auth: "oauth", target: "selected", write_mode: "approval", scope: "account" }));
});

it("keeps personal catalog entries read-only and imports a reviewable knowledge snapshot", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1" });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Catalog"));
  await user.click(within(modal.getByRole("article", { name: "Linear" })).getByText("Review template"));
  expect(modal.queryByLabelText("Allow write tools with approval")).toBeNull();
  await user.selectOptions(modal.getByLabelText(/^Type/), "knowledge");
  await user.type(modal.getByLabelText("Capability name"), "Terms");
  await user.upload(modal.getByLabelText("Import reference text"), new File(["Fiscal May"], "terms.md", { type: "text/markdown" }));
  await waitFor(() => expect(modal.getByLabelText("Reference material")).toHaveValue("Fiscal May"));
  await user.click(modal.getByText("Add knowledge"));
  await waitFor(() => expect(requests[0]).toEqual({ action: "create", scope: "personal", name: "Terms", kind: "knowledge", content: "Fiscal May", target: "all" }));
});

it("selects primary memories for this bot without copying text into its definition", async () => {
  const { user, requests } = directory();
  await user.click(await screen.findByRole("button", { name: "Details" }));
  const mode = await screen.findByLabelText(/Memory for my chats with Finance/);
  expect(mode).toHaveValue("private");
  await user.selectOptions(mode, "selected");
  await user.click(await screen.findByLabelText("Use Pacific time."));
  await user.click(screen.getByText("Save memory settings"));
  await waitFor(() => expect(requests).toEqual([{ mode: "selected", selected: ["time-v2"] }]));
});

it("creates an account bot with a selected connector and an explicit distribution", async () => {
  const { user, requests } = directory({ review: true, route: "/user/bots?extensions=1",
    changes: { restricted: true, audience: "labels", label_ids: ["ops"] } });
  const modal = within(await screen.findByRole("dialog"));
  await user.click(await modal.findByText("Add"));
  await user.selectOptions(modal.getByLabelText(/^Type/), "bot");
  await user.selectOptions(modal.getByLabelText(/^Scope/), "account");
  await user.selectOptions(modal.getByLabelText(/^Distribution/), "available");
  await user.type(modal.getByLabelText("Capability name"), "Research");
  await user.type(modal.getByLabelText("Bot instructions"), "Find the original document.");
  expect(modal.getByLabelText(/^Include Docs/)).toBeDisabled();
  await user.selectOptions(modal.getByLabelText(/^Who can use it/), "labels");
  await user.click(modal.getByLabelText("Operations"));
  await user.click(modal.getByLabelText(/^Include Docs/));
  await user.click(modal.getByText("Add bot"));
  await waitFor(() => expect(requests[0]).toMatchObject({
    action: "create", kind: "bot", scope: "account", target: "available", name: "Research",
    content: "Find the original document.", bot: { extension_ids: ["ext_1"] }, audience: "labels", label_ids: ["ops"],
  }));
});

it("adds an optional bot without changing the primary bot", async () => {
  const { user, requests } = directory({ route: "/user/bots?extensions=1", changes: {
    kind: "bot", target: "available", name: "Research", content: "Check sources.",
  } });
  await user.click(await screen.findByText("Add to my bots"));
  await waitFor(() => expect(requests[0]).toMatchObject({ action: "assign", id: "ext_1", version: "1" }));
});
