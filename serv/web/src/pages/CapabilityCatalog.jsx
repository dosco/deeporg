import React from "react";
import { Link } from "@/app/router";
import { SearchField } from "@/components/ui";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { capabilityTitle, kindName, scopes } from "./extensionAccess";
import { BlueprintImport, useBlueprintLibrary } from "./BlueprintFiles";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { DispatchCheck, TicketEscalation } from "./BlueprintProtocol";
import { BlueprintExchange, useExchangeDirectory } from "./BlueprintExchange";
import StandingBlueprint, { revenueWorkflow, standingTemplates } from "./StandingBlueprint";
import BlueprintReport from "./BlueprintReport";

export function CapabilityCatalog({ catalog: templates, blueprints = [], workflows = [], revenue = false, protocols = false, actions = false, privateLibrary = false, bots, skills, installed, defaults, editable, choose }) {
  const [filter, setFilter] = React.useState("");
  const [type, setType] = React.useState("");
  const identity = useOperatorIdentity();
  const library = useBlueprintLibrary(privateLibrary);
  const local = privateLibrary ? library.data : null;
  const drafts = local?.drafts || [];
  const exchange = useExchangeDirectory(privateLibrary);
  const directory = privateLibrary ? exchange.data : null;
  const monitorTypes = revenue && !workflows.includes(revenueWorkflow) ? [revenueWorkflow, ...workflows] : workflows;
  const catalog = [
    ...monitorTypes.filter(id => Object.hasOwn(standingTemplates, id)).map(id => ({
      kind: "blueprint", workflow: id, name: standingTemplates[id].title, description: standingTemplates[id].description,
    })),
    ...(actions ? [{ kind: "blueprint", escalation: true, name: "Ticket escalation", description: "Propose a priority and status change for a ticket" }] : []),
    ...(protocols ? [{ kind: "blueprint", protocol: true, name: "Dispatch checks", description: "Shipping Finance warehouse payment packing" }] : []),
    ...[...drafts.map(draft => ({ blueprint: draft.blueprint, draft })), ...blueprints.map(blueprint => ({ blueprint }))]
      .map(item => ({ ...item, kind: "blueprint", name: item.blueprint.name.replaceAll("-", " ").replace(/^./, c => c.toUpperCase()),
        description: "Check a published count of " + item.blueprint.metric.id.replaceAll("-", " ") +
          (item.blueprint.metric.window === "before" ? " before a date you choose." : ".") })),
    ...templates,
  ];
  const results = catalog.filter((item) => (!type || item.kind === type) &&
    [capabilityTitle(item), item.description, item.url, kindName(item)].join(" ").toLowerCase().includes(filter.trim().toLowerCase()));
  return <section className="grid min-w-0 gap-3" aria-label="Capability catalog">
    <p>Start with a template. Review its contents, audience and bots before saving. Connections are set up separately.</p>
    {privateLibrary && <Link to="/user/blueprints" className="justify-self-start underline underline-offset-4">Open Blueprint library</Link>}
    {privateLibrary && library.error && <p role="alert">{library.error.message}</p>}
    {privateLibrary && exchange.error && <p role="alert">Exchange notices unavailable. Refresh the catalog to check for withdrawals.</p>}
    {directory && (!type || type === "blueprint") && <BlueprintExchange directory={directory} drafts={drafts} canSave={local?.can_save} key={"exchange-" + operatorIdentityKey(identity)} />}
    {local?.can_save && (!type || type === "blueprint") && <BlueprintImport drafts={drafts} key={operatorIdentityKey(identity)} />}
    <div className="flex flex-wrap gap-2">
      <SearchField className="flex-1" aria-label="Search catalog" placeholder="Search bots, tools, skills and services" value={filter} onChange={(e) => setFilter(e.target.value)} />
      <Select aria-label="Filter by type" value={type} onChange={(e) => setType(e.target.value)}>
        <option value="">All types</option>
        {[...new Set(catalog.map((c) => c.kind))].map((kind) => <option key={kind} value={kind}>{kindName({ kind })}</option>)}
      </Select>
    </div>
    {!results.length && <p>No matching templates.</p>}
    {results.map((item) => {
      if (item.workflow) return <StandingBlueprint key={item.workflow + operatorIdentityKey(identity)} workflow={item.workflow} bots={bots} skills={skills} />;
      if (item.escalation) return <TicketEscalation key={"ticket-" + operatorIdentityKey(identity)} bots={bots} skills={skills} />;
      if (item.protocol) return <DispatchCheck key={"dispatch-" + operatorIdentityKey(identity)} bots={bots} skills={skills} />;
      if (item.blueprint) return <BlueprintReport library={local} directory={directory} key={JSON.stringify([operatorIdentityKey(identity), item.blueprint.name, item.draft?.digest, item.draft?.epoch])} item={item} bots={bots} skills={skills} />;
      const existing = installed.find((v) => !v.inactive && v.kind === item.kind && (v.name === item.name || (item.url && v.url === item.url)));
      const blocked = item.kind === "mcp" && defaults?.personal_mode === "shared" && editable.length === 1 && editable[0] === "personal";
      const locked = existing && (existing.scope === "installation" || (existing.scope === "account" && !editable.includes("installation")));
      return <article key={item.kind + item.name} aria-label={capabilityTitle(item)} className="grid min-w-0 gap-2 rounded-xl border border-border p-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h3 className="text-base font-semibold">{capabilityTitle(item)}</h3>
          <span className="text-xs text-muted-foreground">{kindName(item)}</span>
        </div>
        <p>{item.description}</p>
        {item.url && <p className="break-all text-xs text-muted-foreground">OAuth · {item.url}</p>}
        {existing && <p className="text-muted-foreground">{scopes[existing.scope]} · Already in your library</p>}
        {blocked ? <p>Only an admin can add this server.</p> : !locked && (!existing || editable.length > 1) &&
          <Button size="sm" className="justify-self-start" variant="outline" onClick={() => choose(item)}>Review template</Button>}
      </article>;
    })}
  </section>;
}

export function KnowledgeInput() {
  const [value, setValue] = React.useState("");
  const [error, setError] = React.useState("");
  async function importFile(event) {
    const file = event.target.files?.[0];
    if (!file) return;
    setError("");
    if (file.size > 8192 || !/\.(txt|md|markdown)$/i.test(file.name)) {
      setError("Choose a text or Markdown file up to 8 KB.");
      return;
    }
    try { setValue(await file.text()); } catch { setError("This file could not be read."); }
  }
  const tooLong = new TextEncoder().encode(value).length > 8192;
  return <>
    <p>Paste reference material or import a text or Markdown file. Bots receive this saved copy on each matching turn. Changes to the original file do not sync.</p>
    <label>Import reference text<Input type="file" accept=".txt,.md,.markdown" onChange={importFile} /></label>
    <label>Reference material<Textarea name="content" rows={7} required value={value} onChange={(e) => setValue(e.target.value)}
      ref={(node) => { node?.setCustomValidity(tooLong ? "Limit reference material to 8 KB." : ""); }} /></label>
    {(tooLong || error) && <p role="alert">{tooLong ? "Limit reference material to 8 KB." : error}</p>}
  </>;
}
