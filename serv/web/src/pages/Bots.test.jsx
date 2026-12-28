import React from "react";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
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

function directory({ bots = [team], route = "/user/bots", review = false } = {}) {
  const user = userEvent.setup();
  const requests = [];
  const bootstrap = { account_directory: true, identity: { user_ref: "alice" }, account: { id: "17" } };
  let profile = "";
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
    if (url.endsWith("/default")) {
      if (options.method === "PUT") profile = payload.profile;
      return Response.json({ profile });
    }
    if (url.endsWith("/publication")) return Response.json({
      can_publish: review, recommendations: review ? [update] : [],
      published: [{ ...team, audiences: [{ account_id: "17", label_id: "fin" }] }],
      targets: [{ id: "17", name: "Retail", access_revision: "11", labels: [{ id: "fin", name: "Finance team" }] }],
    });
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
  await user.click(form.getByText("Add a starter"));
  await user.type(form.getByLabelText("Starter 1"), "Show sales");
  await user.click(form.getByText("Save bot"));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(requests).toEqual([expect.objectContaining({
    kind: "agent_profile", name: "Revenue", content: "Use invoices", skill_ids: ["skill:sales"], starters: ["Show sales"],
  })]);
  expect(requests[0]).not.toHaveProperty("tier");
});

it("keeps drafts out of the chat picker and copies only the chosen correction to a suggestion", async () => {
  const { user, requests } = directory({ bots: [team, update] });
  await screen.findByRole("heading", { name: team.name });
  const picker = screen.getByLabelText("Default bot");
  expect(within(picker).queryByText(update.name)).toBeNull();
  await user.selectOptions(picker, team.id);
  await waitFor(() => expect(picker).toHaveValue(team.id));
  await user.click(screen.getByRole("button", { name: "Team" }));
  expect(screen.queryByText(update.name)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Details" }));
  await user.click((await screen.findAllByText("Suggest as bot knowledge"))[0]);
  expect(screen.getByLabelText("Knowledge")).toHaveValue("Sales exclude tax.\nUse euros.");
  await user.click(screen.getByText("Save draft"));
  await waitFor(() => expect(requests).toHaveLength(2));
  expect(requests[1]).toMatchObject({ target_ref: team.id, catalog_revision: "3", knowledge: "Sales exclude tax.\nUse euros." });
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
