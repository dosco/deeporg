import React from "react";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { afterEach, describe, expect, it, vi } from "vitest";

import { MemoryRouter } from "@/test/MemoryRouter";
import AdminSetup from "./AdminSetup";
import { ConsoleProvider } from "@/components/Layout/console-context";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const details = {
  store_backed: true,
  databases: [{ name: "sample", type: "sqlite", tables: 7 }],
  model: { provider: "openai", model: "", ready: true },
  people: [{ email: "ada@example.com", role: "admin" }],
  invites: [],
};

// answer picks a reply by method and path, so the order of requests does not matter.
function stubFetch(answer) {
  const fetchMock = vi.fn(async (url, options = {}) => {
    const reply = answer(options.method || "GET", url, options);
    return { ok: reply.status >= 200 && reply.status < 300, status: reply.status, text: async () => JSON.stringify(reply.body) };
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderPage(bootstrap, route = "/admin/setup") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <ConsoleProvider value={{ bootstrap, isLoading: false, error: null }}>
        <MemoryRouter initialEntries={[route]}><AdminSetup /></MemoryRouter>
      </ConsoleProvider>
    </QueryClientProvider>
  );
}

const admin = { identity: { role: "admin" }, manage: { store_backed: true } };

// rule matches the list item that sums up one rule of a role, whose text is
// split across spans.
function rule(text) {
  return (_, element) => element?.tagName === "LI" && element.textContent === text;
}

describe("admin setup", () => {
  it("saves goal definitions with the loaded settings revision and exact values", async () => {
    const fetchMock = stubFetch((method, url) => {
      if (url !== "/api/v1/setup/goals") return { status: 200, body: details };
      return method === "PATCH" ? { status: 200, body: { version: "8" } }
        : { status: 200, body: { version: "7", actions: [], state_machines: [] } };
    });
    renderPage(admin);
    fireEvent.click(await screen.findByRole("button", { name: "Edit goal planning" }));
    fireEvent.click(await screen.findByRole("button", { name: "Add action" }));
    fireEvent.change(screen.getByLabelText("Table"), { target: { value: "orders" } });
    fireEvent.change(screen.getByLabelText("Action name"), { target: { value: "releaseOrder" } });
    fireEvent.change(screen.getByLabelText("Required values"), { target: { value: '{"amount":9007199254740993}' } });
    fireEvent.change(screen.getByLabelText("New values"), { target: { value: '{"status":"released"}' } });
    fireEvent.click(screen.getByRole("button", { name: "Save goal planning" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/v1/setup/goals", expect.objectContaining({ method: "PATCH" })));
    const [, request] = fetchMock.mock.calls.find(([, options]) => options?.method === "PATCH");
    expect(JSON.parse(request.body)).toMatchObject({
      version: "7", actions: [{ source: "sample", table: "orders", name: "releaseOrder", require: '{"amount":9007199254740993}', set: '{"status":"released"}' }],
    });
  });

  it("shows what is connected and who can sign in", async () => {
    stubFetch(() => ({ status: 200, body: details }));
    renderPage(admin);

    expect(await screen.findByText("sample")).toBeInTheDocument();
    expect(screen.getByText("sqlite, 7 tables")).toBeInTheDocument();
    expect(screen.getByText(/The built-in agent uses/)).toHaveTextContent("openai, with the provider's default model.");
    expect(screen.getByText("ada@example.com")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect another database" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Change the model" })).toBeInTheDocument();
  });

  it("opens the database screen with a name to give the new database", async () => {
    stubFetch(() => ({ status: 200, body: details }));
    renderPage(admin);

    fireEvent.click(await screen.findByRole("button", { name: "Connect another database" }));
    expect(screen.getByRole("heading", { name: "Connect another database" })).toBeInTheDocument();
    expect(screen.getByLabelText(/^Name/)).toBeInTheDocument();
    // Leaving goes back to the page, with nothing changed.
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(await screen.findByRole("heading", { name: "Setup" })).toBeInTheDocument();
  });

  it("makes an invite link to send, and can withdraw it", async () => {
    let invited = false;
    const fetchMock = stubFetch((method, url) => {
      if (method === "POST" && url === "/api/v1/setup/invites") {
        invited = true;
        return { status: 200, body: { email: "sam@example.com", link: "http://127.0.0.1:8080/invite?token=abc", expires_at: 1 } };
      }
      if (method === "DELETE") {
        invited = false;
        return { status: 200, body: { withdrawn: true } };
      }
      return { status: 200, body: { ...details, invites: invited ? [{ email: "sam@example.com", role: "user" }] : [] } };
    });
    renderPage(admin);

    fireEvent.change(await screen.findByLabelText("Invite a teammate"), { target: { value: " sam@example.com " } });
    fireEvent.click(screen.getByRole("button", { name: "Make an invite link" }));

    expect(await screen.findByLabelText("Invite link")).toHaveTextContent("http://127.0.0.1:8080/invite?token=abc");
    expect(screen.getByRole("status")).toHaveTextContent("Send this link to sam@example.com. It works once, for a week.");
    const post = fetchMock.mock.calls.find(([, options]) => options?.method === "POST");
    expect(JSON.parse(post[1].body)).toEqual({ email: "sam@example.com", role: "user" });

    fireEvent.click(await screen.findByRole("button", { name: "Withdraw" }));
    await waitFor(() => expect(screen.queryByLabelText("Invite link")).not.toBeInTheDocument());
    const withdrawn = fetchMock.mock.calls.find(([, options]) => options?.method === "DELETE");
    expect(withdrawn[0]).toBe("/api/v1/setup/invites?email=sam%40example.com");
  });

  it("applies a single visibility draft across databases", async () => {
    const tables = [
      { name: "accounts", access: "everyone" },
      { name: "invoices", access: "admins" },
      { name: "salaries", access: "everyone" },
    ];
    let saved = tables;
    let expenses = { name: "expenses", access: "everyone" };
    const fetchMock = stubFetch((method, url, options) => {
      if (method === "PATCH" && url === "/api/v1/setup/access") {
        const body = JSON.parse(options.body);
        const [sample, finance] = body.changes;
        saved = tables.map((table) => ({ ...table, access: sample.tables[table.name] || "everyone" }));
        expenses = { ...expenses, access: finance.tables.expenses };
        return { status: 200, body: { database: "sample", restarting: false, boot: "b1" } };
      }
      if (url === "/api/v1/setup") {
        return { status: 200, body: { boot: "b1" } };
      }
      return { status: 200, body: { ...details, access_revision: "4", databases: [
        { name: "sample", type: "sqlite", tables: 3, table_list: saved },
        { name: "finance", type: "sqlite", tables: 1, table_list: [expenses] },
      ] } };
    });
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });
    renderPage(admin);

    expect(await screen.findByText("1 for admin data roles only. Permitted data roles can read the rest.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Choose who can read each table of sample" }));
    expect(screen.getByLabelText("Who can read invoices")).toHaveValue("admins");
    // Nothing to save until something changes.
    expect(screen.queryByRole("button", { name: "Apply changes" })).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Who can read salaries"), { target: { value: "nobody" } });
    fireEvent.change(screen.getByLabelText("Who can read invoices"), { target: { value: "everyone" } });
    fireEvent.click(screen.getByRole("button", { name: "Choose who can read each table of finance" }));
    fireEvent.change(screen.getByLabelText("Who can read expenses"), { target: { value: "admins" } });
    fireEvent.change(screen.getByLabelText("Change comment"), { target: { value: "Review sensitive tables" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply changes" }));

    // The server took it without a restart, so the page shows the new
    // choice without reloading.
    expect(await screen.findByText("1 for nobody. Permitted data roles can read the rest.")).toBeInTheDocument();
    expect(reload).not.toHaveBeenCalled();
    const post = fetchMock.mock.calls.find(([url, options]) => url === "/api/v1/setup/access" && options?.method === "PATCH");
    expect(JSON.parse(post[1].body)).toEqual({ version: "4", comment: "Review sensitive tables", changes: [
      { database: "sample", tables: { salaries: "nobody" } },
      { database: "finance", tables: { expenses: "admins" } },
    ] });
  });

  it("waits for the server to come back when it had to restart to take a change", async () => {
    let boot = "b1";
    stubFetch((method, url) => {
      if (method === "PATCH" && url === "/api/v1/setup/access") {
        boot = "b2";
        return { status: 200, body: { database: "sample", restarting: true, boot: "b1" } };
      }
      if (url === "/api/v1/setup") {
        return { status: 200, body: { boot } };
      }
      return { status: 200, body: { ...details, access_revision: "4", databases: [{ name: "sample", type: "sqlite", tables: 1, table_list: [{ name: "salaries", access: "everyone" }] }] } };
    });
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });
    renderPage(admin);

    fireEvent.click(await screen.findByRole("button", { name: "Choose who can read each table of sample" }));
    fireEvent.change(screen.getByLabelText("Who can read salaries"), { target: { value: "admins" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply changes" }));
    await waitFor(() => expect(reload).toHaveBeenCalled(), { timeout: 3000 });
  });

  it("says every table is open when none is hidden, and why when a change is refused", async () => {
    stubFetch((method, url) => {
      if (method === "PATCH" && url === "/api/v1/setup/access") {
        return { status: 400, body: { error: "the database sample has no table named salaries" } };
      }
      return { status: 200, body: { ...details, access_revision: "4", databases: [{ name: "sample", type: "sqlite", tables: 1, table_list: [{ name: "salaries", access: "everyone" }] }] } };
    });
    renderPage(admin);

    expect(await screen.findByText("All tables are open to permitted data roles.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Choose who can read each table of sample" }));
    fireEvent.change(screen.getByLabelText("Who can read salaries"), { target: { value: "admins" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply changes" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("has no table named salaries");
    // Backing out puts the choice back.
    fireEvent.click(screen.getByRole("button", { name: "Discard draft" }));
    expect(screen.getByText("All tables are open to permitted data roles.")).toBeInTheDocument();
  });

  it("keeps a stale access draft through a console access refresh for the same admin", async () => {
    let version = "4";
    const fetchMock = stubFetch((method, url) => {
      if (method === "PATCH" && url === "/api/v1/setup/access") {
        version = "5";
        return { status: 409, body: { error: "The stored configuration changed." } };
      }
      return { status: 200, body: { ...details, access_revision: version, databases: [
        { name: "sample", type: "sqlite", tables: 1, table_list: [{ name: "salaries", access: version === "4" ? "everyone" : "admins" }] },
      ] } };
    });
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    function Session({ authorized, owner = "first-admin" }) {
      const [installationAccessDraft, setInstallationAccessDraft] = React.useState(null);
      const bootstrap = { ...admin, identity: { authenticated: true, user_ref: owner } };
      return <QueryClientProvider client={client}>
        <ConsoleProvider value={{ bootstrap, installationAccessDraft, setInstallationAccessDraft }}>
          <MemoryRouter initialEntries={["/admin/setup"]}>{authorized && <AdminSetup />}</MemoryRouter>
        </ConsoleProvider>
      </QueryClientProvider>;
    }
    const { rerender } = render(<Session authorized />);

    fireEvent.click(await screen.findByRole("button", { name: "Choose who can read each table of sample" }));
    fireEvent.change(screen.getByLabelText("Who can read salaries"), { target: { value: "nobody" } });
    fireEvent.change(screen.getByLabelText("Change comment"), { target: { value: "My draft" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply changes" }));

    expect(await screen.findByText("Saved choice for salaries is admin data roles only.")).toBeInTheDocument();
    rerender(<Session authorized={false} />);
    expect(screen.queryByLabelText("Who can read salaries")).not.toBeInTheDocument();
    rerender(<Session authorized />);
    expect(await screen.findByLabelText("Who can read salaries")).toHaveValue("nobody");
    expect(screen.getByLabelText("Change comment")).toHaveValue("My draft");
    expect(screen.getByRole("button", { name: "Apply changes" })).toBeDisabled();
    const save = fetchMock.mock.calls.find(([url, options]) => url === "/api/v1/setup/access" && options?.method === "PATCH");
    expect(JSON.parse(save[1].body).version).toBe("4");
    rerender(<Session authorized owner="other-admin" />);
    expect(screen.queryByLabelText("Change comment")).not.toBeInTheDocument();
  });

  it("makes a role that sees some rows of one table and none of another", async () => {
    const table_list = [
      { name: "deals", access: "everyone", columns: ["amount", "id", "owner_email", "region"] },
      { name: "invoices", access: "admins", columns: ["id"] },
      { name: "salaries", access: "everyone", columns: ["id", "pay"] },
    ];
    let roles = [];
    const fetchMock = stubFetch((method, url, options) => {
      if (method === "POST" && url === "/api/v1/setup/roles") {
        const body = JSON.parse(options.body);
        roles = [{ name: body.name, people: 0, rules: body.rules }];
        return { status: 200, body: { name: body.name, restarting: false, boot: "b1" } };
      }
      return { status: 200, body: { ...details, databases: [{ name: "sample", type: "sqlite", tables: 3, table_list }], roles } };
    });
    renderPage(admin);

    fireEvent.click(await screen.findByRole("button", { name: "Make a role" }));
    // Admin-only tables stay that way for every role, so they are not offered.
    expect(screen.queryByLabelText("What the role sees of invoices")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Make the role" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: "EMEA_sales" } });
    fireEvent.change(screen.getByLabelText("What the role sees of deals"), { target: { value: "some" } });
    fireEvent.change(screen.getByLabelText("Column of deals the rows match on"), { target: { value: "region" } });
    fireEvent.change(screen.getByLabelText("Value of deals.region"), { target: { value: "EMEA" } });
    fireEvent.change(screen.getByLabelText("What the role sees of salaries"), { target: { value: "none" } });
    fireEvent.click(screen.getByRole("button", { name: "Make the role" }));

    expect(await screen.findByText("emea_sales")).toBeInTheDocument();
    expect(screen.getByText(rule("deals: rows where region is EMEA"))).toBeInTheDocument();
    expect(screen.getByText(rule("salaries: none of it"))).toBeInTheDocument();
    const post = fetchMock.mock.calls.find(([url, options]) => url === "/api/v1/setup/roles" && options?.method === "POST");
    expect(JSON.parse(post[1].body)).toEqual({
      name: "emea_sales",
      rules: [
        { database: "sample", table: "deals", access: "matching", column: "region", equals: "value", value: "EMEA" },
        { database: "sample", table: "salaries", access: "hidden" },
      ],
    });
  });

  it("edits a role filter locally and submits only the validated structured rule", async () => {
    const table_list = [{ name: "deals", access: "everyone", columns: ["region", "owner"] }];
    const calls = stubFetch(() => ({ status: 200, body: { ...details, databases: [{ name: "sample", table_list }], roles: [] } }));
    renderPage(admin);
    fireEvent.click(await screen.findByRole("button", { name: "Make a role" }));
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: "reps" } });
    fireEvent.change(screen.getByLabelText("What the role sees of deals"), { target: { value: "some" } });
    fireEvent.click(screen.getByRole("button", { name: "Edit filter" }));
    const field = await screen.findByLabelText("Row filter");
    const edit = value => fireEvent.change(field, { target: { value } });
    field.select();
    fireEvent.keyDown(field, { key: "{" });
    expect(field).toHaveValue("{}");
    fireEvent.keyDown(field, { key: " ", ctrlKey: true });
    const suggestions = await screen.findByRole("listbox", { name: "Suggestions" });
    expect(within(suggestions).getByRole("option", { name: "owner" })).toBeVisible();
    fireEvent.keyDown(field, { key: "Escape" });
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(field).toBeVisible();
    edit("{ secret: { eq: 1 } }");
    expect(screen.getByRole("button", { name: "Use filter" })).toBeDisabled();
    edit("{ owner: { eq: $user_email } }");
    fireEvent.click(screen.getByRole("button", { name: "Use filter" }));
    expect(screen.getByLabelText("What deals.owner must be")).toHaveValue("email");
    expect(calls.mock.calls.map(([url, options]) => [url, options?.method || "GET"])).toEqual([
      ["/api/v1/setup/details", "GET"], ["/api/v1/setup/extensions", "GET"],
    ]);
    fireEvent.click(screen.getByRole("button", { name: "Make the role" }));
    const [, options] = calls.mock.calls.find(([url]) => url === "/api/v1/setup/roles");
    expect(JSON.parse(options.body).rules).toEqual([
      { database: "sample", table: "deals", access: "matching", column: "owner", equals: "email", value: "" },
    ]);
  });

  it("saves table write restrictions with the source's read rules", async () => {
    const table_list = [{ name: "tickets", access: "everyone", columns: ["status"] }];
    const fetchMock = stubFetch((method, url) => {
      if (method === "POST" && url === "/api/v1/setup/roles") {
        return { status: 200, body: { name: "operations_analyst", restarting: false, boot: "b1" } };
      }
      return { status: 200, body: { ...details, databases: [{ name: "ops", type: "sqlite", table_list }], roles: [] } };
    });
    renderPage(admin);

    fireEvent.click(await screen.findByRole("button", { name: "Make a role" }));
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: "operations_analyst" } });
    fireEvent.click(screen.getByText("Write restrictions for tickets"));
    for (const operation of ["insert", "upsert", "delete"]) {
      fireEvent.click(screen.getByRole("checkbox", { name: `Block ${operation}` }));
    }
    fireEvent.click(screen.getByRole("button", { name: "Make the role" }));

    await screen.findByRole("button", { name: "Make a role" });
    const post = fetchMock.mock.calls.find(([url, options]) => url === "/api/v1/setup/roles" && options?.method === "POST");
    expect(JSON.parse(post[1].body)).toEqual({
      name: "operations_analyst",
      rules: [{ database: "ops", table: "tickets", access: "inherit", blocked_operations: ["insert", "upsert", "delete"] }],
    });
  });

  it("shows which tables a row rule carries to, and lets a table show every row", async () => {
    const table_list = [
      { name: "accounts", access: "everyone", columns: ["id", "plan"] },
      { name: "invoices", access: "everyone", columns: ["account_id", "id", "subscription_id"], links: [{ column: "account_id", table: "accounts" }, { column: "subscription_id", table: "subscriptions" }] },
      { name: "payments", access: "everyone", columns: ["id", "invoice_id"], links: [{ column: "invoice_id", table: "invoices" }] },
      { name: "subscriptions", access: "everyone", columns: ["account_id", "id"], links: [{ column: "account_id", table: "accounts" }] },
      { name: "audit", access: "admins", columns: ["account_id", "id"], links: [{ column: "account_id", table: "accounts" }] },
    ];
    const fromAccounts = { database: "sample", table: "subscriptions", from: ["accounts"] };
    let roles = [];
    const fetchMock = stubFetch((method, url, options) => {
      if (method === "POST" && url === "/api/v1/setup/roles?preview=1") {
        const body = JSON.parse(options.body);
        const limited = body.rules.some((rule) => rule.table === "invoices" && rule.access === "every");
        return { status: 200, body: { related_limits: limited ? [fromAccounts] : [
          { database: "sample", table: "invoices", from: ["accounts", "subscriptions"] },
          { database: "sample", table: "payments", from: ["invoices"] },
          fromAccounts,
        ] } };
      }
      if (method === "POST" && url === "/api/v1/setup/roles") {
        const body = JSON.parse(options.body);
        roles = [{ name: body.name, people: 0, rules: body.rules }];
        return { status: 200, body: { name: body.name, restarting: false, boot: "b1" } };
      }
      return { status: 200, body: { ...details, databases: [{ name: "sample", type: "sqlite", tables: 5, table_list }], roles } };
    });
    renderPage(admin);

    fireEvent.click(await screen.findByRole("button", { name: "Make a role" }));
    fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: "enterprise_team" } });
    fireEvent.change(screen.getByLabelText("What the role sees of accounts"), { target: { value: "some" } });
    fireEvent.change(screen.getByLabelText("Column of accounts the rows match on"), { target: { value: "plan" } });
    fireEvent.change(screen.getByLabelText("Value of accounts.plan"), { target: { value: "enterprise" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview row restrictions" }));
    expect(await screen.findByText((_, el) => el?.tagName === "LI" && el.textContent?.includes("Only the payments of invoices"))).toBeInTheDocument();
    expect(screen.getByText((_, el) => el?.tagName === "LI" && el.textContent?.includes("Only the invoices of accounts and subscriptions"))).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("What the role sees of invoices"), { target: { value: "every" } });
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Preview row restrictions" }));
    expect(await screen.findByText((_, el) => el?.tagName === "LI" && el.textContent?.includes("Only the subscriptions of accounts"))).toBeInTheDocument();
    expect(screen.queryByText((_, el) => el?.tagName === "LI" && el.textContent?.includes("Only the payments"))).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Make the role" }));

    expect(await screen.findByText("enterprise_team")).toBeInTheDocument();
    expect(screen.getByText(rule("invoices: every row, including those linked to rows this role cannot see"))).toBeInTheDocument();
    const post = fetchMock.mock.calls.find(([url, options]) => url === "/api/v1/setup/roles" && options?.method === "POST");
    expect(JSON.parse(post[1].body)).toEqual({
      name: "enterprise_team",
      rules: [
        { database: "sample", table: "accounts", access: "matching", column: "plan", equals: "value", value: "enterprise" },
        { database: "sample", table: "invoices", access: "every" },
      ],
    });
  });

  it("gives people a role, and removes only a role nobody has", async () => {
    let roles = [
      { name: "reps", people: 1, rules: [{ database: "sample", table: "deals", access: "matching", column: "owner_email", equals: "email" }] },
      { name: "temps", people: 0, rules: [], custom: [{ database: "sample", table: "notes" }] },
    ];
    let team = [
      { email: "ada@example.com", role: "admin", you: true },
      { email: "kim@example.com", role: "reps", you: false },
    ];
    const fetchMock = stubFetch((method, url, options) => {
      if (method === "DELETE" && url.startsWith("/api/v1/setup/roles")) {
        roles = roles.filter((role) => role.name !== "temps");
        return { status: 200, body: { name: "temps", restarting: false, boot: "b1" } };
      }
      if (method === "POST" && url === "/api/v1/setup/people") {
        const body = JSON.parse(options.body);
        team = team.map((person) => (person.email === body.email ? { ...person, role: body.role } : person));
        return { status: 200, body };
      }
      return {
        status: 200,
        body: { ...details, databases: [{ name: "sample", type: "sqlite", tables: 1, table_list: [{ name: "deals", access: "everyone", columns: ["owner_email"] }] }], people: team, roles },
      };
    });
    renderPage(admin);

    expect(await screen.findByText(rule("deals: rows where owner_email is the person's email"))).toBeInTheDocument();
    expect(screen.getByText(rule("notes: a rule written in the configuration, which this page leaves as it is"))).toBeInTheDocument();
    // A role someone has cannot be removed.
    expect(screen.queryByRole("button", { name: "Remove the role reps" })).not.toBeInTheDocument();

    const kim = screen.getByLabelText("What kim@example.com can do");
    expect(kim).toHaveValue("reps");
    expect([...kim.options].map((option) => option.value)).toEqual(["user", "reps", "temps", "admin"]);
    fireEvent.change(kim, { target: { value: "temps" } });
    await waitFor(() => expect(screen.getByLabelText("What kim@example.com can do")).toHaveValue("temps"));
    expect([...screen.getByLabelText("They").options].map((option) => option.value)).toEqual(["user", "reps", "temps", "admin"]);

    fireEvent.click(screen.getByRole("button", { name: "Remove the role temps" }));
    fireEvent.click(screen.getByRole("button", { name: "Remove the role temps" }));
    await waitFor(() => expect(screen.queryByText("temps", { selector: "span" })).not.toBeInTheDocument());
    const removed = fetchMock.mock.calls.find(([, options]) => options?.method === "DELETE");
    expect(removed[0]).toBe("/api/v1/setup/roles?name=temps");
  });

  it("counts an invite nobody has accepted apart from the people, and keeps its role", async () => {
    const roles = [
      { name: "reps", people: 1, invites: 2, rules: [] },
      { name: "trial", people: 0, invites: 1, rules: [] },
    ];
    stubFetch(() => ({ status: 200, body: { ...details, people: [{ email: "ada@example.com", role: "admin", you: true }], roles } }));
    renderPage(admin);

    expect(await screen.findByText("1 person, 2 invites not accepted yet")).toBeInTheDocument();
    expect(screen.getByText("nobody yet, 1 invite not accepted yet")).toBeInTheDocument();
    // An invite still gives the role, so the role cannot be removed yet.
    expect(screen.queryByRole("button", { name: "Remove the role trial" })).not.toBeInTheDocument();
  });

  it("changes a role, makes a password link and removes a person, but not the admin's own account", async () => {
    let team = [
      { email: "ada@example.com", role: "admin", you: true },
      { email: "sam@example.com", role: "user", you: false },
    ];
    const fetchMock = stubFetch((method, url, options) => {
      if (method === "POST" && url === "/api/v1/setup/people") {
        const body = JSON.parse(options.body);
        team = body.remove ? team.filter((person) => person.email !== body.email) : team.map((person) => (person.email === body.email ? { ...person, role: body.role } : person));
        return { status: 200, body: body.remove ? { removed: true } : { email: body.email, role: body.role } };
      }
      if (method === "POST" && url === "/api/v1/setup/people/reset") {
        return { status: 200, body: { email: "sam@example.com", link: "http://127.0.0.1:8080/reset?token=xyz", expires_at: 1 } };
      }
      return { status: 200, body: { ...details, people: team } };
    });
    renderPage(admin);

    // The admin's own row says so and offers nothing that would lock them out.
    expect(await screen.findByText("admin, you")).toBeInTheDocument();
    expect(screen.queryByLabelText("What ada@example.com can do")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Remove ada@example.com" })).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("What sam@example.com can do"), { target: { value: "admin" } });
    await waitFor(() => expect(screen.getByLabelText("What sam@example.com can do")).toHaveValue("admin"));
    const sent = () => fetchMock.mock.calls.filter(([, options]) => options?.method === "POST").map(([url, options]) => [url, JSON.parse(options.body)]);
    expect(sent()[0]).toEqual(["/api/v1/setup/people", { email: "sam@example.com", role: "admin" }]);

    fireEvent.click(screen.getByRole("button", { name: "New password link for sam@example.com" }));
    expect(await screen.findByLabelText("Password link")).toHaveTextContent("http://127.0.0.1:8080/reset?token=xyz");
    expect(screen.getByRole("status")).toHaveTextContent("It works once, for 24 hours.");

    // Removing asks first, and backing out changes nothing.
    fireEvent.click(screen.getByRole("button", { name: "Remove sam@example.com" }));
    fireEvent.click(screen.getByRole("button", { name: "Keep" }));
    expect(sent().some(([, body]) => body.remove)).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Remove sam@example.com" }));
    expect(screen.getByText("Remove them? They are signed out at once.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Remove sam@example.com" }));
    await waitFor(() => expect(screen.queryByText("sam@example.com")).not.toBeInTheDocument());
    expect(sent().at(-1)).toEqual(["/api/v1/setup/people", { email: "sam@example.com", remove: true }]);
    // The link for someone who is gone is not left on the page.
    expect(screen.queryByLabelText("Password link")).not.toBeInTheDocument();
  });

  it("says why when a change is refused", async () => {
    stubFetch((method, url) => {
      if (method === "POST" && url === "/api/v1/setup/people") {
        return { status: 409, body: { error: "this is the only admin; make someone else an admin first" } };
      }
      return { status: 200, body: { ...details, people: [{ email: "eve@example.com", role: "admin", you: false }] } };
    });
    renderPage(admin);

    fireEvent.change(await screen.findByLabelText("What eve@example.com can do"), { target: { value: "user" } });
    expect(await screen.findByRole("alert")).toHaveTextContent("this is the only admin");
  });

  it("shows only people on a server whose data and model are set in config files", async () => {
    stubFetch(() => ({ status: 200, body: { ...details, store_backed: false } }));
    renderPage({ identity: { role: "admin" }, manage: { store_backed: false } });

    expect(await screen.findByText("ada@example.com")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Connect another database" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Change the model" })).not.toBeInTheDocument();
  });

  it("is closed to anyone who is not an admin with an account", () => {
    const fetchMock = stubFetch(() => ({ status: 200, body: details }));
    renderPage({ identity: { role: "user" } });

    expect(screen.getByText(/Only an admin signed in with a DeepORG account/)).toBeInTheDocument();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

it("returns setup-admin OAuth to the installation manager without an account", async () => {
  sessionStorage.setItem("mcp-global", JSON.stringify({ setup: true, accountId: "", id: "ext_global", version: "7", continuation: "sealed" }));
  const changes = [];
  stubFetch((method, url, options) => {
    if (!url.endsWith("/extensions")) return { status: 200, body: details };
    if (method === "POST") changes.push([url, JSON.parse(options.body)]);
    return { status: 200, body: { editable: ["installation"], extensions: [] } };
  });
  renderPage(admin, "/admin/setup?state=global&code=returned");
  await screen.findByText(/Connected. Choose the tools/);
  expect(changes).toEqual([["/api/v1/setup/extensions", {
    action: "exchange", id: "ext_global", version: "7", state: "global", code: "returned", issuer: "", continuation: "sealed",
  }]]);
  expect(sessionStorage.getItem("mcp-global")).toBeNull();
  fireEvent.click(screen.getByText("Add"));
  fireEvent.change(screen.getByLabelText(/^Type/), { target: { value: "mcp" } });
  expect(screen.getByLabelText("Allow write tools with approval")).toBeDisabled();
  expect(screen.getByText(/Enable connector.write in system.capabilities/)).toBeVisible();
  const owner = screen.getByLabelText(/^Who connects/);
  expect(owner).toHaveValue("personal");
  fireEvent.change(owner, { target: { value: "installation" } });
  expect(screen.getByText(/across all accounts/)).toBeInTheDocument();
  expect(screen.getByText(/admin\/setup as the redirect/)).toBeInTheDocument();
});

it("names the affected audience before disconnecting installation access", async () => {
  const changes = [];
  stubFetch((method, url, options) => {
    if (!url.endsWith("/extensions")) return { status: 200, body: details };
    if (method === "POST") changes.push(JSON.parse(options.body));
    return { status: 200, body: { editable: ["installation"], extensions: [{
      id: "company", name: "Handbook", scope: "installation", credential_scope: "installation",
      kind: "mcp", auth: "oauth", version: "9", revision: "r5", target: "all",
      connected: true, available: ["lookup"], tools: ["lookup"],
    }] } };
  });
  renderPage(admin);
  fireEvent.click(await screen.findByText("Manage capabilities"));
  fireEvent.click(await screen.findByText("Tools and settings"));
  fireEvent.click(screen.getByText("Disconnect"));
  expect(screen.getByText("Disconnect Handbook for all accounts?")).toBeInTheDocument();
  expect(changes).toEqual([]);
  fireEvent.click(screen.getByText("Confirm disconnect"));
  await waitFor(() => expect(changes).toEqual([{ action: "disconnect", id: "company", version: "9", revision: "r5" }]));
});

it("makes the installation impact clear before changing server policy or suspending a capability", async () => {
  const changes = [];
  stubFetch((method, url, options) => {
    if (!url.endsWith("/extensions")) return { status: 200, body: details };
    if (method === "POST") changes.push(JSON.parse(options.body));
    return { status: 200, body: { defaults: { version: "p1", personal_mode: "open" }, editable: ["installation"], extensions: [{
      id: "docs", name: "Docs", scope: "installation", kind: "mcp", auth: "oauth", target: "all", version: "7",
      can_govern: true, connection_locked: true, rule: { version: "r2" },
    }] } };
  });
  renderPage(admin);
  fireEvent.click(await screen.findByText("Manage capabilities"));
  fireEvent.click(await screen.findByText("Connections"));
  fireEvent.click(screen.getByText(/Server policy ·/));
  fireEvent.click(screen.getByLabelText(/Approved servers only/));
  expect(screen.getByText(/changes access across all accounts/)).toBeInTheDocument();
  fireEvent.click(screen.getByText("Save server policy"));
  await screen.findByText("Server policy saved.");
  expect(changes[0]).toEqual({ action: "personal_policy", personal_mode: "managed", rule_version: "p1" });
  fireEvent.click(screen.getByText("Manage"));
  fireEvent.click(screen.getByText("Suspend"));
  expect(screen.getByText(/Pause Docs for all accounts/)).toBeInTheDocument();
  expect(changes).toHaveLength(1);
  fireEvent.click(screen.getByText("Confirm suspend"));
  await waitFor(() => expect(changes[1]).toMatchObject({ action: "suspend", id: "docs", rule_version: "r2" }));
});

it("flags an unhealthy installation connection on Setup without requiring an Inbox", async () => {
  stubFetch((_method, url) => url.endsWith("/extensions")
    ? { status: 200, body: { editable: ["installation"], extensions: [{
      id: "company", name: "Handbook", scope: "installation", credential_scope: "installation",
      kind: "mcp", auth: "oauth", version: "9", revision: "r5", target: "all", health: { status: "sign_in" },
    }] } }
    : { status: 200, body: details });
  renderPage(admin);
  expect(await screen.findByText(/Handbook needs attention/)).toBeVisible();
});

it.each([false, true])("confirms a restore of the chosen settings revision (stale: %s)", async (stale) => {
  let current = "7";
  const createRevision = revision => ({ revision, changed_at: "2026-05-10T15:00:00Z" });
  const path = "/api/v1/setup/history";
  const fetchMock = stubFetch((method, url, options) => {
    if (url === path && method === "GET") {
      return {
        status: 200,
        body: {
          current_revision: current,
          active_revision: current,
          revisions: [createRevision(current), createRevision("6")],
        },
      };
    }
    if (url === path && method === "POST") {
      expect(JSON.parse(options.body)).toEqual({ revision: "6", version: "7" });
      current = "8";
      return stale
        ? { status: 409, body: { error: "The stored configuration changed. Review the current settings before submitting again." } }
        : { status: 200, body: { revision: current, restarting: false } };
    }
    return { status: 200, body: details };
  });
  renderPage(admin);
  const posted = () => fetchMock.mock.calls.filter(([url, options]) => url === path && options?.method === "POST");

  const view = await screen.findByRole("button", { name: "View history" });
  expect(fetchMock.mock.calls.some(([url]) => url === path)).toBe(false);
  fireEvent.click(view);
  fireEvent.click(await screen.findByRole("button", { name: "Restore revision 6" }));
  expect(screen.getByRole("dialog")).toHaveAccessibleName("Restore revision 6?");
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(posted()).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Restore revision 6" }));
  fireEvent.click(screen.getByRole("button", { name: "Confirm restore" }));
  if (stale) {
    expect(await screen.findByRole("alert")).toHaveTextContent("The stored configuration changed");
  } else {
    expect(await screen.findByText("Settings restored as revision 8.")).toBeVisible();
  }
  expect(await screen.findByText("Revision 8 (current)")).toBeVisible();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(posted()).toHaveLength(1);
});
