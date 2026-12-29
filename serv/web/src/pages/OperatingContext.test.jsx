import React from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { ConsoleProvider } from "@/components/Layout/console-context";
import OperatingContext, { ContextForm } from "./OperatingContext";
import OrganizationProfile from "./OrganizationProfile";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const data = {
  fields: [
    { key: "zone", label: "Time zone", personal: true, default: "UTC" },
    { key: "currency_target", label: "Reporting currency", personal: false },
  ],
  layers: {
    personal: { revision: 2, values: { zone: "Asia/Tokyo" } },
    account: { revision: 1, values: { zone: "Europe/Paris" } },
    installation: { revision: 0, values: null },
  },
};

it("clears only the personal override, showing the inherited calendar and preserving the revision", async () => {
  const save = vi.fn().mockRejectedValue(new Error("Settings changed. Reload and try again."));
  render(<ContextForm data={data} scope="personal" save={save} />);
  expect(screen.queryByLabelText("Reporting currency")).toBeNull();
  expect(screen.getByText("Europe/Paris · account")).toBeTruthy();
  const zone = screen.getByLabelText("Time zone");
  expect(zone.value).toBe("Asia/Tokyo");
  fireEvent.change(zone, { target: { value: "" } });
  fireEvent.click(screen.getByText("Save my preferences"));
  expect(save).toHaveBeenCalledWith({ scope: "personal", revision: 2, values: {} });
  expect((await screen.findByRole("alert")).textContent).toMatch(/Reload/);
});

it("offers measure bindings only during setup and keeps the two currency sources exclusive", () => {
  const { unmount } = render(<ContextForm data={data} scope="account" save={vi.fn()} />);
  expect(screen.getByLabelText("Reporting currency")).toBeTruthy();
  expect(screen.queryByText("Add measure")).toBeNull();
  unmount();
  render(<ContextForm data={data} scope="installation" save={vi.fn()} />);
  fireEvent.click(screen.getByText("Add measure"));
  const currency = screen.getByLabelText("Fixed currency");
  const column = screen.getByLabelText("Currency column");
  fireEvent.change(currency, { target: { value: "CAD" } });
  expect(column.disabled).toBe(true);
  fireEvent.change(currency, { target: { value: "" } });
  fireEvent.change(column, { target: { value: "code" } });
  expect(currency.disabled).toBe(true);
  fireEvent.click(screen.getByText("Remove measure"));
  expect(screen.queryByLabelText("Currency column")).toBeNull();
});

it("renders both clocks and updates the effective preview from the saved revision", async () => {
  const reporting = { zone: "UTC", weekday: "Monday", date: "2026-03-09", local: "2026-03-09T04:30:00Z", week_start: "Monday", fiscal_start: "January", units: "source", locale: "en-US" };
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    const edit = options.method === "PATCH" && JSON.parse(options.body);
    if (edit) calls.push(edit);
    return Response.json({
      ...data, editable: ["personal"],
      layers: { ...data.layers, personal: edit ? { ...edit, revision: 3 } : data.layers.personal },
      effective: { reporting, personal: { ...reporting, zone: edit ? "America/Los_Angeles" : "Asia/Tokyo",
        weekday: edit ? "Sunday" : "Monday", date: edit ? "2026-03-08" : reporting.date,
        local: edit ? "2026-03-08T21:30:00-07:00" : "2026-03-09T13:30:00+09:00" } },
    });
  }));
  render(<QueryClientProvider client={new QueryClient()}>
    <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "member" } } }}><OperatingContext /></ConsoleProvider>
  </QueryClientProvider>);
  const zone = await screen.findByLabelText("Time zone");
  expect(screen.getByText(/Monday, 2026-03-09 · 04:30/)).toBeTruthy();
  fireEvent.change(zone, { target: { value: "America/Los_Angeles" } });
  fireEvent.click(screen.getByText("Save my preferences"));
  expect(await screen.findByText("Sunday, 2026-03-08 · 21:30")).toBeTruthy();
  expect(calls).toEqual([{ scope: "personal", revision: 2, values: { zone: "America/Los_Angeles" } }]);
});

const organization = {
  account_name: "Alpine",
  organization_fields: [
    { key: "name", label: "Organization name", limit: 120 },
    { key: "description", label: "Description", limit: 480 },
    { key: "teams", label: "Teams", limit: 12, section: true },
  ],
  layers: { organization: { revision: 7, values: { name: "Alpine" }, sections: { teams: [{ name: "Studio", description: "Research" }] } } },
};

it("shows members the shared summary and sections without edit controls", () => {
  render(<OrganizationProfile data={{ ...organization, editable: ["personal"] }} />);
  expect(screen.getByText("Alpine")).toBeTruthy();
  fireEvent.click(screen.getByText("Teams (1)"));
  expect(screen.getByText("Research")).toBeTruthy();
  expect(screen.queryByRole("button")).toBeNull();
});

it("keeps directory fields and unsaved drafts separate and detects stale edits", async () => {
  const save = vi.fn().mockRejectedValue(new Error("Reload first"));
  const props = { ...organization, editable: ["organization"], account_description: "Account notes" };
  const { rerender } = render(<OrganizationProfile data={props} save={save} />);
  fireEvent.click(screen.getByText("Edit organization profile"));
  expect(screen.getByLabelText("Organization name").disabled).toBe(true);
  fireEvent.click(screen.getByText("Copy account description for review"));
  expect(screen.getByDisplayValue("Account notes")).toBeTruthy();
  fireEvent.change(screen.getByDisplayValue("Account notes"), { target: { value: "Public summary" } });
  fireEvent.click(screen.getByText("Teams (1)"));
  fireEvent.click(screen.getByText("Remove entry"));
  fireEvent.click(screen.getByText("Add entry"));
  fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Design" } });
  fireEvent.change(screen.getAllByLabelText("Description")[1], { target: { value: "Packaging" } });
  rerender(<OrganizationProfile data={{ ...props, layers: { organization: { revision: 8, values: {} } } }} save={save} />);
  fireEvent.click(screen.getByText("Save organization profile"));
  expect(save).toHaveBeenCalledWith({ scope: "organization", revision: 7, values: { description: "Public summary" },
    sections: { teams: [{ name: "Design", description: "Packaging" }] } });
  expect((await screen.findByRole("alert")).textContent).toMatch(/Reload/);
  expect(screen.getByDisplayValue("Public summary")).toBeTruthy();
});

function renderLabels(admin) {
  const labels = [{ id: "east", name: "East" }, { id: "west", name: "West" }];
  const clock = { zone: "UTC", weekday: "Monday", date: "2026-03-09", local: "2026-03-09T04:30:00Z" };
  const calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url, options) => {
    const target = new URL(url, "http://localhost").searchParams.get("label_id");
    const label = labels.find(l => l.id === (target || "east"));
    if (options.method === "PATCH") calls.push([target, JSON.parse(options.body)]);
    return Response.json({
      ...data, ...organization, access_label: label, access_revision: "policy1",
      editable: target ? ["label", "label_profile"] : ["personal"],
      labels: admin && !target ? labels : undefined,
      layers: { ...data.layers, ...organization.layers,
        label: { revision: 2, values: { zone: label.id === "east" ? "Asia/Seoul" : "America/Toronto" } },
        label_profile: { revision: 5, values: { description: label.name + " operations" } },
      },
      effective: { reporting: clock, personal: clock },
    });
  }));
  render(<QueryClientProvider client={new QueryClient()}>
    <ConsoleProvider value={{ bootstrap: { identity: { user_ref: "member" } } }}><OperatingContext /></ConsoleProvider>
  </QueryClientProvider>);
  return calls;
}

it("shows members their own label profile and the inherited time zone", async () => {
  renderLabels(false);
  expect(await screen.findByText("East operations")).toBeTruthy();
  expect(screen.getByText("Asia/Seoul · label")).toBeTruthy();
  expect(screen.queryByText("West operations")).toBeNull();
  expect(screen.queryByText("Choose an access label to edit")).toBeNull();
  expect(screen.queryByText("Edit label profile")).toBeNull();
});

it("discards drafts on label switch and binds both edits to the selected label and access revision", async () => {
  const calls = renderLabels(true);
  const choose = await screen.findByLabelText(/Choose an access label/);
  fireEvent.change(choose, { target: { value: "east" } });
  fireEvent.click(await screen.findByText("Edit label profile"));
  fireEvent.change(screen.getByLabelText("Description"), { target: { value: "East draft" } });
  fireEvent.change(choose, { target: { value: "west" } });
  expect(await screen.findByText("West operations")).toBeTruthy();
  expect(screen.queryByDisplayValue("East draft")).toBeNull();
  fireEvent.click(screen.getByText("Edit label profile"));
  expect(screen.queryByLabelText("Organization name")).toBeNull();
  fireEvent.change(screen.getByLabelText("Description"), { target: { value: "New details" } });
  fireEvent.click(screen.getByText("Save label profile"));
  await screen.findByText("Edit label profile");
  fireEvent.change(screen.getByDisplayValue("America/Toronto"), { target: { value: "UTC" } });
  fireEvent.click(screen.getByText("Save label settings"));
  expect(calls).toEqual([
    ["west", { scope: "label_profile", revision: 5, access_revision: "policy1", values: { description: "New details" }, sections: {} }],
    ["west", { scope: "label", revision: 2, access_revision: "policy1", values: { zone: "UTC" } }],
  ]);
});
