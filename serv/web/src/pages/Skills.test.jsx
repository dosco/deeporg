import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ConsoleProvider } from "../components/Layout/console-context";
import { addSkill, changeSkillPublication, listSkills, skillManagement } from "../services/agent";
import Skills from "./Skills";

vi.mock("../services/agent", () => ({
  addSkill: vi.fn(),
  changeSkillPublication: vi.fn(),
  deleteSkill: vi.fn(),
  listSkills: vi.fn(),
  skillManagement: vi.fn(),
  updateSkill: vi.fn(),
}));

const account = "27";
const skill = { id: "skill:review", name: "Review tickets", description: "For weekly triage", content: "Check the age of each open ticket.", revision: 4 };
const target = { id: account, name: "Operations", access_revision: "policy-1", labels: [{ id: "triage", name: "Triage" }] };

function renderSkills() {
  const bootstrap = {
    account_directory: true,
    scope: { account_id: account, access_revision: target.access_revision },
    identity: { user_ref: "member-ref" },
  };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap }}>
        <Skills />
      </ConsoleProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  listSkills.mockResolvedValue([]);
  skillManagement.mockResolvedValue({ can_publish: false });
  changeSkillPublication.mockResolvedValue({});
  addSkill.mockResolvedValue(skill);
});
afterEach(cleanup);

describe("Skills", () => {
  it("imports Markdown into the editor before adding a personal skill", async () => {
    changeSkillPublication.mockResolvedValueOnce(skill);
    const { container } = renderSkills();
    const file = { size: 40, text: async () => "# Review tickets" };
    fireEvent.change(container.querySelector("input[type=file]"), { target: { files: [file] } });
    await waitFor(() => expect(screen.getByRole("textbox", { name: "Skill name" })).toHaveValue(skill.name));
    expect(changeSkillPublication).toHaveBeenCalledWith(account, { action: "import", markdown: "# Review tickets" });
    expect(addSkill).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Add skill" }));
    await waitFor(() => expect(addSkill).toHaveBeenCalledWith({ name: skill.name, description: skill.description, content: skill.content }));
  });

  it("lets members recommend their current personal revision", async () => {
    listSkills.mockResolvedValueOnce([{ ...skill, mine: true }]);
    renderSkills();
    const button = await screen.findByRole("button", { name: "Recommend for sharing" });
    await waitFor(() => expect(button).toBeEnabled());
    fireEvent.click(button);
    await waitFor(() => expect(changeSkillPublication).toHaveBeenCalledWith(account, { action: "recommend", id: skill.id, revision: 4 }));
    expect(screen.queryByRole("button", { name: "Publish", exact: true })).not.toBeInTheDocument();
  });

  it("shows the submitted instructions and approves the inspected revision for a label", async () => {
    skillManagement.mockResolvedValue({
      can_publish: true,
      targets: [target, { id: "55", name: "Finance", labels: [] }],
      recommendations: [skill],
      published: [],
    });
    renderSkills();
    fireEvent.click(await screen.findByRole("button", { name: "Review", exact: true }));
    const audience = screen.getByRole("group", { name: "Who can use this skill?" });
    expect(screen.getAllByText(skill.content).some((node) => node.tagName === "PRE")).toBe(true);
    expect(within(audience).queryByText("Finance")).not.toBeInTheDocument();
    fireEvent.click(within(audience).getByRole("checkbox", { name: "Everyone in Operations" }));
    fireEvent.click(within(audience).getByRole("checkbox", { name: "Triage" }));
    fireEvent.click(screen.getByRole("button", { name: "Approve and publish" }));
    await waitFor(() => expect(changeSkillPublication).toHaveBeenCalledWith(account, {
      action: "publish",
      id: skill.id,
      revision: 4,
      audiences: [{ account_id: account, label_id: "triage", access_revision: target.access_revision }],
    }));
  });

  it("keeps the audience editable when the publisher has no access to the skill text", async () => {
    skillManagement.mockResolvedValue({
      can_publish: true,
      targets: [target],
      recommendations: [],
      published: [{ id: skill.id, revision: 5, audiences: [{ account_id: account, label_id: "triage" }] }],
    });
    renderSkills();
    expect(await screen.findByText("Restricted skill", { exact: true })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Edit audience" }));
    expect(screen.getByRole("heading", { name: "Edit restricted skill audience" })).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "Triage" })).toBeChecked();
    expect(screen.queryByText("Read instructions")).not.toBeInTheDocument();
  });
});
