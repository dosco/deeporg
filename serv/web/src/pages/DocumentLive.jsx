import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { movePoint, offsetAt, pendingText, pointAt } from "../lib/document-text";
import { requestDocument, watchDocumentRoom } from "../services/agent";

const palette = ["#8460d4", "#117e75", "#ce5a28", "#2872c6", "#bc407b"];
export const cursorColor = (member) => palette[Number(member.slice(-4)) % palette.length];
const label = (member) => "Member " + member.slice(-5);
const denied = (e) => [401, 403, 404].includes(e.status);
const conflict = "Another edit overlaps yours. Copy any changes you want to keep before opening the latest version.";

function useRoom(id, revision, grant, onFailure) {
  const [frame, setFrame] = useState(null);
  const [offline, setOffline] = useState(false);
  const current = useRef(revision);
  current.current = revision;
  const position = useRef(null);
  const session = frame?.session;
  useEffect(() => {
    setFrame(null);
    position.current = null;
    setOffline(false);
    if (!id) return;
    let stopped = false, controller, timer, watchdog;
    async function connect() {
      controller = new AbortController();
      const { signal } = controller;
      const arm = () => {
        clearTimeout(watchdog);
        watchdog = setTimeout(() => controller.abort(), 9000);
      };
      arm();
      try {
        await watchDocumentRoom({ id, revision: current.current }, signal, (data) => {
          if (signal.aborted) return;
          arm();
          setFrame(data);
          setOffline(false);
        });
      } catch (e) {
        if (!signal.aborted && denied(e)) return onFailure(e);
      }
      clearTimeout(watchdog);
      if (stopped) return;
      setFrame(null);
      setOffline(true);
      timer = setTimeout(connect, 1500);
    }
    void connect();
    return () => { stopped = true; controller.abort(); clearTimeout(timer); clearTimeout(watchdog); };
  }, [id, grant, onFailure]);

  // Serialize position posts. A slow response must never let an older
  // selection overtake the newest one. Empty positions clear on blur.
  const publish = useRef(null);
  useEffect(() => {
    if (!session || !id) return;
    const controller = new AbortController();
    let queued = false, sending = false, timer;
    async function send() {
      timer = null;
      if (sending || !queued || controller.signal.aborted) return;
      const cursor = position.current;
      queued = false;
      sending = true;
      try {
        await requestDocument({ action: "cursor", id, revision, session, cursor: cursor || { block: "" } }, controller.signal);
      } catch (e) {
        if (!controller.signal.aborted && denied(e)) onFailure(e);
      } finally {
        sending = false;
        if (queued && !controller.signal.aborted) schedule();
      }
    }
    function schedule() {
      queued = true;
      if (!timer && !sending) timer = setTimeout(send, 70);
    }
    publish.current = schedule;
    if (position.current) schedule();
    const interval = setInterval(() => { if (position.current) schedule(); }, 3000);
    return () => {
      publish.current = null;
      clearTimeout(timer);
      clearInterval(interval);
      controller.abort();
    };
  }, [id, revision, session, onFailure]);
  const point = useCallback((value) => {
    position.current = value;
    publish.current?.();
  }, []);
  return { session, offline, point, agent:frame?.agent, latest:frame?.latest, head: frame?.head, cursors: frame && frame.head === revision ? frame.cursors : [] };
}

export function useLiveDocument({ followAgent, view, setView, paused, inputs, period, onFailure }) {
  const doc = view?.document;
  const id = (followAgent && view?.access?.role === "owner") ||
    (view?.access?.collaborative && !view.capture && (view.following || doc.revision === view.head)) ? doc.id : "";
  const grant = view?.access?.grant;
  const room = useRoom(id, doc?.revision, grant, onFailure);
  const [active, setActive] = useState("");
  const [draft, setDraft] = useState(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [composing, setComposing] = useState(false);
  const [refreshFailed, setRefreshFailed] = useState(false);
  const [cellFocused, setCellFocused] = useState(false);
  const latest = useRef(null);
  const controller = useRef(null);
  const block = doc?.blocks.find(b => b.id === active && b.kind === "markdown");
  const change = useCallback(value => { latest.current = value; setDraft(value); }, []);
  const finish = useCallback(() => {
    change(null);
    setActive("");
    setError("");
    setComposing(false);
    room.point(null);
  }, [change, room.point]);

  useEffect(() => {
    finish();
    setSaving(false);
    setCellFocused(false);
    setRefreshFailed(false);
    const ac = new AbortController();
    controller.current = ac;
    return () => ac.abort();
  }, [id, grant, finish]);
  const dirty = draft !== null || saving || composing;
  // Wait for pending edits before fetching a newer head. If typing starts
  // during the fetch its cleanup cancels that response.
  useEffect(() => {
    if (!id || paused || dirty || cellFocused || !(room.head > doc.revision)) return;
    const ac = new AbortController();
    let timer;
    async function refresh() {
      try {
        let next;
        try {
          next = await requestDocument({ action: "live", id, inputs, period }, ac.signal);
        } catch (e) {
          if (e.status !== 422 || ac.signal.aborted) throw e;
          // A collaborator may have removed a filter.
          next = await requestDocument({ action: "live", id }, ac.signal);
        }
        if (ac.signal.aborted) return;
        if (next.access.grant !== grant) return onFailure({ status: 403 });
        setRefreshFailed(false);
        setView(next);
      } catch (e) {
        if (ac.signal.aborted) return;
        if (denied(e)) return onFailure(e);
        setRefreshFailed(true);
        timer = setTimeout(refresh, 2500);
      }
    }
    void refresh();
    return () => { clearTimeout(timer); ac.abort(); };
  }, [id, grant, paused, dirty, cellFocused, room.head, doc?.revision, inputs, period, onFailure, setView]);

  const session = room.session;
  useEffect(() => {
    if (!id || !block || !session || saving || composing || paused || error || draft === null || !draft.trim()) return;
    if (draft === block.text) { change(null); return; }
    const timer = setTimeout(async () => {
      const signal = controller.current.signal;
      setSaving(true);
      try {
        const response = await requestDocument({ action: "edit", id, revision: doc.revision, session,
          patch: { put: [{ ...block, text: draft }] } }, signal);
        if (signal.aborted) return;
        if (response.access.grant !== grant) return onFailure({ status: 403 });
        // The edit preview uses saved defaults. Restore this tab's overrides
        // without ever replaying a successful write if the read fails.
        let display = response;
        if ((inputs && JSON.stringify(inputs) !== JSON.stringify(response.snapshot.inputs)) ||
          (period && JSON.stringify(period) !== JSON.stringify(response.snapshot.period))) {
          try {
            display = await requestDocument({ action: "live", id, revision: response.document.revision, inputs, period }, signal);
          } catch (e) {
            if (signal.aborted) return;
            if (denied(e)) return onFailure(e);
            setRefreshFailed(true);
          }
          if (signal.aborted) return;
          if (display.access.grant !== grant) return onFailure({status:403});
        }
        const committed = response.document.blocks.find(b => b.id === block.id).text;
        const next = pendingText(draft, latest.current, committed);
        if (next === null) setError(conflict);
        else change(next === committed ? null : next);
        setView(display);
      } catch (e) {
        if (signal.aborted) return;
        if (denied(e)) return onFailure(e);
        setError(e.status === 409 ? conflict : "Save unconfirmed. Copy your draft before checking the latest version.");
      } finally {
        if (!signal.aborted) setSaving(false);
      }
    }, 280);
    return () => clearTimeout(timer);
  }, [id, grant, doc?.revision, session, block, draft, composing, saving, paused, error, change, setView, onFailure, inputs, period]);

  if (!id) return null;
  return { ...room, active: block ? active : "", begin: setActive, draft, dirty, saving, error, change, finish,
    setComposing, refreshFailed, setCellFocused, cellFocused };
}

export function LiveStatus({ live }) {
  const message = live.offline ? "Reconnecting…" : !live.session ? "Connecting…" : live.refreshFailed ? "Retrying refresh…" :
    live.error ? "Check draft" : live.saving ? "Saving…" : live.dirty ? "Unsaved changes" : "Live";
  return <div className="flex flex-wrap items-center gap-3 text-xs text-muted-foreground">
    <span role="status" className="inline-flex items-center gap-1.5">
      <span className={"size-2 rounded-full " + (message === "Live" ? "bg-emerald-500" : "bg-amber-500")} />{message}
    </span>
    {live.cursors.map((c, i) => <span key={i} title={"Member " + c.member} className="font-medium" style={{color:cursorColor(c.member)}}>
      {label(c.member)}{c.cell && " · " + c.cell}
    </span>)}
  </div>;
}

const surface = "block w-full whitespace-pre-wrap break-all bg-transparent p-3 font-mono text-sm leading-6";
export function LiveNote({ block, live, peers }) {
  const editing = live.active === block.id;
  const text = (editing ? live.draft ?? block.text : block.text).replace(/\r\n?/g, "\n");
  const input = useRef(null);
  const old = useRef(text);
  const selection = useRef(null);
  const [scroll, setScroll] = useState(0);
  const track = useCallback(() => {
    const el = input.current;
    if (!el || !editing || document.activeElement !== el) return;
    const start = pointAt(el.value, el.selectionStart), end = pointAt(el.value, el.selectionEnd);
    selection.current = { start, end };
    live.point({ block: block.id, start: movePoint(el.value, block.text, start), end: movePoint(el.value, block.text, end) });
  }, [block.id, block.text, editing, live.point]);
  useLayoutEffect(() => {
    const el = input.current;
    if (editing && selection.current && old.current !== text && document.activeElement === el) {
      const map = pos => offsetAt(text, movePoint(old.current, text, pos));
      el.setSelectionRange(map(selection.current.start), map(selection.current.end));
    }
    old.current = text;
    track();
  }, [text, editing, track]);
  useLayoutEffect(() => { if (editing) input.current?.focus(); }, [editing]);
  return <div className="grid gap-2">
    <div className="relative overflow-hidden rounded-md border border-border bg-background">
      {peers.map((peer,i) => {
        const color = cursorColor(peer.member);
        const map = pos => offsetAt(text, movePoint(block.text, text, pos));
        const start = map(peer.start || 0), end = map(peer.end || 0);
        return <div key={i} aria-hidden="true" data-cursor={peer.member}
          className={surface+" pointer-events-none absolute inset-0 overflow-hidden text-transparent"}
          style={{width: input.current?.clientWidth || "100%"}}>
          <div style={{transform:"translateY(-"+scroll+"px)"}}>
            {text.slice(0,start)}<span style={{backgroundColor:color+"33"}}>{text.slice(start,end)}</span>
            <span className="relative"><span className="absolute left-0 top-0 h-4 w-0.5" style={{backgroundColor:color}}>
              <span className="absolute -top-2 left-0 size-2 rounded-full" style={{backgroundColor:color}} />
            </span></span>{text.slice(end)}{"\u200b"}
          </div>
        </div>;
      })}
      <textarea ref={input} className={surface+" relative resize-y rounded-md outline-offset-[-2px]"} value={text}
        aria-label={block.title+" live text"} readOnly={!editing} rows={Math.min(12, Math.max(3,text.split("\n").length+1))}
        onFocus={track} onSelect={track} onScroll={e => setScroll(e.currentTarget.scrollTop)}
        onBlur={() => { if (editing) live.point(null); }}
        onChange={e => { old.current = e.target.value; live.change(e.target.value); track(); }}
        onCompositionStart={() => live.setComposing(true)} onCompositionEnd={() => live.setComposing(false)} />
    </div>
    {editing && <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
      <span>Changes save automatically. Teammates can see your selection.</span>
      {live.error && <span role="alert" className="text-destructive">{live.error}</span>}
      {live.draft !== null && !live.draft.trim() && <span>Enter some text to save this note.</span>}
      {live.dirty && !live.saving && <Button size="sm" variant="outline" onClick={live.finish}>Discard draft</Button>}
      <Button size="sm" disabled={live.dirty} onClick={live.finish}>Done editing</Button>
    </div>}
  </div>;
}
