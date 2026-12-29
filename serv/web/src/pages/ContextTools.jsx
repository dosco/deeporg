import React, { useState } from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

const eventFields = [
  ["name", "Event name", "text", 90], ["kind", "Category", "text", 60],
  ["date", "First date", "date"], ["through", "Last date", "date"],
  ["start", "Starts", "time"], ["finish", "Ends", "time"],
  ["zone", "Time zone", "text", 100], ["until", "Repeat through", "date"],
  ["note", "Note", "text", 240],
];

export function EventEditor({ events, change, scope }) {
  const set = (index, diff) => change(events.map((event, i) => i === index ? { ...event, ...diff } : event));
  return <div className="grid gap-3 text-sm">
    <h3 className="font-medium">Calendar events</h3>
    <p className="text-muted-foreground">Add gatherings, deadlines, shifts or observances. Leave both times blank for an all-day event. An earlier finish falls on the next day. Events use the {scope === "personal" ? "personal" : "reporting"} time zone unless you specify another.</p>
    {events.map((event, index) =>
      <fieldset key={index} className="grid gap-3 rounded-lg border p-4 sm:grid-cols-2">
        <legend>Event {index + 1}</legend>
        <label className="grid gap-1">Repeat
          <Select value={event.repeat || ""} onChange={e => set(index, { repeat: e.target.value, through: "", until: "" })}>
            <option value="">Once</option>
            {["daily", "weekly", "monthly", "yearly"].map(key => <option key={key} value={key}>{key[0].toUpperCase() + key.slice(1)}</option>)}
          </Select>
        </label>
        {eventFields.filter(([key]) => key !== (event.repeat ? "through" : "until")).map(([key, title, type, count]) =>
          <label className="grid gap-1" key={key}>{title}
            <Input type={type} value={event[key] || ""} maxLength={count}
              placeholder={key === "zone" ? "e.g. Asia/Kolkata" : undefined}
              min={["through", "until"].includes(key) ? event.date : undefined}
              required={["name", "date"].includes(key) || (key === "start" && !!event.finish) || (key === "finish" && !!event.start)}
              onChange={e => set(index, { [key]: e.target.value })} />
          </label>)}
        <Button type="button" variant="ghost" onClick={() => change(events.filter((_, i) => i !== index))}>Remove event</Button>
      </fieldset>)}
    <Button type="button" variant="outline" className="justify-self-start" disabled={events.length >= 48} onClick={() => change([...events, {}])}>Add event</Button>
  </div>;
}

export function LegacyInventory({ identity, account }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");
  const client = useQueryClient();
  const url = "/api/v1/agent/context/legacy";
  const queryKey = ["legacy-context", identity];
  const { data, error } = useQuery({ queryKey, enabled: open, queryFn: () => fetchJSON(url, { account }), retry: false, staleTime: 0 });
  async function assign(item) {
    if (!window.confirm("Assign this private item to " + data.label + "? You can use it only under this label.")) return;
    setBusy(true);
    try {
      const response = await fetchJSON(url, { account, method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ id: item.id, revision: item.revision, access_revision: data.access_revision }) });
      client.setQueryData(queryKey, response);
      setMessage("Assigned to " + data.label + ".");
      await client.invalidateQueries({ queryKey: ["catalog-explorer", identity] });
    } catch (err) {
      setMessage(err.message);
      await client.invalidateQueries({ queryKey });
    } finally { setBusy(false); }
  }
  return <details className="rounded-lg border p-4 text-sm" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer font-medium">Unclassified private items</summary>
    <p className="my-3 text-muted-foreground">These items predate their label assignment. Agents on this label cannot use them. Assign only items you recognize. Uncertain items can stay here.</p>
    {open && (error ? <p role="alert">Inventory unavailable.</p> : !data ? <p>Loading…</p> : !data.items.length ? <p>No private items to classify.</p> :
      data.items.map(item => <div key={item.id} className="flex flex-wrap items-center justify-between gap-2 border-t py-3">
        <div><strong>{item.name || item.kind}</strong><p className="text-muted-foreground">{item.kind} · {item.created_at} · {item.id.slice(-8)}</p></div>
        <Button variant="outline" disabled={busy} onClick={() => assign(item)}>Assign to {data.label}</Button>
      </div>))}
    {message && <p role="status">{message}</p>}
  </details>;
}

const label = key => key.replaceAll("_", " ");
function Facts({ value }) {
  if (value == null || typeof value !== "object") return String(value ?? "");
  return <dl className="grid gap-1 border-l pl-3">{Object.entries(value).map(([key, v]) =>
    <div key={key}><dt className="text-xs capitalize text-muted-foreground">{label(key)}</dt><dd className="wrap-anywhere"><Facts value={v} /></dd></div>)}</dl>;
}
export function ContextInspector({ audit }) {
  if (!audit.context?.length && !audit.context_partial) return null;
  return <details className="rounded-lg border p-3">
    <summary className="cursor-pointer font-medium">Inspect run context</summary>
    {audit.context_partial && <p className="mt-2">Some details are unavailable for this run.</p>}
    {audit.context?.map((entry, index) => <section key={index} className="mt-3 grid gap-2 border-t pt-3">
      <strong>{entry.agent === "lead" ? "Lead" : "Worker"} {entry.delegate != null && "#" + entry.delegate} · {entry.role}</strong>
      {entry.sources && <p>Source grants · {Object.entries(entry.sources).map(([k, write]) => k + (write ? " (read and write)" : " (read)")).join(", ") || "None"}</p>}
      {entry.definitions?.length > 0 && <p>Matched definitions · {entry.definitions.join(", ")}</p>}
      <details><summary className="cursor-pointer">Settings and profile</summary><Facts value={entry.facts} /></details>
      <details><summary className="cursor-pointer">Where settings came from</summary><Facts value={entry.origins} /></details>
      <details><summary className="cursor-pointer">Revisions</summary><Facts value={entry.revisions} /></details>
    </section>)}
  </details>;
}
