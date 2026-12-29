import React from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { DataErrorState, LoadingState, PageHeader, Panel } from "@/components/ui";
import { fetchJSON } from "@/services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";

import { EventEditor, LegacyInventory } from "./ContextTools";
import GuidedSetup from "./GuidedSetup";
import OrganizationProfile from "./OrganizationProfile";

const tips = {
  zone: "Use a time zone such as America/New_York.",
  currency_target: "Use a currency code such as USD. This does not convert source amounts.",
  locale: "For example, en-US or fr-CA.",
  workdays: "Enter full weekday names separated by commas.",
  holidays: "Enter dates as YYYY-MM-DD separated by commas.",
};
const labels = { label: "Label settings", label_profile: "Label profile", organization: "Organization profile", personal: "My preferences", account: "Account settings", installation: "Installation defaults" };
const emptyMeasure = { database: "", schema: "", table: "", column: "", unit: "", scale: 0, currency: "", currency_column: "" };

function MeasureEditor({ rows, change }) {
  return <section className="grid gap-3">
    <h3 className="font-medium">Source measures</h3>
    <p className="text-sm text-muted-foreground">Describe a numeric field using its catalog names. For money, specify a fixed currency or a column that holds the code. A scale of 2 means 100 stored units per major unit.</p>
    {rows.map((row, index) => <fieldset key={index} className="grid gap-3 rounded-lg border p-4 sm:grid-cols-2">
      <legend className="px-1 text-sm font-medium">Measure {index + 1}</legend>
      {Object.keys(emptyMeasure).map(key => <label className="grid gap-1 text-sm" key={key}>
        {key === "currency_column" ? "Currency column" : key === "currency" ? "Fixed currency" : key[0].toUpperCase() + key.slice(1)}
        <Input type={key === "scale" ? "number" : "text"} value={row[key] ?? ""}
          required={!["schema", "currency", "currency_column"].includes(key)}
          min={key === "scale" ? 0 : undefined} max={key === "scale" ? 9 : undefined}
          disabled={!!((key === "currency_column" && row.currency) || (key === "currency" && row.currency_column))}
          onChange={event => change(rows.map((item, i) => i === index ? { ...item, [key]: key === "scale" ? Number(event.target.value) : event.target.value } : item))} />
      </label>)}
      <Button type="button" variant="ghost" onClick={() => change(rows.filter((_, i) => i !== index))}>Remove measure</Button>
    </fieldset>)}
    <Button type="button" variant="secondary" className="justify-self-start" onClick={() => change([...rows, { ...emptyMeasure }])}>Add measure</Button>
  </section>;
}

function inherited(data, scope, field) {
  const parents = scope === "personal" ? ["label", "account", "installation"] : scope === "label" ? ["account", "installation"] : scope === "account" ? ["installation"] : [];
  for (const parent of parents) {
    const value = data.layers[parent]?.values?.[field.key];
    if (value) return value + " · " + parent;
  }
  return field.default ? field.default + " · default" : "Unspecified";
}

export function ContextForm({ data, scope, save }) {
  const layer = data.layers[scope];
  const [values, setValues] = React.useState(layer.values || {});
  const [events, setEvents] = React.useState(layer.events || []);
  const [measures, setMeasures] = React.useState(layer.measures || []);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const fields = data.fields.filter(field => scope !== "personal" || field.personal);
  async function submit(event) {
    event.preventDefault();
    setBusy(true);
    setError("");
    const cleaned = {};
    for (const [key, raw] of Object.entries(values)) {
      const value = raw.trim().replace(/\s*,\s*/g, ",");
      if (value) cleaned[key] = value;
    }
    try {
      await save({ scope, revision: layer.revision, values: cleaned, ...(layer.events || events.length ? { events } : {}), ...(scope === "installation" ? { measures } : {}) });
    } catch (err) { setError(err.message); }
    finally { setBusy(false); }
  }
  return <Panel title={labels[scope]}>
    <form className="grid gap-5" onSubmit={submit}>
      <p className="text-sm text-muted-foreground">{scope === "personal" ? "These settings apply to you in this account. Shared reports keep the reporting calendar." : "These settings apply to everyone in this " + scope + "."} Clear a field to inherit the value shown below it.</p>
      <fieldset disabled={busy} className="grid items-start gap-4 sm:grid-cols-2">
        {fields.map(field => {
          const key = field.key;
          const props = { value: values[key] || "", onChange: event => setValues({ ...values, [key]: event.target.value }), "aria-label": field.label };
          return <label key={key} className="grid min-w-0 gap-1.5 text-sm">
            <span className="font-medium">{field.label}</span>
            {field.options ? <Select {...props}>
              <option value="">Inherit</option>
              {field.options.map(value => <option key={value}>{value}</option>)}
            </Select> : <Input {...props} placeholder={field.key === "zone" ? "America/New_York" : "Inherit"} />}
            <span className="break-words text-xs text-muted-foreground">{inherited(data, scope, field)}</span>
            {tips[key] && <span className="text-xs text-muted-foreground">{tips[key]}</span>}
          </label>;
        })}
      </fieldset>
      <EventEditor events={events} change={setEvents} scope={scope} />
      {scope === "installation" && <MeasureEditor rows={measures} change={setMeasures} />}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <Button type="submit" disabled={busy} className="justify-self-start">{busy ? "Saving…" : "Save " + labels[scope].toLowerCase()}</Button>
    </form>
  </Panel>;
}

function LabelSettings({ identity, id, onSaved }) {
  const client = useQueryClient();
  const url = "/api/v1/agent/context?label_id=" + encodeURIComponent(id);
  const queryKey = ["operating-context", identity, url];
  const { data, error, isLoading } = useQuery({ queryKey, queryFn: () => fetchJSON(url), staleTime: 0, retry: false });
  if (isLoading) return <LoadingState />;
  if (error || data?.access_label?.id !== id) return <DataErrorState error={error} unavailableMessage="Label settings are unavailable." />;
  async function save(edit) {
    const response = await fetchJSON(url, { method: "PATCH", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ...edit, access_revision: data.access_revision }) });
    client.setQueryData(queryKey, response);
    onSaved(data.access_label.name + " changes saved. New runs will use this revision.");
    await client.invalidateQueries({ queryKey: ["operating-context", identity, "/api/v1/agent/context"] });
    await client.invalidateQueries({ queryKey: ["routine-setup-options"] });
  }
  return <>
    <OrganizationProfile data={data} scope="label_profile" save={save} />
    <ContextForm key={data.layers.label.revision} scope="label" data={data} save={save} />
  </>;
}

function LabelManager({ data, identity }) {
  const [selected, setSelected] = React.useState("");
  const [notice, setNotice] = React.useState("");
  const label = data.labels.find(item => item.id === selected);
  return <>
    <Panel title="Access label overrides">
      <label className="grid gap-2 text-sm">
        <span>Choose an access label to edit</span>
        <Select value={selected} onChange={event => { setNotice(""); setSelected(event.target.value); }}>
          <option value="">Select a label</option>
          {data.labels.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </Select>
      </label>
      {label?.description && <p className="mt-2 text-sm text-muted-foreground">{label.description}</p>}
      <p className="mt-2 text-sm text-muted-foreground">Editing a label leaves your own access unchanged. Manage assignments in Account access and teams.</p>
      {notice && <p className="mt-2 text-sm" role="status">{notice}</p>}
    </Panel>
    {label && <LabelSettings key={label.id} identity={identity} id={label.id} onSaved={setNotice} />}
  </>;
}

export default function OperatingContext({ setup = false }) {
  const [notice, setNotice] = React.useState("");
  const operator = useOperatorIdentity();
  const identity = operatorIdentityKey(operator);
  const client = useQueryClient();
  const url = setup ? "/api/v1/setup/context" : "/api/v1/agent/context";
  const queryKey = ["operating-context", identity, url];
  const { data, error, isLoading } = useQuery({ queryKey, queryFn: () => fetchJSON(url), staleTime: 0, retry: false });
  async function save(edit) {
    setNotice("");
    const response = await fetchJSON(url, { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify(edit) });
    client.setQueryData(queryKey, response);
    setNotice(labels[edit.scope] + " saved. New runs will use these settings.");
    if (edit.scope !== "personal") await client.invalidateQueries({ queryKey: ["routine-setup-options"] });
    if (setup) await client.invalidateQueries({ queryKey: ["operating-context", identity, "/api/v1/agent/context"] });
  }
  if (isLoading) return <LoadingState />;
  if (error || !data) return <DataErrorState error={error} unavailableMessage="Context settings are unavailable." />;
  const { reporting, personal } = data.effective;
  return <div className="ui-stack max-w-3xl">
    {!setup && <>
      <PageHeader title="Operating context" description="The organization, clock, calendar and units DeepORG uses for your questions and reports." />
      {(data.access_label || data.editable.includes("organization")) && <GuidedSetup key={JSON.stringify([identity, data.access_revision, data.access_label?.id])} data={data} identity={identity} account={operator.accountId} />}
      <Panel title="Current settings">
        {data.access_label && <div className="mb-4 border-b pb-3 text-sm">
          <strong>Your access label · {data.access_label.name}</strong>
          {data.access_label.description && <p className="text-muted-foreground">{data.access_label.description}</p>}
          <p className="mt-1 text-muted-foreground">Label settings override the account defaults. Personal display preferences apply last.</p>
        </div>}
        <div className="grid gap-4 text-sm sm:grid-cols-2">
          {[[reporting, "Reporting"], [personal, "Personal"]].map(([clock, title]) => <div className="grid gap-1" key={title}>
            <strong>{title}</strong>
            <span>{clock.weekday}, {clock.date} · {clock.local.slice(11, 16)}</span>
            <span className="text-muted-foreground">{clock.zone} · {clock.locale}</span>
            <span className="text-muted-foreground">{clock.units} units</span>
          </div>)}
        </div>
        <p className="mt-4 border-t pt-3 text-sm">Weeks start on {reporting.week_start}. The fiscal year starts in {reporting.fiscal_start}. {reporting.currency_target ? "Reporting currency is " + reporting.currency_target + "." : "No reporting currency is set."}</p>
      </Panel>
    </>}
    {!setup && data.effective.calendar_events && <Panel title="Today’s events">
      {data.effective.calendar_events.today.map((event, i) => <div key={i} className="py-2 text-sm"><strong>{event.name}</strong> · {event.kind || event.scope} · {event.zone}<p>{event.note}</p></div>)}
      {!data.effective.calendar_events.today_count && <p>No events today.</p>}
    </Panel>}
    {!setup && data.access_label && <LegacyInventory key={identity} identity={identity} account={operator.accountId} />}
    {notice && <p role="status" className="text-sm">{notice}</p>}
    {!setup && data.organization_fields && data.layers.organization && <OrganizationProfile key={identity} data={data} save={save} />}
    {!setup && data.access_label && data.layers.label_profile && !data.editable.includes("label_profile") &&
      <OrganizationProfile key={identity + data.access_label.id} data={data} scope="label_profile" save={save} />}
    {!setup && data.labels?.length > 0 && <LabelManager key={identity} data={data} identity={identity} />}
    {data.editable.filter(scope => scope !== "organization").map(scope => <ContextForm key={identity + scope + data.layers[scope].revision} data={data} scope={scope} save={save} />)}
  </div>;
}
