import React, { useEffect, useRef, useState } from "react";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { ApprovalCard } from "@/components/ApprovalCard";
import { requestDocument } from "../services/agent";
import { DisplayTable } from "./AnswerDisplay";

function initialValues(fields) {
  return Object.fromEntries(fields.map(f => [f.column, f.default ?? (f.type === "checkbox" && !f.optional ? false : "")]));
}

function FormField({ field, value, change }) {
  const { type, label, optional, min, max, options } = field;
  const props = {
    "aria-label": label, value, required: !optional, onChange: e => change(e.target.value),
  };
  if (type === "checkbox" && !optional) {
    return <label className="flex items-center gap-2 self-center text-sm">
      <Input type="checkbox" checked={value} onChange={e => change(e.target.checked)} />{label}
    </label>;
  }
  const numeric = type === "number" || type === "integer";
  return <label className="grid gap-1 text-sm">
    <span>{label}{optional && <span className="text-xs text-muted-foreground"> (optional)</span>}</span>
    {type === "select" || type === "checkbox" ? (
      <Select compact {...props}>
        <option value="">Choose…</option>
        {type === "checkbox" ? <><option value="true">Yes</option><option value="false">No</option></>
          : options.map(opt => <option key={opt} value={opt}>{opt}</option>)}
      </Select>
    ) : <Input compact {...props} type={numeric ? "number" : type} step={numeric ? type === "number" ? "any" : 1 : undefined}
      min={min} max={max} maxLength={type === "text" ? 256 : undefined} />}
  </label>;
}

export function DocumentAction({ block, doc, disabled, onFailure, onApplied }) {
  const { fields, operation, table, key, submit } = block.form;
  const goal = operation === "goal";
  const [draft, setDraft] = useState(() => initialValues(fields));
  const [review, setReview] = useState(null);
  const [busy, setBusy] = useState(false);
  const [receipt, setReceipt] = useState(null);
  const [error, setError] = useState("");
  const pending = useRef(null);
  useEffect(() => () => pending.current?.abort(), []);
  async function prepare(event) {
    event.preventDefault();
    if (busy || pending.current || disabled || review) return;
    setError("");
    const values = {};
    for (const f of fields) {
      const v = draft[f.column];
      if (v === "" && f.optional) continue;
      if (typeof v === "string" && (!v.trim() || new TextEncoder().encode(v).length > 256)) {
        setError("Check " + f.label + ". Enter a value up to 256 bytes.");
        return;
      }
      values[f.column] = ["integer","number"].includes(f.type) ? Number(v) : f.type === "checkbox" ? String(v) === "true" : v;
    }
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    const request_id = Array.from(bytes, b => b.toString(16).padStart(2,"0")).join("");
    const submission = { block: block.id, request_id, values };
    if (operation !== "insert") {
      const controller = new AbortController();
      pending.current = controller;
      setBusy(true);
      try {
        const access = await requestDocument({ action:"form_access", id:doc.id, revision:doc.revision, submission }, controller.signal);
        if (controller.signal.aborted) return;
        if (!access.allowed) {
          const blocked = fields.filter(f => f.column !== key && f.column in values && !access.editable?.includes(f.column));
          setError(access.revision_required ? "This row requires a revision check that this form cannot provide." :
            access.editable?.length && blocked.length ? "You cannot edit " + blocked.map(f => f.label).join(", ") + " on this row." :
            "This row is unavailable or you cannot change it.");
          return;
        }
      } catch (e) {
        if (!controller.signal.aborted) setError(e.message);
        return;
      } finally {
        pending.current = null;
        setBusy(false);
      }
    }
    setReview({ revision:doc.revision, submission });
  }
  async function send() {
    if (!review || disabled || pending.current) return;
    if (!receipt && review.revision !== doc.revision) {
      setReview(null);
      setError("The document changed. Review your values again.");
      return;
    }
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setError("");
    try {
      const saved = await requestDocument({ action:"submit", id:doc.id, ...review }, controller.signal);
      if (controller.signal.aborted) return;
      setReceipt(saved);
      if (saved.status === "executed") onApplied();
    } catch (e) {
      if (!controller.signal.aborted) { setError(e.message); onFailure(e); }
    } finally {
      pending.current = null;
      setBusy(false);
    }
  }
  return <section className="grid min-w-0 gap-3 rounded-lg border border-border p-4">
    <p className="break-words text-sm font-medium">{goal ? "Plan a change to one row in " : operation === "update" ? "Update one row in " : "Insert one row into "}
      <code>{table}</code>{key && <> by <code>{key}</code></>} · Revision {review?.revision ?? doc.revision}</p>
    {!review ? <form onSubmit={prepare}>
      <fieldset className="grid gap-3 sm:grid-cols-2" disabled={disabled || busy}>
        {fields.map(f => <FormField key={f.column} field={f} value={draft[f.column]}
          change={v => setDraft(prev => ({ ...prev, [f.column]:v }))} />)}
        {!disabled && <Button className="w-fit sm:col-span-2" size="sm" type="submit">{busy ? "Checking access…" : "Review changes"}</Button>}
      </fieldset>
    </form> : <>
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
        {Object.entries(review.submission.values).map(([name, value]) => <React.Fragment key={name}>
          <dt className="font-mono text-muted-foreground">{name}</dt><dd className="break-words">{String(value)}</dd>
        </React.Fragment>)}
      </dl>
      {!receipt ? <>
        <p className="text-sm text-muted-foreground">{goal ? "Submitting prepares the steps for your approval." : "Submitting can apply this change immediately. If approval is required, you’ll see a proposal first."}</p>
        <div className="flex gap-2">
          <Button size="sm" variant="outline" disabled={busy} onClick={() => { setReview(null); setError(""); }}>Back</Button>
          <Button size="sm" disabled={disabled || busy} onClick={send}>{busy ? "Submitting…" : submit}</Button>
        </div>
      </> : <>
        {receipt.approval?.id && <p className="break-all text-xs text-muted-foreground">Submitted by member {receipt.actor} · {receipt.approval.id}</p>}
        {receipt.status === "pending" || (goal && receipt.approval?.id) ?
          <ApprovalCard approval={receipt.approval} onDecided={onApplied || undefined} /> :
          <p role="status">{receipt.status === "satisfied" ? "The row already has the requested values." : receipt.status === "executed" ? "Change applied." : "Submission status · " + receipt.status}</p>}
        {receipt.status === "approved" ? <>
          <p className="text-sm">The change was claimed. Check its status or verify the record before submitting again.</p>
          <Button className="w-fit" size="sm" variant="outline" disabled={disabled || busy} onClick={send}>Check status</Button>
        </> : <Button className="w-fit" size="sm" variant="outline" disabled={disabled} onClick={() => {
          setDraft(initialValues(fields)); setReview(null); setReceipt(null);
        }}>New submission</Button>}
      </>}
    </>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
  </section>;
}

// Remount for each new snapshot. A late page from an old filter can never
// enter the new list. Keep a bounded window even over a very large source.
export function DocumentTable({ block, result, view, onFailure, disabled }) {
  const { document: doc, snapshot } = view;
  const [rows, setRows] = useState(result.rows);
  const [cursor, setCursor] = useState(view.cursors?.[block.source]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef(null);
  const box = useRef(null);
  useEffect(() => () => pending.current?.abort(), []);
  async function more() {
    if (!cursor || disabled || pending.current) return;
    const controller = new AbortController();
    pending.current = controller;
    setBusy(true);
    setError("");
    try {
      const page = await requestDocument({action:"page", id:doc.id, revision:doc.revision, period:snapshot.period, inputs:snapshot.inputs,
        page:{source:block.source,cursor}}, controller.signal);
      if (controller.signal.aborted) return;
      if (rows.length >= 1000 && page.result.rows.length) {
        box.current.scrollTop = 0;
        setRows(page.result.rows);
      } else setRows(prev => [...prev,...page.result.rows]);
      setCursor(page.cursor);
    } catch(e) {
      if (!controller.signal.aborted) { setError(e.message); onFailure(e); }
    } finally { pending.current = null; setBusy(false); }
  }
  return <div className="grid min-w-0 gap-2">
    <div ref={box} className="max-h-80 overflow-auto" role="region" aria-label={block.title || block.id} tabIndex={0}
      onScroll={e => {
        const el = e.currentTarget;
        if (rows.length < 1000 && !error && el.scrollTop + el.clientHeight >= el.scrollHeight - 48) void more();
      }}>
      <DisplayTable includeKeys showAll hint={{...result, rows, columns:block.fields.map(k=>result.columns.find(c=>c.name===k))}} />
    </div>
    {cursor && !disabled && <Button variant="outline" size="sm" className="w-fit" onClick={more} disabled={busy}>
      {busy ? "Loading rows…" : rows.length >= 1000 ? "Continue in next window" : "Load more rows"}
    </Button>}
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
  </div>;
}
