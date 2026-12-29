import React from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ConsoleProvider } from "@/components/Layout/console-context";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import GuidedSetup from "./GuidedSetup";
import { AnswerFeedback } from "./AgentChat";

vi.mock("@/services/graphql", async importOriginal => ({ ...await importOriginal(), fetchJSON: vi.fn() }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });

const data = { access_label: { id: "7", name: "East" }, access_revision: "a", editable: ["organization"],
  organization_fields: [{ key: "description", label: "Purpose" }, { key: "business_model", label: "Participation" }],
  layers: { label_profile: { revision: 2, values: { description: "Members run this group" } } } };
const preview = { basis: "pin", preview: { label: "East", tables: ["plots"], reporting_zone: "UTC" }, available: true, access_revision: "a" };
const entry = { category: "Terminology", name: "Plot", meaning: "A research site" };
const draft = { entry, profile: { description: "Tentative", business_model: "Volunteers" }, questions: ["When do you meet?"] };
const board = { label: "East", teams: { "team:local": "Local" }, items: [], access_revision: "a", revision: 4 };
function show(child = <GuidedSetup account="1" identity="east" data={data} />) {
  render(<QueryClientProvider client={new QueryClient()}>{child}</QueryClientProvider>);
}
async function start() {
  fetchJSON.mockResolvedValueOnce(preview).mockResolvedValueOnce({ ...preview, draft });
  show();
  fireEvent.click(screen.getByText("Start setup"));
  expect(fetchJSON).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("Preview sources"));
  expect(await screen.findByText("plots")).toBeTruthy();
  fireEvent.change(screen.getByLabelText(/Additional details/), { target: { value: "Research collective" } });
  fireEvent.click(screen.getByText("Generate private draft"));
  expect(await screen.findByText("When do you meet?")).toBeTruthy();
  expect(fetchJSON).toHaveBeenCalledTimes(2);
  expect(JSON.parse(fetchJSON.mock.calls[1][1].body)).toEqual({ basis: "pin", notes: "Research collective" });
}
it("previews sources and fills only missing fields on the active label", async () => {
  await start();
  fireEvent.click(screen.getByText("Review label profile"));
  expect(screen.getByLabelText("Purpose").value).toBe("Members run this group");
  expect(screen.getByLabelText("Participation").value).toBe("Volunteers");
  fetchJSON.mockResolvedValueOnce({});
  fireEvent.click(screen.getByText("Save label profile"));
  expect(await screen.findByText(/Profile saved/)).toBeTruthy();
  expect(screen.getByText("Review term")).toBeTruthy();
  const [url, opts] = fetchJSON.mock.calls[2];
  expect(url).toBe("/api/v1/agent/context?label_id=7");
  expect(JSON.parse(opts.body)).toEqual({ scope: "label_profile", access_revision: "a", revision: 2,
    values: { description: "Members run this group", business_model: "Volunteers" }, sections: {} });
});
it("submits only the edited term for independent review", async () => {
  await start();
  fetchJSON.mockResolvedValue(board);
  fireEvent.click(screen.getByText("Review term"));
  fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "Field plot" } });
  fireEvent.click(screen.getByText("Send for review"));
  expect(await screen.findByText("Sent for independent review.")).toBeTruthy();
  expect(screen.getByText("Review label profile")).toBeTruthy();
  const [url, opts] = fetchJSON.mock.calls[3];
  expect(url).toBe("/api/v1/agent/definitions?community=1");
  expect(JSON.parse(opts.body)).toEqual({ action: "propose", team: "team:local", revision: 4, access_revision: "a", entry: { ...entry, name: "Field plot" } });
});
it("discards a preview when titles change or access changes", async () => {
  fetchJSON.mockResolvedValueOnce(preview).mockResolvedValueOnce({ ...preview, access_revision: "b" });
  show();
  fireEvent.click(screen.getByText("Start setup"));
  fireEvent.click(screen.getByText("Preview sources"));
  await screen.findByText("plots");
  fireEvent.click(screen.getByRole("checkbox"));
  expect(screen.queryByText("Generate private draft")).toBeNull();
  fireEvent.click(screen.getByText("Preview sources"));
  expect((await screen.findByRole("alert")).textContent).toContain("Access changed");
  expect(fetchJSON.mock.calls[1][0]).toContain("?titles=1");
});
it("lets members review a chat correction without sending feedback or a transcript", async () => {
  fetchJSON.mockResolvedValue(board);
  const onRate = vi.fn();
  show(<ConsoleProvider value={{ bootstrap: { identity: { user_ref: "sam" }, account: { id: "1" }, scope: { access_revision: "console-hash" } } }}>
    <AnswerFeedback messageID="m" onRate={onRate} />
  </ConsoleProvider>);
  fireEvent.click(screen.getByText("Wrong"));
  fireEvent.change(screen.getByLabelText("What should it have said?"), { target: { value: "Our weekly gathering" } });
  fireEvent.click(screen.getByText("Suggest knowledge"));
  expect((await screen.findByLabelText("Meaning or practice")).value).toBe("Our weekly gathering");
  fireEvent.click(screen.getByText("Back to answer"));
  expect(fetchJSON).toHaveBeenCalledTimes(1);
  expect(onRate).not.toHaveBeenCalled();
});
