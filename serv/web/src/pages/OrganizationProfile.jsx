import React from "react";
import { Panel } from "@/components/ui";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

function EntryList({ field, entries, change }) {
  const update = (index, patch) => change(entries.map((entry, i) => i === index ? { ...entry, ...patch } : entry));
  return <details className="border-t py-3">
    <summary className="cursor-pointer font-medium">{field.label} ({entries.length})</summary>
    <p className="mt-1 text-muted-foreground">{field.hint}</p>
    {entries.map((entry, i) => <fieldset className="my-3 grid gap-2 rounded-md border p-3" key={i}>
      <legend className="px-1">{field.label} · {i + 1}</legend>
      <label className="grid gap-1">Name
        <Input required maxLength={80} value={entry.name} onChange={e => update(i, { name: e.target.value })} />
      </label>
      <label className="grid gap-1">Description
        <Textarea required rows={2} maxLength={320} value={entry.description} onChange={e => update(i, { description: e.target.value })} />
      </label>
      <Button type="button" variant="outline" className="justify-self-start" onClick={() => change(entries.filter((_, n) => i !== n))}>Remove entry</Button>
    </fieldset>)}
    <Button type="button" variant="outline" className="mt-2" disabled={entries.length >= field.limit}
      onClick={() => change([...entries, { name: "", description: "" }])}>Add entry</Button>
  </details>;
}

export function ProfileEditor({ data, save, close, scope, title }) {
  // Keep the base revision with the draft even if another editor saves.
  const [draft, setDraft] = React.useState(data.layers[scope]);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const setValue = (key, value) => setDraft({ ...draft, values: { ...draft.values, [key]: value } });
  async function submit(e) {
    e.preventDefault();
    const values = {};
    const sections = {};
    for (const [key, value] of Object.entries(draft.values)) {
      if (key === "name" && data.account_name) continue;
      if (value.trim()) values[key] = value.trim();
    }
    for (const [key, entries] of Object.entries(draft.sections || {})) {
      if (entries.length) sections[key] = entries.map(({ name, description }) => ({ name: name.trim(), description: description.trim() }));
    }
    setBusy(true);
    setError("");
    try {
      await save({ scope, revision: draft.revision, values, sections });
      close();
    } catch (err) {
      setError(err.message);
      setBusy(false);
    }
  }
  return <form onSubmit={submit} className="mt-4" onInvalid={event => {
    const group = event.target.closest("details");
    if (group) group.open = true;
  }}>
    <fieldset disabled={busy} className="grid gap-4 sm:grid-cols-2">
      {data.organization_fields.filter(f => !f.section && (scope === "organization" || f.key !== "name")).map(field => {
        const key = field.key;
        const Control = key === "description" ? Textarea : Input;
        const locked = key === "name" && !!data.account_name;
        return <div className={key === "description" ? "sm:col-span-2" : ""} key={key}>
          <label className="grid gap-1">
            <span className="font-medium">{field.label}</span>
            <Control aria-label={field.label} disabled={locked} maxLength={field.limit} value={draft.values[key] || ""}
              onChange={event => setValue(key, event.target.value)} />
            <span className="text-xs text-muted-foreground">{locked ? "From the selected account." : field.hint}</span>
          </label>
          {key === "description" && data.account_description && !draft.values.description &&
            <Button type="button" className="mt-2" variant="outline" onClick={() => setValue(key, data.account_description)}>Copy account description for review</Button>}
        </div>;
      })}
    </fieldset>
    <fieldset disabled={busy} className="mt-5">
      <legend className="font-medium">Available on request</legend>
      <p className="mb-3 text-muted-foreground">Agents can look up a section when a question calls for it.</p>
      {data.organization_fields.filter(f => f.section).map(f =>
        <EntryList key={f.key} field={f} entries={draft.sections?.[f.key] || []}
          change={entries => setDraft({ ...draft, sections: { ...draft.sections, [f.key]: entries } })} />)}
    </fieldset>
    {error && <p role="alert" className="mt-2 text-destructive">{error}</p>}
    <div className="mt-4 flex flex-wrap gap-2">
      <Button type="submit" disabled={busy}>{busy ? "Saving…" : "Save " + title.toLowerCase()}</Button>
      <Button type="button" variant="outline" disabled={busy} onClick={close}>Cancel</Button>
    </div>
  </form>;
}

export default function OrganizationProfile({ data, save, scope = "organization" }) {
  const [editing, setEditing] = React.useState(false);
  const editable = data.editable.includes(scope);
  const restricted = scope === "label_profile";
  const title = restricted ? "Label profile" : "Organization profile";
  const { values, sections, revision } = data.layers[scope];
  const summary = data.organization_fields.filter(f => !f.section && values[f.key]);
  const lists = data.organization_fields.filter(f => f.section && sections?.[f.key]?.length);
  return <Panel title={title}>
    <div className="break-words text-sm">
      <p className="text-muted-foreground">{restricted
        ? "Only " + data.access_label.name + " members and account administrators can read these details. Matching fields and entry names override the shared profile for this label."
        : "Everyone in this account can read the profile. Agents receive the summary and matching entries in chats and scheduled runs."}</p>
      {editing && editable ? <ProfileEditor scope={scope} title={title} data={data} save={save} close={() => setEditing(false)} /> : <>
        {summary.length + lists.length === 0 && <p className="mt-4">{restricted ? "This label inherits the shared profile." : "No organization details yet."}</p>}
        <dl className="my-4 grid gap-3 sm:grid-cols-2">
          {summary.map(f => <div key={f.key} className={f.key === "description" ? "sm:col-span-2" : ""}>
            <dt className="text-xs text-muted-foreground">{f.label}</dt>
            <dd className="whitespace-pre-wrap">{values[f.key]}</dd>
          </div>)}
        </dl>
        {lists.map(f => <details className="border-t py-3" key={f.key}>
          <summary className="cursor-pointer font-medium">{f.label} ({sections[f.key].length})</summary>
          <dl>{sections[f.key].map(entry => <div key={entry.name} className="mt-2 pl-4">
            <dt className="font-medium">{entry.name}</dt>
            <dd className="whitespace-pre-wrap text-muted-foreground">{entry.description}</dd>
          </div>)}</dl>
        </details>)}
        <div className="mt-3 flex flex-wrap items-center gap-3">
          {editable && <Button variant="outline" onClick={() => setEditing(true)}>Edit {title.toLowerCase()}</Button>}
          {revision > 0 && <span className="text-xs text-muted-foreground">Revision {revision}</span>}
        </div>
      </>}
    </div>
  </Panel>;
}
