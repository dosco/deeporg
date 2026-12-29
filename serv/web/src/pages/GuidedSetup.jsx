import React, { useState } from "react";
import { useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Panel } from "@/components/ui";
import { fetchJSON } from "@/services/graphql";
import BusinessDefinitions from "./BusinessDefinitions";
import { ProfileEditor } from "./OrganizationProfile";

const endpoint = "/api/v1/agent/context";
const groups = {
  label: "Access label", profile: "Profile", reporting_zone: "Reporting time zone",
  calendar: "Events", tables: "Tables and fields", measures: "Measures",
  terms: "Known terms", queries: "Saved query titles", documents: "Your document titles",
};
function Preview({ preview }) {
  return <dl className="grid max-h-64 gap-2 overflow-auto rounded-lg border p-3 wrap-anywhere">
    {Object.entries(preview).map(([key, value]) => <div key={key}>
      <dt className="font-medium">{groups[key] || key}</dt>
      <dd className="text-muted-foreground">{typeof value === "string" ? value :
        Array.isArray(value) ? value.join(" · ") :
          Object.entries(value).map(([field, text]) => <div key={field}>{field} · {text}</div>)}</dd>
    </div>)}
  </dl>;
}

function Worksheet({ data, account, identity, close }) {
  const client = useQueryClient();
  const [view, setView] = useState(null);
  const [titles, setTitles] = useState(false);
  const [notes, setNotes] = useState("");
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [editing, setEditing] = useState("");
  const [profileSaved, setProfileSaved] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const label = data.access_label;
  const scope = label ? "label_profile" : "organization";
  const layer = data.layers[scope];
  const draft = view?.draft;
  const headers = { "Content-Type": "application/json" };
  async function request(generate) {
    setBusy(true);
    setFailure("");
    setEditing("");
    try {
      const url = endpoint + "/guide" + (titles ? "?titles=1" : "");
      const result = await fetchJSON(url, { account, ...(generate && {
        method: "POST", headers, body: JSON.stringify({ basis: view.basis, notes: notes.trim() }),
      }) });
      if (result.preview.label !== label?.name || (label && result.access_revision !== data.access_revision))
        throw new Error("Access changed. Reload your settings before starting again.");
      setView(result);
    } catch (err) {
      setView(null);
      setFailure(err.message);
    } finally { setBusy(false); }
  }
  async function save(edit) {
    const url = endpoint + (label ? "?label_id=" + encodeURIComponent(label.id) : "");
    await fetchJSON(url, { account, method: "PATCH", headers,
      body: JSON.stringify({ ...edit, access_revision: view.access_revision }) });
    await client.invalidateQueries({ queryKey: ["operating-context", identity] });
    await client.invalidateQueries({ queryKey: ["routine-setup-options"] });
    setProfileSaved(true);
  }
  return <div className="grid gap-3">
    <p>Describe your group and how people participate. The agent can suggest a profile, a local term and questions to check with others.</p>
    {!draft && <>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={titles} disabled={busy} onChange={e => { setTitles(e.target.checked); setView(null); }} />
        Include visible saved query titles and titles of documents I own
      </label>
      {view && <>
        <h3 className="font-medium">What the agent will receive</h3>
        <Preview preview={view.preview} />
        <label className="grid gap-1">Additional details (optional)
          <Input maxLength={1200} value={notes} disabled={busy} onChange={e => setNotes(e.target.value)}
            placeholder="We are a volunteer network. Each local group is called a circle." />
        </label>
        <p className="text-muted-foreground">Only the preview and your notes go to the configured model. Leave out private details.</p>
        {!view.available && <p>Agent drafting is unavailable. You can edit settings or contribute knowledge below.</p>}
      </>}
    </>}
    {draft && <>
      <h3 className="font-medium">Private draft · {label?.name || "Shared account"}</h3>
      <p>{draft.profile.description}</p>
      {draft.profile.business_model && <p>{draft.profile.business_model}</p>}
      <p><strong>{draft.entry.name}</strong> · {draft.entry.meaning}</p>
      <h4 className="font-medium">Check with your group</h4>
      <ul className="grid list-disc gap-1 pl-5">{draft.questions.map((q, i) => <li key={i}>{q}</li>)}</ul>
      <p className="text-muted-foreground">Confirm dates in calendar settings and ask a setup administrator to verify source measures.</p>
      {profileSaved && <p role="status">Profile saved. New runs will use these settings.</p>}
      {submitted && <p role="status">Sent for independent review.</p>}
      {!editing && <div className="flex flex-wrap gap-2">
        {!profileSaved && layer && data.editable.includes("organization") && <Button variant="outline" onClick={() => setEditing("profile")}>
          {label ? "Review label profile" : "Review shared account profile"}</Button>}
        {!submitted && label && <Button variant="outline" onClick={() => setEditing("term")}>Review term</Button>}
        {!profileSaved && !submitted && <Button variant="ghost" onClick={() => setView(null)}>Revise notes and answers</Button>}
      </div>}
      {editing === "term" && <BusinessDefinitions community identity={identity} account={account}
        accessRevision={view.access_revision} seed={draft.entry} onSubmitted={() => { setSubmitted(true); setEditing(""); }} onClose={() => setEditing("")} />}
      {editing === "profile" && <>
        <p>Only empty fields are filled in. Verify the wording before saving for {label?.name || "everyone in the account"}.</p>
        <ProfileEditor data={{ ...data, layers: { ...data.layers, [scope]: { ...layer, values: { ...draft.profile, ...layer.values } } } }}
          scope={scope} title={label ? "label profile" : "organization profile"} save={save} close={() => setEditing("")} />
      </>}
    </>}
    {failure && <p role="alert">{failure}</p>}
    <div className="flex flex-wrap gap-2">
      {!draft && <Button disabled={busy || view?.available === false} onClick={() => request(!!view)}>
        {busy ? "Working…" : view ? "Generate private draft" : "Preview sources"}</Button>}
      {!editing && <Button variant="ghost" disabled={busy} onClick={close}>{draft ? "Close draft" : "Cancel"}</Button>}
    </div>
  </div>;
}

export default function GuidedSetup(props) {
  const [open, setOpen] = useState(false);
  const [community, setCommunity] = useState(false);
  return <Panel title="Guided setup">
    <div className="grid gap-4 text-sm">
      {open ? <Worksheet {...props} close={() => setOpen(false)} /> :
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p>Start with what your group does and the words you use.</p>
          <Button variant="outline" onClick={() => setOpen(true)}>Start setup</Button>
        </div>}
      {props.data.access_label && <details className="border-t pt-3" onToggle={e => setCommunity(e.currentTarget.open)}>
        <summary className="mb-3 cursor-pointer font-medium">Community knowledge · {props.data.access_label.name}</summary>
        {community && <BusinessDefinitions identity={props.identity} account={props.account} community accessRevision={props.data.access_revision} />}
      </details>}
    </div>
  </Panel>;
}
