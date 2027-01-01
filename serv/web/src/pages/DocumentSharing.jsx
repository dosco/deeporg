import React from "react";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Share2 } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { requestDocument } from "../services/agent";
import { fetchJSON } from "../services/graphql";

export const accessLabel = { owner: "Owner", editor: "Editor", viewer: "Viewer", report: "Saved report" };

// A frozen report and a live document are separate owner choices.
// Submitting always compares the version of the list the owner reviewed.
export function DocumentSharing({ doc, capture, onFailure, disabled, onLive, workspace }) {
  const [open, setOpen] = React.useState(false);
  const [list, setList] = React.useState(null);
  const [recipient, setRecipient] = React.useState("");
  const [role, setRole] = React.useState("viewer");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState("");
  const [notice, setNotice] = React.useState("");
  const pending = React.useRef(null);
  React.useEffect(() => () => pending.current?.abort(), []);
  const mode = capture ? "report" : role;
  async function change(action, grant) {
    if (pending.current || disabled) return;
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const body = { action, id: doc.id, revision: doc.revision };
      if (action === "share") {
        body.sharing = { version: list.version, mode, recipient: recipient.trim() };
        if (capture) body.capture = capture;
      } else if (action === "revoke") body.sharing = { version: list.version, grant };
      const next = await requestDocument(body, controller.signal);
      if (controller.signal.aborted) return;
      setList(next);
      if (action === "share") {
        setRecipient("");
        if (!capture) onLive?.();
        setNotice("Access saved. Your teammate can open it from Documents.");
      } else if (action === "revoke") setNotice("Access removed.");
    } catch (e) {
      if (controller.signal.aborted) return;
      onFailure(e);
      if (e.status === 409) setList(null);
      setError(e.status === 409 ? "Access or the revision changed. Reload the list and check the latest revision." : e.message);
    } finally {
      pending.current = null;
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  if (!open) return <Button disabled={disabled} className="w-fit" size="sm" variant="outline"
    onClick={() => { setOpen(true); void change("access"); }}>{workspace && <Share2 size={16}/>}{capture ? "Share report" : "Share"}</Button>;
  return <section className="grid gap-3 rounded-lg border border-border p-4 text-sm" aria-label="Manage access">
    <div className="flex items-center justify-between gap-3">
      <h3 className="font-semibold">{capture ? "Share this saved report" : "Share this document"}</h3>
      <Button size="sm" variant="ghost" disabled={busy} onClick={() => setOpen(false)}>Done</Button>
    </div>
    <p>{capture ? "Only this frozen report will be visible. Live data and other reports stay private." :
      "Teammates can see every block and query from this revision onward. Saved reports and chats stay private."}</p>
    {list && <form className="grid gap-2" onSubmit={event => { event.preventDefault(); void change("share"); }}>
      <fieldset disabled={busy || disabled} className="flex min-w-0 flex-wrap items-end gap-2">
        <label className="grid min-w-0 flex-1 gap-1">Teammate email or membership ID
          <Input compact value={recipient} maxLength={254} required onChange={event => setRecipient(event.target.value)} />
        </label>
        {!capture && <label className="grid gap-1">Access
          <Select compact value={role} onChange={event => setRole(event.target.value)}>
            <option value="viewer">Viewer</option><option value="editor">Editor</option>
          </Select>
        </label>}
        <Button type="submit" size="sm" disabled={!recipient.trim()}>Grant access</Button>
      </fieldset>
      <p className="text-xs text-muted-foreground">{mode === "editor" && "Editors can change blocks and submit forms under their own permissions. "}
        Each grant replaces that teammate’s previous access to this document.</p>
    </form>}
    {capture && list?.can_preview_sections && <ShareSection doc={doc} capture={capture} disabled={disabled || busy} />}
    {busy && <p role="status">Updating access…</p>}
    {error && <p role="alert" className="text-destructive">{error}</p>}
    {!list && !busy && <Button size="sm" variant="outline" onClick={() => change("access")}>Reload list</Button>}
    {notice && <p role="status">{notice}</p>}
    {list?.recipients.map(r => <div key={r.grant} className="flex flex-wrap items-center justify-between gap-2 border-t pt-2">
      <div>Member {r.member} · {accessLabel[r.mode]} · Revision {r.revision}</div>
      <Button size="sm" variant="outline" disabled={busy || disabled} onClick={() => change("revoke", r.grant)}>Revoke</Button>
    </div>)}
  </section>;
}

function ShareSection({ doc, capture, disabled }) {
  const [blockID, setBlock] = React.useState("");
  const [label, setLabel] = React.useState("");
  const [recipient, setRecipient] = React.useState("");
  const [hours, setHours] = React.useState(1);
  const [plan, setPlan] = React.useState(null);
  const [status, setStatus] = React.useState("");
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const blocks = (doc.blocks || []).filter(b => b.kind === "markdown");
  if (!blocks.length) return null;
  async function submit(command, review) {
    setBusy(true);
    setError("");
    setStatus("");
    try {
      const result = await fetchJSON("/api/v1/access/grants" + (review ? "" : "/preview"), {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify(review ? { ...command, review } : command),
      });
      if (review) {
        setPlan(null);
        setStatus("Preview access saved. Your teammate can request the section in My access.");
      } else {
        setPlan({ command, result });
      }
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  }
  return <details className="grid gap-2 border-t pt-2">
    <summary>Offer a section preview</summary>
    {plan ? <div className="mt-2 grid gap-2">
      <p>{recipient} can see “{plan.result.grant.name}” until {new Date(plan.result.grant.expires_at * 1000).toLocaleString()} and can ask you to approve the section text.</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={busy || disabled} onClick={() => submit(plan.command, plan.result.review)}>Grant preview access</Button>
        <Button size="sm" variant="outline" disabled={busy} onClick={() => setPlan(null)}>Change details</Button>
      </div>
    </div> : <form className="mt-2" onSubmit={event => {
      event.preventDefault();
      void submit({ action:"issue_section", request_id:crypto.randomUUID(), recipient_id:recipient.trim(),
        section:{ document_id:doc.id, revision:doc.revision, capture_id:capture, block_id:blockID, preview_label:label.trim() }, purpose:"Offer a requestable section preview",
        limit:10, expires_at:Math.floor(Date.now() / 1000) + Number(hours) * 3600 });
    }}>
      <fieldset disabled={disabled || busy} className="grid gap-2">
        <label>Text section<Select required value={blockID} onChange={e=>setBlock(e.target.value)}>
          <option value="">Choose a section</option>
          {blocks.map(b => <option key={b.id} value={b.id}>{b.title || b.text?.split("\n")[0]?.slice(0,80) || b.id}</option>)}
        </Select></label>
        <label>Label visible to the teammate<Input maxLength={120} value={label} onChange={e => setLabel(e.target.value)} placeholder="Report section preview" /></label>
        <label>Teammate email or membership ID<Input required value={recipient} onChange={e => setRecipient(e.target.value)} /></label>
        <label>Hours of preview access<Input required type="number" min="1" max="24" value={hours} onChange={e => setHours(e.target.value)} /></label>
        <Button type="submit" size="sm">Review section preview</Button>
      </fieldset>
    </form>}
    {error && <p role="alert">{error}</p>}
    {status && <p role="status">{status}</p>}
  </details>;
}
