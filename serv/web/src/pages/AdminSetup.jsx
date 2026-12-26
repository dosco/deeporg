import React from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { DataErrorState, LoadingState, PageHeader } from "@/components/ui";
import { useConsole } from "@/components/Layout/console-context";
import { errorText } from "@/services/graphql";
import { changeRole, inviteTeammate, makePasswordLink, manageState, removePerson, removeRole, saveRole, saveTableAccess, setupDetails, waitForRestart, withdrawInvite } from "@/services/session";
import SetupDatabase from "./SetupDatabase";
import SetupModel from "./SetupModel";

// AdminSetup is where an admin comes back to what first-run setup did: the
// databases that are connected, the model the agent uses, the roles that
// decide who reads which rows, and who has an account. Each can be added to
// or changed here.
const AdminSetup = () => {
  const { bootstrap } = useConsole();
  const queryClient = useQueryClient();
  const { canManage, storeBacked } = manageState(bootstrap);
  const [editing, setEditing] = React.useState(""); // "" | database | model
  const details = useQuery({ queryKey: ["setup-details"], queryFn: setupDetails, enabled: canManage, staleTime: 0 });

  if (!canManage) {
    return (
      <div className="max-w-3xl">
        <PageHeader title="Setup" description="Only an admin signed in with a DeepORG account can change this server's setup." />
      </div>
    );
  }

  // The server restarted with the change, so everything the console knew
  // about it is out of date.
  function changed() {
    setEditing("");
    queryClient.clear();
    window.location.reload();
  }

  if (editing === "database") {
    return <SetupDatabase embedded askName onDone={changed} onSkip={() => setEditing("")} />;
  }
  if (editing === "model") {
    return <SetupModel embedded onDone={changed} onSkip={() => setEditing("")} />;
  }
  if (details.isLoading) {
    return <LoadingState />;
  }
  if (details.error) {
    return <DataErrorState error={details.error} />;
  }

  const { databases = [], model = {}, people = [], invites = [], roles = [] } = details.data || {};
  const roleNames = roles.map((role) => role.name);
  return (
    <div className="max-w-3xl">
      <PageHeader title="Setup" description="What this server is connected to, and who can sign in to it." />

      {storeBacked && (
        <section className="soft-card mt-6 p-5 sm:p-6" aria-labelledby="setup-data">
          <h2 id="setup-data" className="font-display text-[1.375rem] leading-tight">Your data</h2>
          {databases.length === 0 ? (
            <p className="mt-3 text-sm text-muted-foreground">No database is connected yet.</p>
          ) : (
            <ul className="mt-3 grid gap-1.5 text-sm">
              {databases.map((database) => (
                <li key={database.name}>
                  <div className="flex flex-wrap items-baseline gap-x-3">
                    <span className="font-mono">{database.name}</span>
                    <span className="text-muted-foreground">{database.type}, {database.tables} {database.tables === 1 ? "table" : "tables"}</span>
                  </div>
                  <TableAccess database={database} onSaved={() => queryClient.invalidateQueries()} onRestarted={changed} />
                </li>
              ))}
            </ul>
          )}
          <div className="mt-4">
            <Button type="button" variant="secondary" onClick={() => setEditing("database")}>
              {databases.length === 0 ? "Connect a database" : "Connect another database"}
            </Button>
          </div>
        </section>
      )}

      {storeBacked && (
        <section className="soft-card mt-6 p-5 sm:p-6" aria-labelledby="setup-model">
          <h2 id="setup-model" className="font-display text-[1.375rem] leading-tight">Model</h2>
          <p className="mt-3 text-sm text-muted-foreground">
            {model.ready
              ? <>The built-in agent uses <span className="font-mono text-foreground">{model.provider}</span>{model.model ? <>, model <span className="font-mono text-foreground">{model.model}</span></> : ", with the provider's default model"}.</>
              : "The built-in agent has no model yet, so it is off."}
          </p>
          <div className="mt-4">
            <Button type="button" variant="secondary" onClick={() => setEditing("model")}>
              {model.ready ? "Change the model" : "Choose a model"}
            </Button>
          </div>
        </section>
      )}

      {storeBacked && databases.length > 0 && (
        <Roles roles={roles} databases={databases} onSaved={() => queryClient.invalidateQueries()} onRestarted={changed} />
      )}

      <People people={people} invites={invites} roles={roleNames} onChange={() => details.refetch()} />
    </div>
  );
};

const ACCESS_CHOICES = [
  { value: "everyone", label: "everyone" },
  { value: "admins", label: "admins only" },
  { value: "nobody", label: "nobody" },
];

// accessSummary says in a few words how many tables are not open to everyone.
function accessSummary(tables) {
  const admins = tables.filter((table) => table.access === "admins").length;
  const nobody = tables.filter((table) => table.access === "nobody").length;
  if (admins === 0 && nobody === 0) {
    return "Everyone who signs in can read every table.";
  }
  const parts = [];
  if (admins) {
    parts.push(`${admins} for admins only`);
  }
  if (nobody) {
    parts.push(`${nobody} for nobody`);
  }
  return `${parts.join(", ")}. Everyone can read the rest.`;
}

// TableAccess lets the admin choose who can read each table of a database:
// everyone who signs in, admins only, or nobody. The server enforces the
// choice for every query. A table that is not for everyone is also left out
// of the catalog the agent reads, so the agent does not use it for anyone.
// The running server takes the change at once. If it could not, it restarts
// to load it, and the page waits for it to come back.
function TableAccess({ database, onSaved, onRestarted }) {
  const tables = database.table_list || [];
  const [open, setOpen] = React.useState(false);
  const [choice, setChoice] = React.useState({});
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState("");

  if (tables.length === 0) {
    return null;
  }
  const current = (table) => choice[table.name] ?? table.access;
  const changedAny = tables.some((table) => current(table) !== table.access);

  async function save(event) {
    event.preventDefault();
    if (pending || !changedAny) {
      return;
    }
    setPending(true);
    setError("");
    try {
      const hidden = {};
      for (const table of tables) {
        if (current(table) !== "everyone") {
          hidden[table.name] = current(table);
        }
      }
      const reply = await saveTableAccess(database.name, hidden);
      if (reply.restarting) {
        await waitForRestart({ boot: reply.boot, restarting: true });
        onRestarted?.();
        return;
      }
      setOpen(false);
      setChoice({});
      setPending(false);
      onSaved?.();
    } catch (err) {
      setError(errorText(err, "The change could not be saved."));
      setPending(false);
    }
  }

  const quiet = "text-muted-foreground underline underline-offset-4 hover:text-foreground";
  if (!open) {
    return (
      <p className="mt-1.5 flex flex-wrap items-baseline gap-x-3 text-muted-foreground">
        <span>{accessSummary(tables)}</span>
        <button type="button" className={quiet} aria-label={`Choose who can read each table of ${database.name}`} onClick={() => setOpen(true)}>
          Change
        </button>
      </p>
    );
  }
  return (
    <form className="mt-3 grid max-w-md gap-3" onSubmit={save} aria-label={`Who can read each table of ${database.name}`}>
      <p className="text-muted-foreground">Choose who can read each table. The agent only uses tables that are open to everyone.</p>
      <ul className="grid gap-2">
        {tables.map((table) => (
          <li key={table.name} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-4">
            <span className="truncate font-mono">{table.name}</span>
            <Select aria-label={`Who can read ${table.name}`} className="w-40" value={current(table)} disabled={pending} onChange={(event) => setChoice((previous) => ({ ...previous, [table.name]: event.target.value }))}>
              {ACCESS_CHOICES.map((option) => (
                <option key={option.value} value={option.value}>{option.label}</option>
              ))}
            </Select>
          </li>
        ))}
      </ul>
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <div className="flex flex-wrap items-center gap-4">
        <Button type="submit" variant="secondary" disabled={!changedAny || pending}>
          {pending ? "Saving…" : "Save"}
        </Button>
        <button type="button" className={quiet} disabled={pending} onClick={() => { setOpen(false); setChoice({}); setError(""); }}>
          Cancel
        </button>
        <span className="text-xs text-muted-foreground">The change takes effect as soon as you save it.</span>
      </div>
    </form>
  );
}

// roleLabel says in words what a person's role lets them do.
function roleLabel(role) {
  if (role === "admin") {
    return "admin";
  }
  if (!role || role === "user") {
    return "can use DeepORG";
  }
  return `role ${role}`;
}

// roleValue is the choice a person's role shows as. A role that has since
// been removed reads as an ordinary user, which is what the server treats it
// as.
function roleValue(role, roles) {
  if (role === "admin" || roles.includes(role)) {
    return role;
  }
  return "user";
}

// relatedLimitHops is how many foreign keys a row rule is followed through,
// as in the engine (core/source_access_related.go).
const relatedLimitHops = 3;

// relatedLimits works out, the way the engine does, which tables of one
// database a role's row rules carry to. A rule that shows only some rows of
// a table also limits the tables that point at it through a foreign key: a
// role that sees only some accounts sees only the invoices of those
// accounts, and only the payments of those invoices. A hidden table limits
// nothing, and a table set to every row takes no limit and passes none on.
// It returns, for each table that takes a limit, the tables it points at
// that limit it.
export function relatedLimits(tables, ruleFor) {
  const byName = new Map();
  for (const table of tables) {
    byName.set(table.name.toLowerCase(), table);
    byName.set(table.name.toLowerCase().split(".").pop(), table);
  }
  const readable = (table) => ruleFor(table.name)?.access !== "hidden";
  function carried(table, depth, chain) {
    if (ruleFor(table.name)?.access === "every" || depth >= relatedLimitHops) {
      return [];
    }
    const out = [];
    for (const link of table.links || []) {
      const target = byName.get(String(link.table).toLowerCase());
      if (!target || chain.includes(target) || out.includes(target.name) || !readable(target)) {
        continue;
      }
      const next = [...chain, target];
      if (ruleFor(target.name)?.access === "matching" || carried(target, depth + 1, next).length > 0) {
        out.push(target.name);
      }
    }
    return out;
  }
  const result = {};
  for (const table of tables) {
    if (readable(table)) {
      const from = carried(table, 0, [table]);
      if (from.length > 0) {
        result[table.name] = from;
      }
    }
  }
  return result;
}

// listWords joins names into "a", "a and b" or "a, b and c".
function listWords(names) {
  const items = names.map((name) => <span key={name} className="font-mono">{name}</span>);
  return items.flatMap((item, i) => (i === 0 ? [item] : [i === items.length - 1 ? " and " : ", ", item]));
}

// carriedSentence says which rows of a table a role sees because of the
// tables it points at.
function carriedSentence(table, from) {
  return <>Only the <span className="font-mono">{table}</span> of {listWords(from)} this role can see.</>;
}

// ruleSummary says in a few words what one rule of a role does.
function ruleSummary(rule) {
  if (rule.access === "hidden") {
    return <><span className="font-mono">{rule.table}</span>: none of it</>;
  }
  if (rule.access === "every") {
    return <><span className="font-mono">{rule.table}</span>: every row, including those linked to rows this role cannot see</>;
  }
  if (rule.access === "inherit") {
    return <><span className="font-mono">{rule.table}</span>: source read rules</>;
  }
  const what = rule.equals === "email" ? "the person's email" : <span className="font-mono">{rule.value}</span>;
  return <><span className="font-mono">{rule.table}</span>: rows where <span className="font-mono">{rule.column}</span> is {what}</>;
}

// Roles lists the roles an admin made and lets them make, change or remove
// one. A role has a rule for each table everyone may read: all of it, only
// the rows where a column has a value or the person's own email, or none of
// it. Admins read everything whatever the roles say.
function Roles({ roles, databases, onSaved, onRestarted }) {
  // editing is "" (the list), "new", or the name of the role being changed.
  const [editing, setEditing] = React.useState("");
  const [removing, setRemoving] = React.useState("");
  const [error, setError] = React.useState("");

  async function remove(name) {
    setError("");
    try {
      const reply = await removeRole(name);
      setRemoving("");
      if (reply.restarting) {
        await waitForRestart({ boot: reply.boot, restarting: true });
        onRestarted?.();
        return;
      }
      onSaved?.();
    } catch (err) {
      setError(errorText(err, "The role could not be removed."));
    }
  }

  const quiet = "text-muted-foreground underline underline-offset-4 hover:text-foreground";
  if (editing) {
    const role = roles.find((item) => item.name === editing);
    return (
      <section className="soft-card mt-6 p-5 sm:p-6" aria-labelledby="setup-roles">
        <h2 id="setup-roles" className="font-display text-[1.375rem] leading-tight">{role ? `Change the role ${role.name}` : "Make a role"}</h2>
        <RoleEditor
          role={role}
          databases={databases}
          onCancel={() => setEditing("")}
          onSaved={() => { setEditing(""); onSaved?.(); }}
          onRestarted={onRestarted}
        />
      </section>
    );
  }
  return (
    <section className="soft-card mt-6 p-5 sm:p-6" aria-labelledby="setup-roles">
      <h2 id="setup-roles" className="font-display text-[1.375rem] leading-tight">Roles</h2>
      <p className="mt-3 text-sm text-muted-foreground">
        Use a role to filter rows, hide tables, or restrict writes. You can delegate these roles to account admins for use in access labels.
      </p>
      {roles.length > 0 && (
        <ul className="mt-4 grid gap-3 text-sm">
          {roles.map((role) => (
            <li key={role.name} className="grid gap-1">
              <div className="flex flex-wrap items-baseline gap-x-3">
                <span className="font-mono">{role.name}</span>
                <span className="text-muted-foreground">{roleHolders(role)}</span>
                <button type="button" className={quiet} aria-label={`Change the role ${role.name}`} onClick={() => setEditing(role.name)}>
                  Change
                </button>
                {removing === role.name ? (
                  <span className="flex flex-wrap items-baseline gap-x-3">
                    <span className="text-muted-foreground">Remove it?</span>
                    <button type="button" className="font-medium text-destructive underline underline-offset-4" aria-label={`Remove the role ${role.name}`} onClick={() => remove(role.name)}>
                      Remove
                    </button>
                    <button type="button" className={quiet} onClick={() => setRemoving("")}>
                      Keep
                    </button>
                  </span>
                ) : role.people === 0 && !role.invites ? (
                  <button type="button" className={quiet} aria-label={`Remove the role ${role.name}`} onClick={() => setRemoving(role.name)}>
                    Remove
                  </button>
                ) : null}
              </div>
              <ul className="grid gap-0.5 text-muted-foreground">
                {role.rules.length === 0 && (role.custom || []).length === 0 && <li>Reads every table that is open to everyone.</li>}
                {role.rules.map((rule) => (
                  <li key={`${rule.database}:${rule.table}`}>{ruleSummary(rule)}{rule.blocked_operations?.length > 0 && (
                    <span> · Blocks {listWords(rule.blocked_operations)}</span>
                  )}</li>
                ))}
                {databases.flatMap((database) => {
                  const ruleFor = (table) => role.rules.find((rule) => rule.database === database.name && rule.table === table);
                  const open = (database.table_list || []).filter((table) => table.access === "everyone");
                  return Object.entries(relatedLimits(open, ruleFor))
                    .filter(([table]) => !ruleFor(table))
                    .map(([table, from]) => (
                      <li key={`linked:${database.name}:${table}`}><span className="font-mono">{table}</span>: only those of {listWords(from)} this role can see</li>
                    ));
                })}
                {(role.custom || []).map((rule) => (
                  <li key={`custom:${rule.database}:${rule.table}`}><span className="font-mono">{rule.table}</span>: a rule written in the configuration, which this page leaves as it is</li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      )}
      {error && <p role="alert" className="mt-3 text-sm text-destructive">{error}</p>}
      <div className="mt-4">
        <Button type="button" variant="secondary" onClick={() => setEditing("new")}>
          Make a role
        </Button>
      </div>
    </section>
  );
}

// RoleEditor names a new role, or changes an existing one, and sets its rule
// for each table everyone may read.
function RoleEditor({ role, databases, onCancel, onSaved, onRestarted }) {
  const [name, setName] = React.useState(role?.name || "");
  const [rules, setRules] = React.useState(() => {
    const out = {};
    for (const rule of role?.rules || []) {
      out[`${rule.database}:${rule.table}`] = { ...rule, equals: rule.equals || "value", value: rule.value || "" };
    }
    return out;
  });
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState("");
  const custom = new Set((role?.custom || []).map((rule) => `${rule.database}:${rule.table}`));

  // Only tables everyone may read take a role's rule. Admin-only and hidden
  // tables stay as they are for every role.
  const open = databases.map((database) => ({
    name: database.name,
    tables: (database.table_list || []).filter((table) => table.access === "everyone"),
  })).filter((database) => database.tables.length > 0);

  const ruleFor = (database, table) => rules[`${database}:${table.name}`];
  function setRule(database, table, change) {
    const key = `${database}:${table.name}`;
    setRules((previous) => {
      const next = { ...previous };
      const base = previous[key] || { database, table: table.name, access: "inherit", column: (table.columns || [])[0] || "", equals: "value", value: "" };
      const updated = { ...base, ...change };
      if (updated.access === "inherit" && !updated.blocked_operations?.length) {
        delete next[key];
        return next;
      }
      next[key] = updated;
      return next;
    });
  }

  async function save(event) {
    event.preventDefault();
    if (pending) {
      return;
    }
    setPending(true);
    setError("");
    try {
      const list = Object.values(rules).map((rule) => ({
        database: rule.database, table: rule.table, access: rule.access,
        ...(rule.access === "matching" && { column: rule.column, equals: rule.equals, value: rule.equals === "value" ? rule.value : "" }),
        ...(rule.access !== "hidden" && rule.blocked_operations?.length && { blocked_operations: rule.blocked_operations }),
      }));
      const reply = await saveRole(name.trim(), list);
      if (reply.restarting) {
        await waitForRestart({ boot: reply.boot, restarting: true });
        onRestarted?.();
        return;
      }
      setPending(false);
      onSaved?.();
    } catch (err) {
      setError(errorText(err, "The role could not be saved."));
      setPending(false);
    }
  }

  const quiet = "text-muted-foreground underline underline-offset-4 hover:text-foreground";
  return (
    <form className="mt-3 grid gap-5 text-sm" onSubmit={save} aria-label={role ? `Rules of the role ${role.name}` : "A new role"}>
      {!role && (
        <label className="grid max-w-xs gap-1.5">
          <span className="font-medium">Name</span>
          <Input value={name} onChange={(event) => setName(event.target.value.toLowerCase())} placeholder="emea_sales" autoComplete="off" disabled={pending} />
          <span className="text-xs text-muted-foreground">Lower-case letters, digits and underscores.</span>
        </label>
      )}
      <p className="text-muted-foreground">Choose what people with this role see of each table. Admin-only and hidden tables are not listed, because they stay that way for every role.</p>
      <p className="text-muted-foreground">When the role sees only some rows of a table, it also sees only the rows of other tables that are linked to those rows. For example, if it sees only some accounts, it sees only the invoices of those accounts. Choose every row for a table to show all of its rows anyway.</p>
      {open.map((database) => {
        const linked = relatedLimits(database.tables, (name) => rules[`${database.name}:${name}`]);
        return (
        <div key={database.name} className="grid gap-2">
          {open.length > 1 && <p className="font-mono text-muted-foreground">{database.name}</p>}
          <ul className="grid gap-3">
            {database.tables.map((table) => {
              if (custom.has(`${database.name}:${table.name}`)) return null;
              const rule = ruleFor(database.name, table);
              const choice = { hidden: "none", every: "every", matching: "some" }[rule?.access] || "all";
              const blocked = rule?.blocked_operations || [];
              const from = linked[table.name] || [];
              // The links a table would take if it were not set to every row.
              const reachable = choice === "every"
                ? relatedLimits(database.tables, (name) => (name === table.name ? undefined : rules[`${database.name}:${name}`]))[table.name] || []
                : from;
              return (
                <li key={table.name} className="grid gap-2">
                  <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-4">
                    <span className="truncate font-mono">{table.name}</span>
                    <Select
                      aria-label={`What the role sees of ${table.name}`}
                      className="w-40"
                      value={choice}
                      disabled={pending}
                      onChange={(event) => {
                        const value = event.target.value;
                        setRule(database.name, table, {
                          access: { all: "inherit", none: "hidden", every: "every", some: "matching" }[value],
                        });
                      }}
                    >
                      <option value="all">{reachable.length > 0 ? "linked rows" : "all of it"}</option>
                      {(reachable.length > 0 || choice === "every") && <option value="every">every row</option>}
                      <option value="some">some rows</option>
                      <option value="none">none of it</option>
                    </Select>
                  </div>
                  {choice !== "none" && choice !== "every" && from.length > 0 && (
                    <p className="pl-4 text-muted-foreground">{carriedSentence(table.name, from)}</p>
                  )}
                  {choice === "every" && reachable.length > 0 && (
                    <p className="pl-4 text-muted-foreground">Every row, including <span className="font-mono">{table.name}</span> of {listWords(reachable)} this role cannot see.</p>
                  )}
                  {choice === "some" && (
                    <div className="flex flex-wrap items-center gap-2 pl-4 text-muted-foreground">
                      <span>rows where</span>
                      <Select aria-label={`Column of ${table.name} the rows match on`} className="w-auto" value={rule.column} disabled={pending} onChange={(event) => setRule(database.name, table, { column: event.target.value })}>
                        {(table.columns || []).map((column) => (
                          <option key={column} value={column}>{column}</option>
                        ))}
                      </Select>
                      <span>is</span>
                      <Select aria-label={`What ${table.name}.${rule.column} must be`} className="w-auto" value={rule.equals} disabled={pending} onChange={(event) => setRule(database.name, table, { equals: event.target.value })}>
                        <option value="value">this value</option>
                        <option value="email">the person's email</option>
                      </Select>
                      {rule.equals === "value" && (
                        <Input aria-label={`Value of ${table.name}.${rule.column}`} className="w-40" value={rule.value} disabled={pending} onChange={(event) => setRule(database.name, table, { value: event.target.value })} />
                      )}
                    </div>
                  )}
                  {choice !== "none" && (
                    <details className="pl-4" open={blocked.length > 0 || undefined}>
                      <summary>Write restrictions for {table.name}</summary>
                      <p className="text-xs text-muted-foreground">These restrictions apply to writes already enabled on the source.</p>
                      <div className="mt-1 flex flex-wrap gap-3">
                        {["insert", "update", "upsert", "delete"].map((operation) => (
                          <label key={operation} className="flex items-center gap-1">
                            <input type="checkbox" checked={blocked.includes(operation)} disabled={pending} onChange={(event) => {
                              const next = event.target.checked ? [...blocked, operation] : blocked.filter((item) => item !== operation);
                              setRule(database.name, table, { blocked_operations: next });
                            }} /> Block {operation}
                          </label>
                        ))}
                      </div>
                    </details>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
        );
      })}
      {error && <p role="alert" className="text-destructive">{error}</p>}
      <div className="flex flex-wrap items-center gap-4">
        <Button type="submit" variant="secondary" disabled={pending || !name.trim()}>
          {pending ? "Saving…" : role ? "Save" : "Make the role"}
        </Button>
        <button type="button" className={quiet} disabled={pending} onClick={onCancel}>
          Cancel
        </button>
        <span className="text-xs text-muted-foreground">The change takes effect as soon as you save it.</span>
      </div>
    </form>
  );
}

// People lists who has an account and lets the admin invite someone, change
// what a person may do, give them a link for a new password, or remove them.
// An invite and a password link are both links the admin sends; the person
// chooses their own password.
// roleHolders says who has a role: the people who can sign in with it, then
// any invites that give it and are not accepted yet.
function roleHolders(role) {
  const people = role.people === 1 ? "1 person" : `${role.people} people`;
  const invites = role.invites || 0;
  if (invites === 0) return people;
  const waiting = invites === 1 ? "1 invite not accepted yet" : `${invites} invites not accepted yet`;
  return role.people === 0 ? `nobody yet, ${waiting}` : `${people}, ${waiting}`;
}

function People({ people, invites, roles = [], onChange }) {
  const [email, setEmail] = React.useState("");
  const [role, setRole] = React.useState("user");
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState("");
  // made is the link to send: { kind: "invite" | "password", email, link }.
  const [made, setMade] = React.useState(null);
  const [copied, setCopied] = React.useState(false);
  // The person the admin is about to remove, until they confirm or back out.
  const [removing, setRemoving] = React.useState("");

  async function invite(event) {
    event.preventDefault();
    if (!email.trim() || pending) {
      return;
    }
    setPending(true);
    setError("");
    setCopied(false);
    try {
      setMade({ kind: "invite", ...(await inviteTeammate(email.trim(), role)) });
      setEmail("");
      onChange?.();
    } catch (err) {
      setError(errorText(err, "The invite could not be made."));
    } finally {
      setPending(false);
    }
  }

  async function withdraw(address) {
    setError("");
    try {
      await withdrawInvite(address);
      if (made?.email === address) {
        setMade(null);
      }
      onChange?.();
    } catch (err) {
      setError(errorText(err, "The invite could not be withdrawn."));
    }
  }

  async function setPersonRole(address, next) {
    setError("");
    try {
      await changeRole(address, next);
      onChange?.();
    } catch (err) {
      setError(errorText(err, "The role could not be changed."));
    }
  }

  async function passwordLink(address) {
    setError("");
    setCopied(false);
    try {
      setMade({ kind: "password", ...(await makePasswordLink(address)) });
    } catch (err) {
      setError(errorText(err, "The link could not be made."));
    }
  }

  async function remove(address) {
    setError("");
    try {
      await removePerson(address);
      setRemoving("");
      if (made?.email === address) {
        setMade(null);
      }
      onChange?.();
    } catch (err) {
      setError(errorText(err, "The person could not be removed."));
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(made.link);
      setCopied(true);
    } catch {
      // Without clipboard access the link is still there to select.
    }
  }

  const quiet = "text-muted-foreground underline underline-offset-4 hover:text-foreground";
  return (
    <section className="soft-card mt-6 p-5 sm:p-6" aria-labelledby="setup-people">
      <h2 id="setup-people" className="font-display text-[1.375rem] leading-tight">People</h2>
      <ul className="mt-3 grid gap-2.5 text-sm">
        {people.map((person) => (
          <li key={person.email} className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
            <span>{person.email}</span>
            {person.you ? (
              // An admin cannot demote or remove their own account, so that a
              // server is never left with nobody in charge.
              <span className="text-muted-foreground">{roleLabel(person.role)}, you</span>
            ) : removing === person.email ? (
              <span className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
                <span>Remove them? They are signed out at once.</span>
                <button type="button" className="font-medium text-destructive underline underline-offset-4" onClick={() => remove(person.email)}>
                  Remove {person.email}
                </button>
                <button type="button" className={quiet} onClick={() => setRemoving("")}>
                  Keep
                </button>
              </span>
            ) : (
              // The controls wrap as one group, so on a narrow page they
              // move under the email together and Remove is never left
              // alone on a line.
              <span className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
                <Select aria-label={`What ${person.email} can do`} className="w-auto" value={roleValue(person.role, roles)} onChange={(event) => setPersonRole(person.email, event.target.value)}>
                  <option value="user">can use DeepORG</option>
                  {roles.map((name) => (
                    <option key={name} value={name}>has the role {name}</option>
                  ))}
                  <option value="admin">is an admin</option>
                </Select>
                <button type="button" className={quiet} aria-label={`New password link for ${person.email}`} onClick={() => passwordLink(person.email)}>
                  New password link
                </button>
                <button type="button" className={quiet} aria-label={`Remove ${person.email}`} onClick={() => setRemoving(person.email)}>
                  Remove
                </button>
              </span>
            )}
          </li>
        ))}
        {invites.map((invite) => (
          <li key={`invite:${invite.email}`} className="flex flex-wrap items-baseline gap-x-4">
            <span>{invite.email}</span>
            <span className="text-muted-foreground">invited{invite.role && invite.role !== "user" ? ` as ${roleLabel(invite.role)}` : ""}, has not joined yet</span>
            <button type="button" className={quiet} onClick={() => withdraw(invite.email)}>
              Withdraw
            </button>
          </li>
        ))}
      </ul>

      <form className="mt-6 grid gap-4 sm:grid-cols-[minmax(0,1fr)_auto_auto] sm:items-end" onSubmit={invite}>
        <label className="grid gap-1.5 text-sm">
          <span className="font-medium">Invite a teammate</span>
          <Input type="email" value={email} onChange={(event) => setEmail(event.target.value)} placeholder="name@company.com" autoComplete="off" />
        </label>
        <label className="grid gap-1.5 text-sm">
          <span className="font-medium">They</span>
          <Select value={role} onChange={(event) => setRole(event.target.value)}>
            <option value="user">can use DeepORG</option>
            {roles.map((name) => (
              <option key={name} value={name}>have the role {name}</option>
            ))}
            <option value="admin">are an admin too</option>
          </Select>
        </label>
        <Button type="submit" variant="secondary" disabled={!email.trim() || pending}>
          {pending ? "Making the link…" : "Make an invite link"}
        </Button>
      </form>
      {error && <p role="alert" className="mt-3 text-sm text-destructive">{error}</p>}
      {made && (
        <div role="status" className="mt-5 grid gap-2 text-sm">
          {made.kind === "password" ? (
            <p>Send this link to {made.email}. It works once, for 24 hours. They choose a new password and are signed out everywhere else.</p>
          ) : (
            <p>Send this link to {made.email}. It works once, for a week. They choose their own password.</p>
          )}
          <div className="flex items-start gap-4">
            <code aria-label={made.kind === "password" ? "Password link" : "Invite link"} className="min-w-0 flex-1 select-all break-all font-mono text-[0.8125rem] leading-6">{made.link}</code>
            <button type="button" className={`shrink-0 ${quiet}`} onClick={copy}>
              {copied ? "Copied" : "Copy"}
            </button>
          </div>
        </div>
      )}
    </section>
  );
}

export default AdminSetup;
