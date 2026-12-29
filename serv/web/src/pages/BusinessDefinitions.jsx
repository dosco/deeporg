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

const communityFields = [["category", "Category", 50], ["name", "Name", 80], ["meaning", "Meaning or practice", 480]];

function Evidence({ value }) {
  if (!value) return null;
  const actors = [["Proposed", value.author, value.submitted], ["Expert", value.expert], ["Reviewed", value.reviewer, value.reviewed], ["Published", value.publisher, value.published]];
  return <>
    {value.warning && <p className="rounded-md border border-amber-500 p-2" role="status">{value.warning}</p>}
    {value.citation && <p>Source · {value.citation}</p>}
    {value.document && <p>Document · {value.document.title} · revision {value.document.revision}</p>}
    <details className="text-xs text-muted-foreground">
      <summary className="cursor-pointer">Contributors and sources{value.reviewed && " · Verified " + new Date(value.reviewed).toLocaleDateString()}</summary>
      {actors.map(([role, ref, date]) => ref && <p key={role}>{role} · {ref}{date && " · " + new Date(date).toLocaleString()}</p>)}
      {value.restored_from && <p>Restored from revision {value.restored_from}</p>}
    </details>
  </>;
}

function History({ endpoint, identity, account, base, name, submit, close, busy }) {
  const [before, setBefore] = useState(0);
  const { data, error } = useQuery({
    queryKey: ["definition-history", identity, account, base.access_revision, base.revision, endpoint, name, before],
    queryFn: () => fetchJSON(endpoint + "&history=" + encodeURIComponent(name) + (before ? "&before=" + before : ""), { account }),
    retry: false, staleTime: 0, gcTime: 0,
  });
  const stale = data && (data.access_revision !== base.access_revision || data.revision !== base.revision);
  return <section className="grid gap-3 rounded-lg border p-4" aria-label="Publication history">
    <div className="flex items-center justify-between"><strong>Publication history · {name}</strong><Button variant="ghost" onClick={close}>Close history</Button></div>
    {error || stale ? <p role="alert">History unavailable or access changed. Reload to try again.</p> : !data ? <p>Loading history…</p> : <>
      {!data.history?.length && <p>No visible publications on this page.</p>}
      {data.history?.map(({ entry, provenance, version, actions }) => <div key={version} className="grid gap-2 border-t pt-3 wrap-anywhere">
        <strong>Revision {provenance.revision} · {entry.name}</strong>
        <p>{entry.meaning}</p>
        {["category", "grain", "interpretation", "unit", "formula", "related_card"].map(key => entry[key] && <p key={key}>{key} · {entry[key]}</p>)}
        <Evidence value={provenance} />
        {actions.includes("restore") && <Button variant="secondary" disabled={busy}
          onClick={() => submit(entry.card_id, { action: "restore", restore_revision: provenance.revision, version })}>Propose this version for review</Button>}
      </div>)}
      {data.before && <Button variant="outline" onClick={() => setBefore(data.before)}>Older revisions</Button>}
      {!!before && <Button variant="ghost" onClick={() => setBefore(0)}>Latest revisions</Button>}
    </>}
  </section>;
}

function Proposal({ account, identity, question, community, card, cards, teams, draft, submit, cancel, busy, stale }) {
  const [attach, setAttach] = useState(!!draft.provenance?.document);
  const docs = useQuery({
    queryKey: ["definition-documents", account, identity, draft.base.access_revision],
    queryFn: () => fetchJSON("/api/v1/agent/documents", { account }),
    enabled: attach, retry: false, staleTime: 0, gcTime: 0,
  });
  return <form className="grid gap-3 rounded-lg border p-4" onSubmit={event => {
    event.preventDefault();
    if (busy || stale) return;
    const { team, citation, document_id, ...values } = Object.fromEntries(new FormData(event.currentTarget));
    const entry = community ? {} : { card_id: card.id };
    for (const [field, value] of Object.entries(values)) {
      if (value.trim()) entry[field] = value.trim();
    }
    submit(card?.id, { action: "propose", team, entry, ...draft.base, ...(question && { question }), ...(citation.trim() && { citation: citation.trim() }), ...(document_id && { document_id, document_revision: docs.data.find(doc => doc.id === document_id)?.revision }) });
  }}>
    {draft.question && <p className="rounded-lg bg-muted p-3">Agent draft · Verify this before submitting. {draft.question}</p>}
    <label>Review team
      <Select name="team" defaultValue={draft.team} required>
        {Object.entries(teams).filter(([id]) => !draft.team || id === draft.team).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
      </Select>
    </label>
    {(community ? communityFields : fields).map(([key, title, max]) => <label key={key} className="grid gap-1">
      {title}{!community && key !== "name" && key !== "meaning" && <span className="sr-only"> (optional)</span>}
      <Input name={key} defaultValue={draft.entry?.[key]} required={community || key === "name" || key === "meaning"} maxLength={max} readOnly={!!draft.team && key === "name"} />
    </label>)}
    {community ? <p className="text-muted-foreground">Use a category such as local terms, practices or programs. After review and publication everyone on this label with knowledge access can see the entry. Leave out private details and restricted records.</p> : <>
    <p className="text-muted-foreground">Only the name and meaning are required. For a calculation, try <code>count {card.table_name}</code> or <code>sum {card.column_name || "amount"} on {card.table_name} where status = active</code>. The database checks the result. Source settings control currency and scale.</p>
    <details className="text-muted-foreground"><summary className="cursor-pointer">More calculation examples</summary>
      <ul className="grid gap-2 pt-2">
        <li><code>count distinct site on observations</code></li>
        <li><code>count observations / count volunteers</code></li>
        <li><code>sum samples on observations last 7 days on observed compare previous</code></li>
      </ul>
      <p>Use your own field names. Select the second table below for a ratio across tables. Windows include today in the reporting time zone.</p>
    </details>
    <label>Related table or column
      <Select name="related_card" defaultValue={draft.entry?.related_card}>
        <option value="">None</option>
        {cards.filter(c => ["table", "column"].includes(c.kind) && c.id !== card.id).map(c =>
          <option key={c.id} value={c.id}>{cardName(c)}</option>)}
      </Select>
    </label>
    </>}
    <label className="grid gap-1">Supporting reference (optional)
      <Input name="citation" maxLength={280} defaultValue={draft.provenance?.citation} placeholder="For example, Volunteer handbook, section 3" />
    </label>
    <p className="text-muted-foreground">Everyone with access to this entry can see the reference. Only cite information suitable for this label.</p>
    <label><Input type="checkbox" checked={attach} onChange={e => setAttach(e.target.checked)} /> Link a supporting document</label>
    {attach && <>{docs.error ? <p role="alert">Documents unavailable.</p> : !docs.data ? <p>Loading documents…</p> :
      <label>Supporting document<Select required name="document_id" defaultValue={draft.provenance?.document?.id || ""}>
        <option value="">Choose a document</option>
        {docs.data.map(doc => <option key={doc.id} value={doc.id}>{doc.title} · revision {doc.revision}</option>)}
      </Select></label>}
      <p className="text-muted-foreground">Reviewers and publishers need access to the document. Linking it leaves its permissions unchanged.</p></>}
    <div className="flex flex-wrap gap-2">
      <Button disabled={busy || stale || (attach && (!docs.data || !!docs.error))}>Send for review</Button>
      <Button type="button" variant="ghost" disabled={busy} onClick={cancel}>Cancel</Button>
    </div>
  </form>;
}

export default function BusinessDefinitions({ card, cards = [], identity, account, onSelect, community = false, seed, question, reviewVersion, accessRevision, onSubmitted, onClose }) {
  const client = useQueryClient();
  const [history, setHistory] = useState("");
  const [draft, setDraft] = useState(null);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [notice, setNotice] = useState("");
  const url = id => community ? endpoint + "?community=1" : id ? endpoint + "?card_id=" + encodeURIComponent(id) : endpoint;
  const prefix = ["business-definitions", identity];
  const { data, error, isLoading } = useQuery({
    queryKey: [...prefix, community ? "community" : card?.id || ""], queryFn: () => fetchJSON(community || card ? url(card?.id) : endpoint + "?quality=1", { account }), refetchInterval: card ? false : 60000, staleTime: 0, retry: false,
  });
  const initial = React.useRef(null);
  const dismiss = seed && onClose && <Button variant="outline" onClick={onClose}>Cancel</Button>;
  if (error) return <><p role="alert">Could not load definitions.</p>{dismiss}</>;
  if (isLoading || !data) return <p>Loading definitions…</p>;
  if (accessRevision && data.label && data.access_revision !== accessRevision) return <><p role="alert">Access changed. Reload before contributing.</p>{dismiss}</>;
  if (!data.label && community) return <><p>Community knowledge requires an active access label and permission to read shared knowledge.</p>{dismiss}</>;
  if (!data.label) return <p className="text-sm text-muted-foreground">Catalog definitions require an access label and catalog access.</p>;
  const base = { revision: data.revision, access_revision: data.access_revision };
  const submit = async (id, command) => {
    if (["retire", "withdraw", "reject"].includes(command.action) &&
      !window.confirm(titles[command.action] + " this definition for " + data.label + "?")) return;
    setBusy(true);
    setFailure("");
    setNotice("");
    try {
      const result = await fetchJSON(url(id), { account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...base, ...command }) });
      if (command.action === "suggest") {
        setDraft({ ...result.suggestion, base });
        return;
      }
      setDraft(null);
      setHistory("");
      if (command.action === "propose") onSubmitted?.();
      setNotice(command.action === "restore" ? "Previous version submitted for independent review." : community ? (command.action === "propose" ? "Sent for independent review." : "Community knowledge updated.") : result.preview ? "Current result · " + result.preview : "Definitions updated.");
    } catch (err) {
      setFailure(err.message);
    } finally {
      setBusy(false);
      await client.invalidateQueries({ queryKey: prefix });
      await client.invalidateQueries({ queryKey: ["reviews"] });
    }
  };
  const name = id => cardName(cards.find(c => c.id === id) || {}) || id;
  const items = reviewVersion ? data.items.filter(item => item.version === reviewVersion && item.state !== "published") : community || card ? data.items : data.items.filter(item => item.state !== "published");
  if (reviewVersion && !items.length) return <p>This publication review is no longer pending.</p>;
  if (seed && !initial.current) initial.current = { entry: seed, base };
  const edit = draft || (!notice && initial.current);
  const stale = edit && (edit.base.revision !== base.revision || edit.base.access_revision !== base.access_revision);
  const canPropose = Object.keys(data.teams).length > 0;
  return <section className="grid gap-3 text-sm">
    {data.quality && <div className="grid gap-2 rounded-lg border p-4">
      <h3 className="font-medium">Catalog quality · {data.quality.tables} tables · {data.quality.total} findings</h3>
      <p className="text-muted-foreground">Checked {new Date(data.quality.checked_at).toLocaleString()}. Refreshes every minute while open.</p>
      <div className="max-h-72 overflow-auto">{data.quality.issues.map((issue, i) =>
        <div key={i} className="flex flex-wrap items-center justify-between gap-2 border-t py-2">
          <div><strong>{issue.subject || name(issue.card_id)}</strong><p>{issue.message}</p></div>
          {onSelect && issue.card_id && <Button variant="outline" onClick={() => onSelect(issue.card_id)}>Open card</Button>}
        </div>)}</div>
      {data.quality.total > data.quality.issues.length && <p>Showing the first {data.quality.issues.length} findings.</p>}
    </div>}
    <h3 className="font-medium">{community ? "Community knowledge" : card ? "Catalog definitions" : "Definitions awaiting review"} · {data.label}</h3>
    {community && !seed && <p className="text-muted-foreground">Share terms and practices with {data.label}. The lead, workers and scheduled runs use the published version. A correction stays private to the review process until publication.</p>}
    {!seed && !reviewVersion && !items.length && <p className="text-muted-foreground">{community ? "No entries yet." : card ? "No definitions yet." : "You have no pending definitions."}</p>}
    {!seed && items.map(({ entry, version, team, state, actions, provenance }) =>
      <article key={version} className="grid min-w-0 gap-2 rounded-lg border p-4 wrap-anywhere">
        <div className="text-xs text-muted-foreground">{community ? entry.category : name(entry.card_id)} · {state} · {data.teams[team] || team}</div>
        <strong>{entry.name}</strong>
        <p>{entry.meaning}</p>
        {fields.slice(2).map(([key, label]) => entry[key] && <p key={key}><span className="text-muted-foreground">{label} · </span>{entry[key]}</p>)}
        <Evidence value={provenance} />
        {entry.related_card && <p>Related · {name(entry.related_card)}</p>}
        <div className="flex flex-wrap gap-2">
          {actions.map(action => <Button key={action} variant="secondary" disabled={busy || !!draft}
            onClick={() => submit(entry.card_id, { action, version })}>{titles[action]}</Button>)}
          {(community || card) && state === "published" && data.teams[team] && !draft &&
            <Button variant="ghost" disabled={busy} onClick={() => setDraft({ entry, team, base, provenance })}>Suggest correction</Button>}
          {state === "published" && !draft && <Button variant="ghost" onClick={() => setHistory(entry.name)}>View history</Button>}
        </div>
      </article>)}
    {!seed && !reviewVersion && !edit && (community || card) && <details>
      <summary className="cursor-pointer text-muted-foreground">Find a previous or retired publication</summary>
      <form className="flex gap-2 pt-2" onSubmit={event => { event.preventDefault(); setHistory(event.currentTarget.term.value.trim()); }}>
        <Input name="term" placeholder="Exact name" aria-label="Publication name" required maxLength={80} />
        <Button variant="outline">Find history</Button>
      </form>
    </details>}
    {history && !edit && <History key={history} name={history} base={base} identity={identity} account={account}
      endpoint={url(card?.id)} submit={submit} close={() => setHistory("")} busy={busy} />}
    {failure && <p role="alert">{failure}</p>}
    {notice && <p role="status">{notice}</p>}
    {!reviewVersion && card && data.can_suggest && !draft && <Button variant="outline" disabled={busy} className="justify-self-start" onClick={() => submit(card.id, { action: "suggest" })}>Draft with agent</Button>}
    {!reviewVersion && (community || card) && !edit && !seed && (canPropose ?
      <Button className="justify-self-start" variant="secondary" disabled={busy} onClick={() => setDraft({ base })}>{community ? "Suggest knowledge" : "Propose definition"}</Button> :
      <p className="text-muted-foreground">To propose a definition, join a team with review and publishing permissions.</p>)}
    {stale && <p role="alert">Access or definitions changed. Cancel and reopen the proposal to use the latest version.</p>}
    {seed && !canPropose && <p>Join a team with review and publishing permissions to suggest knowledge.</p>}
    {!canPropose && dismiss}
    {edit && canPropose && <Proposal account={account} identity={identity} question={question} community={community} card={card} cards={cards} teams={data.teams} draft={edit} stale={stale} submit={submit} busy={busy} cancel={() => { setDraft(null); setFailure(""); onClose?.(); }} />}
  </section>;
}
