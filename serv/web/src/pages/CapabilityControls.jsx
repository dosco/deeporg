import React from "react";
import { SearchField } from "@/components/ui";
import { useQuery } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { healthLabels, invalidToolNames } from "./extensionAccess";

const modes = {
  open: ["Personal servers allowed", "Users can add a server, connect and recommend it for their account."],
  managed: ["Approved servers only", "Users can propose a server. They can only connect to servers approved by an admin."],
  shared: ["Shared connections only", "Only admin connections work. Personal servers and individual sign-ins are disabled."],
};

export function ServerPolicy({ defaults, setup, send }) {
  const current = defaults?.personal_mode || "open";
  const [mode, setMode] = React.useState(current);
  if (!setup) return current === "open" ? null : <p className="rounded-lg bg-muted p-3"><strong>{modes[current][0]}</strong> · {modes[current][1]}</p>;
  return <details className="rounded-xl border border-border p-3">
    <summary className="cursor-pointer font-medium">Server policy · {modes[current][0]}</summary>
    <fieldset className="mt-4 grid gap-3">
      <legend className="mb-2 font-medium">Which MCP servers can people use across all accounts?</legend>
      {Object.entries(modes).map(([value, [title, description]]) => <label key={value} className="flex items-start gap-2">
        <Input className="mt-1" type="radio" name="server-policy" checked={mode === value} onChange={() => setMode(value)} />
        <span>{title}<span className="block text-muted-foreground">{description}</span></span>
      </label>)}
      {mode !== current && <p className="text-warning">This changes access across all accounts immediately. Saved connections can become available again if you relax the policy.</p>}
      <Button size="sm" disabled={current === mode} onClick={() => send({ action: "personal_policy", rule_version: defaults?.version, personal_mode: mode })}>Save server policy</Button>
    </fieldset>
  </details>;
}

function usePage(setup, query) {
  const identity = useOperatorIdentity();
  const path = setup ? "/api/v1/setup/extensions" : "/api/v1/agent/profiles/extensions";
  const url = path + "?" + new URLSearchParams(query);
  return useQuery({ queryKey: ["lead-extensions", operatorIdentityKey(identity), url], staleTime: 0, retry: false,
    queryFn: () => fetchJSON(url, { account: setup ? "" : identity.accountId }) });
}

function Pages({ cursors, setCursors, next }) {
  return <div className="flex flex-wrap justify-between gap-2">
    {!!cursors.length && <Button variant="outline" size="sm" onClick={() => setCursors(cursors.slice(0, -1))}>Previous page</Button>}
    {next && <Button variant="outline" size="sm" onClick={() => setCursors([...cursors, next])}>Next page</Button>}
  </div>;
}

function Confirm({ text, label, onConfirm }) {
  const [active, setActive] = React.useState(false);
  if (!active) return <Button size="sm" variant="outline" onClick={() => setActive(true)}>{label}</Button>;
  return <div className="grid gap-2">
    <p>{text}</p>
    <div className="flex flex-wrap gap-2">
      <Button variant="destructive" size="sm" onClick={() => { setActive(false); onConfirm(); }}>Confirm {label.toLowerCase()}</Button>
      <Button size="sm" variant="ghost" onClick={() => setActive(false)}>Cancel</Button>
    </div>
  </div>;
}

function Grants({ item, setup, act }) {
  const [cursors, setCursors] = React.useState([]);
  const query = usePage(setup, { view: "connections", id: item.id, after: cursors.at(-1) || "" });
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p>Loading connections…</p>;
  const { connections = [], next } = query.data;
  const scope = setup ? "all accounts" : "this account";
  return <div className="grid gap-3 pt-2">
    <p className="text-muted-foreground">Revoking removes access in DeepORG. Provider consent is separate. Anyone still eligible can reconnect.</p>
    {!connections.length && <p>No saved connections on this page.</p>}
    {connections.map((row) => {
      const name = item.credential_scope === "installation" ? "Shared across all accounts" : [row.member && "Membership " + row.member, row.account && "Account " + row.account].filter(Boolean).join(" · ") || "Connection " + row.owner.slice(-8);
      return <div className="flex flex-wrap items-center justify-between gap-2" key={row.owner}>
        <span className="break-all">{name}</span>
        <Confirm label="Revoke" text={"Remove " + item.name + " access for " + name + "?"}
          onConfirm={() => act("revoke", { owner: row.owner, stamp: row.stamp })} />
      </div>;
    })}
    <Pages {...{ cursors, setCursors, next }} />
    <Confirm label="Revoke all" text={"Clear every saved connection to " + item.name + " in " + scope + "? Everyone affected must reconnect."}
      onConfirm={() => act("revoke_all", { rule_version: item.rule?.version })} />
  </div>;
}

function ToolPolicy({ item, setup, act }) {
  const rule = item.rule || {};
  const [limited, setLimited] = React.useState(Boolean(rule.limited));
  const [text, setText] = React.useState((rule.allowed || []).join("\n"));
  const names = [...new Set(text.split(/[\s,]+/).filter(Boolean))];
  const inherited = item.inherited?.limited ? item.inherited.allowed || [] : null;
  const invalid = limited && invalidToolNames(names, inherited);
  const choices = inherited || item.available || [];
  const changed = limited !== Boolean(rule.limited) || (limited && JSON.stringify([...names].sort()) !== JSON.stringify(rule.allowed || []));
  return <details>
    <summary className="cursor-pointer font-medium">Tool permissions · {rule.limited ? (rule.allowed?.length || 0) + " allowed" : inherited ? "Inherited" : "All eligible tools"}</summary>
    <div className="mt-3 grid gap-3">
      <p className="text-muted-foreground">This sets the limit for {setup ? "all accounts" : "this account"}. Whoever connects still chooses tools within it.</p>
      {inherited && <p className="break-words">Setup permits {inherited.length ? inherited.join(", ") : "no tools"}.</p>}
      <label className="flex items-center gap-2"><Input type="checkbox" checked={limited} onChange={(e) => setLimited(e.target.checked)} />Allow only listed tools</label>
      {limited && <>
        {choices.length > 0 && <div className="grid max-h-40 gap-2 overflow-auto">
          {choices.map((tool) => <label className="flex items-center gap-2 break-all" key={tool}>
            <Input type="checkbox" checked={names.includes(tool)} onChange={() => setText((names.includes(tool) ? names.filter((n) => n !== tool) : [...names, tool]).join("\n"))} />{tool}{item.write_tools?.includes(tool) && <span className="text-xs text-warning">Write · approval required</span>}
          </label>)}
        </div>}
        <label>Allowed tool names<Textarea rows={3} value={text} onChange={(e) => setText(e.target.value)} placeholder="One exact MCP tool name per line" /></label>
        {invalid && <p role="alert">Use up to 100 valid tool names within the setup policy.</p>}
        {!names.length && <p className="text-warning">An empty list blocks every tool.</p>}
      </>}
      {changed && <p>Saved selections stay in place. Changing the limit can immediately block or restore selected tools.</p>}
      <Button size="sm" variant="outline" disabled={invalid || !changed} onClick={() => act("tool_policy", { limited, tools: limited ? names : [], rule_version: rule.version })}>Save tool permissions</Button>
    </div>
  </details>;
}

export function CapabilityControls({ item, setup, act }) {
  const [grants, setGrants] = React.useState(false);
  if (!item.can_govern) return null;
  const scope = setup ? "all accounts" : "this account";
  const paused = item.rule?.suspended;
  return <section className="grid gap-3 border-t border-border pt-3">
    <h4 className="font-semibold">Controls for {scope}</h4>
    {item.kind === "mcp" && <>
      <ToolPolicy {...{ item, setup, act }} />
      {(setup || item.credential_scope !== "installation") && <details onToggle={(e) => setGrants(e.currentTarget.open)}>
        <summary className="cursor-pointer font-medium">Manage saved connections</summary>
        {grants && <Grants {...{ item, setup, act }} />}
      </details>}
    </>}
    {!item.inherited?.suspended && <div>
      <Confirm label={paused ? "Resume" : "Suspend"} text={(paused ? "Restore " : "Pause ") + item.name + " for " + scope + "? Saved settings and connections stay in place."}
        onConfirm={() => act(paused ? "resume" : "suspend", { rule_version: item.rule?.version })} />
    </div>}
  </section>;
}

function when(at) { return new Date(at).toLocaleString(); }

export function Health({ item, act }) {
  const health = item.health;
  if (!health) return null;
  return <div className="grid gap-1 rounded-lg bg-muted p-3">
    <p className="font-medium">{healthLabels[health.status] || "Unknown"}</p>
    {["sign_in", "tools_changed"].includes(health.status) && <p>Reconnect to review the tools.</p>}
    {health.checked && <p>Last checked {when(health.checked)}</p>}
    {health.last_success && <p>Last successful use {when(health.last_success)}</p>}
    <p className="text-muted-foreground">A check contacts the server to list tools without running them.</p>
    <Button className="mt-1 justify-self-start" size="sm" variant="outline" onClick={() => act("check")}>Check connection</Button>
  </div>;
}

const actions = { create: "Added", suspend: "Suspended", resume: "Resumed", check: "Connection check", select: "Tool selection", call: "Tool call", write: "Approved write",
  publish: "Approved", recommend: "Recommended", withdraw: "Withdrawn", decline: "Declined", exchange: "Signed in", connect: "Connected",
  disconnect: "Disconnected", retarget: "Settings changed", delete: "Removed", tool_policy: "Tool permissions", personal_policy: "Server policy",
  revoke: "Connection revoked", revoke_all: "All connections revoked" };

export function CapabilityActivity({ setup, items, admin, bots = [] }) {
  const [cursors, setCursors] = React.useState([]);
  const [filter, setFilter] = React.useState("");
  const query = usePage(setup, { view: "activity", before: cursors.at(-1) || "" });
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p>Loading activity…</p>;
  const { events, next } = query.data;
  const rows = events.map((event) => {
    const name = items.find((item) => item.id === event.id)?.name || (event.id === "personal_connectors" ? "Installation" : "Capability " + event.id.slice(-6));
    const bot = event.bot ? bots.find((b) => b.id === event.bot)?.name || "Bot " + event.bot : ["call", "write"].includes(event.action) && !setup ? "Primary bot" : "";
    const title = [name, actions[event.action], event.tool].filter(Boolean).join(" · ");
    const info = [event.account && setup && "Account " + event.account, event.actor && (admin || setup) && "Member " + event.actor, bot,
      event.outcome === "saved" ? "" : ["call", "write"].includes(event.action) && event.outcome === "healthy" ? "Succeeded" : healthLabels[event.outcome], event.elapsed_ms && event.elapsed_ms + " ms"].filter(Boolean).join(" · ");
    return { title, info, at: when(event.at) };
  }).filter(({ title, info }) => (title + " " + info).toLowerCase().includes(filter.trim().toLowerCase()));
  return <div className="grid min-w-0 gap-3">
    <p>{setup ? "Installation capabilities across accounts. Member and bot details stay in their accounts." : admin ? "Shared capabilities in this account and your own activity." : "Your activity in this account."} Arguments, results and credentials stay private.</p>
    <SearchField aria-label="Filter activity on this page" placeholder="Filter this page by capability, tool or outcome" value={filter} onChange={(e) => setFilter(e.target.value)} />
    {!rows.length && <p>No visible activity on this page.</p>}
    <ul>{rows.map(({ title, info, at }, i) => <li key={i} className="space-y-1 break-words border-b border-border py-3">
      <p className="font-medium">{title}</p>{info && <p>{info}</p>}<p className="text-xs text-muted-foreground">{at}</p>
    </li>)}</ul>
    <Pages {...{ cursors, setCursors, next }} />
  </div>;
}
