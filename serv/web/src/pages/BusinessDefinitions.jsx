import React, { useState } from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "@/services/graphql";

const endpoint = "/api/v1/agent/definitions";
const fields = [
  ["name", "Name", 80],
  ["meaning", "What does it mean?", 480],
  ["grain", "What does one row represent?", 160],
  ["unit", "Unit", 50],
  ["interpretation", "How should people interpret this?", 320],
  ["formula", "Calculation", 300],
];
const titles = { review: "Approve for publication", publish: "Publish", reject: "Reject", withdraw: "Withdraw", retire: "Retire", check: "Calculate now" };
const cardName = item => [item.database_name, item.table_name, item.column_name].filter(Boolean).join(" · ");

function Proposal({ card, cards, teams, draft, submit, cancel, busy, stale }) {
  return <form className="grid gap-3 rounded-lg border p-4" onSubmit={event => {
    event.preventDefault();
    if (busy || stale) return;
    const { team, ...values } = Object.fromEntries(new FormData(event.currentTarget));
    const entry = { card_id: card.id };
    for (const [field, value] of Object.entries(values)) {
      if (value.trim()) entry[field] = value.trim();
    }
    submit(card.id, { action: "propose", team, entry, ...draft.base });
  }}>
    <label>Review team
      <Select name="team" defaultValue={draft.team} required>
        {Object.entries(teams).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </Select>
    </label>
    {fields.map(([key, title, max]) => <label key={key} className="grid gap-1">
      {title}{key !== "name" && key !== "meaning" && <span className="sr-only"> (optional)</span>}
      <Input name={key} defaultValue={draft.entry?.[key]} required={key === "name" || key === "meaning"} maxLength={max} />
    </label>)}
    <p className="text-muted-foreground">Only the name and meaning are required. For a calculation, try <code>count {card.table_name}</code> or <code>sum {card.column_name || "amount"} on {card.table_name} where status = paid</code>. The database checks the result. Source settings control currency and scale.</p>
    <label>Related table or column
      <Select name="related_card" defaultValue={draft.entry?.related_card}>
        <option value="">None</option>
        {cards.filter(c => ["table", "column"].includes(c.kind) && c.id !== card.id).map(c =>
          <option key={c.id} value={c.id}>{cardName(c)}</option>)}
      </Select>
    </label>
    <div className="flex flex-wrap gap-2">
      <Button disabled={busy || stale}>Send for review</Button>
      <Button type="button" variant="ghost" disabled={busy} onClick={cancel}>Cancel</Button>
    </div>
  </form>;
}

export default function BusinessDefinitions({ card, cards, identity, account }) {
  const client = useQueryClient();
  const [draft, setDraft] = useState(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [notice, setNotice] = useState("");
  const url = id => id ? endpoint + "?card_id=" + encodeURIComponent(id) : endpoint;
  const prefix = ["business-definitions", identity];
  const { data, error, isLoading } = useQuery({
    queryKey: [...prefix, card?.id || ""], queryFn: () => fetchJSON(url(card?.id), { account }), staleTime: 0, retry: false,
  });
  if (error) return <p role="alert">Could not load business definitions.</p>;
  if (isLoading || !data) return <p>Loading definitions…</p>;
  if (!data.label) return <p className="text-sm text-muted-foreground">Business definitions require an access label and catalog access.</p>;
  const base = { revision: data.revision, access_revision: data.access_revision };
  const submit = async (id, command) => {
    if (["retire", "withdraw", "reject"].includes(command.action) &&
      !window.confirm(titles[command.action] + " this definition for " + data.label + "?")) return;
    setBusy(true);
    setFailure("");
    setNotice("");
    try {
      const result = await fetchJSON(url(id), { account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...base, ...command }) });
      setDraft(null);
      setNotice(result.preview ? "Current result · " + result.preview : "Definitions updated.");
    } catch (err) {
      setFailure(err.message);
    } finally {
      setBusy(false);
      await client.invalidateQueries({ queryKey: prefix });
    }
  };
  const name = id => cardName(cards.find(c => c.id === id) || {}) || id;
  const items = card ? data.items : data.items.filter(item => item.state !== "published");
  const stale = draft && (draft.base.revision !== base.revision || draft.base.access_revision !== base.access_revision);
  return <section className="grid gap-3 text-sm">
    <h3 className="font-medium">{card ? "Business definitions" : "Definitions awaiting review"} · {data.label}</h3>
    {!items.length && <p className="text-muted-foreground">{card ? "No definitions yet." : "You have no pending definitions."}</p>}
    {items.map(({ entry, version, team, state, actions }) =>
      <article key={version} className="grid min-w-0 gap-2 rounded-lg border p-4 wrap-anywhere">
        <div className="text-xs text-muted-foreground">{name(entry.card_id)} · {state} · {data.teams[team] || team}</div>
        <strong>{entry.name}</strong>
        <p>{entry.meaning}</p>
        {fields.slice(2).map(([key, label]) => entry[key] && <p key={key}><span className="text-muted-foreground">{label} · </span>{entry[key]}</p>)}
        {entry.related_card && <p>Related · {name(entry.related_card)}</p>}
        <div className="flex flex-wrap gap-2">
          {actions.map(action => <Button key={action} variant="secondary" disabled={busy || !!draft}
            onClick={() => submit(entry.card_id, { action, version })}>{titles[action]}</Button>)}
          {card && state === "published" && data.teams[team] && !draft &&
            <Button variant="ghost" disabled={busy} onClick={() => setDraft({ entry, team, base })}>Suggest correction</Button>}
        </div>
      </article>)}
    {failure && <p role="alert">{failure}</p>}
    {notice && <p role="status">{notice}</p>}
    {card && !draft && (Object.keys(data.teams).length ?
      <Button className="justify-self-start" variant="secondary" disabled={busy} onClick={() => setDraft({ base })}>Propose definition</Button> :
      <p className="text-muted-foreground">To propose a definition, join a team with review and publishing permissions.</p>)}
    {stale && <p role="alert">Access or definitions changed. Cancel and reopen the proposal to use the latest version.</p>}
    {draft && <Proposal card={card} cards={cards} teams={data.teams} draft={draft} stale={stale} submit={submit} busy={busy} cancel={() => { setDraft(null); setFailure(""); }} />}
  </section>;
}
