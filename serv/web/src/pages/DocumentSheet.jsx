import { WhoCanSee } from "@/components/WhoCanSee";
import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { ScheduledUpdates, initialUpdates, updateProblem } from "./ScheduledUpdates";
import { MaintenanceReplay } from "./MaintenanceReplay";
import { historyTime } from "./DocumentHistoryTrack";
import { DocumentWorkspace } from "./DocumentWorkspace";
import { useTimeline } from "./documentTimeline";

import { ImageBlock, ImageEditor, PhotoIcon, RecordSaveError } from "./DocumentMedia";
import { DocumentRecords } from "./DocumentRecords";
import { NewTable } from "./RecordSettings";
import { BookOpenText, Table2, ArrowRightLeft, CalendarClock, Ellipsis, RefreshCw, Repeat } from "@/components/icons";
import { Button, RowButton } from "@/components/ui/button";
import { Block, chartView } from "./DocumentBlock";
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetDescription } from "@/components/ui/sheet";
import { GraphQLBlock } from "@/components/graphql/GraphQLBlock";
import { scheduleDocumentReport, weekDays } from "../services/mission";
import { requestDocument, watchDocument } from "../services/agent";
import { LiveStatus, LiveNote, useLiveDocument } from "./DocumentLive";
import { completedPeriods, DocumentComparison, OtherReport, ReportReview } from "./DocumentComparison";
import { DocumentMaintenance, SaveCheckpoint } from "./DocumentMaintenance";
import { DocumentSharing, accessLabel } from "./DocumentSharing";
import { SelectNoteText } from "./DocumentSelection";
import { DocumentAction, DocumentTable } from "./DocumentActions";
import { DocumentPlanBlock, DocumentPlanEditor } from "./DocumentPlans";
import "./documents.css";

const DocumentHistory = React.lazy(() => import("./DocumentHistory"));
const Spreadsheet = React.lazy(() => import("./Spreadsheet"));
const stamp = (value) => new Date(value).toLocaleString();

function Control({ block, value, onChange }) {
  const { type, options } = block.control;
  if (!onChange) return <p className="break-words text-sm">{typeof value === "boolean" ? (value ? "Yes" : "No") : String(value)}</p>;
  const field = { "aria-label": block.title, compact: true, className: "max-w-sm" };
  if (type === "select") {
    return <Select compact aria-label={block.title} className="w-full max-w-sm" value={value} onChange={(e) => onChange(e.target.value)}>
      {options.map((option) => <option key={option} value={option}>{option}</option>)}
    </Select>;
  }
  if (type === "checkbox") {
    return <Input aria-label={block.title} type="checkbox" checked={value} onChange={(e) => onChange(e.target.checked)} />;
  }
  if (type === "text") {
    return <Input {...field} type="text" maxLength={256} value={value} onChange={(e) => onChange(e.target.value)} />;
  }
  return <Input {...field} type="number" step={type === "integer" ? 1 : "any"} value={value}
    onChange={(e) => onChange(e.target.value === "" ? "" : e.target.valueAsNumber)} />;
}

function invalidInputs(doc, period, inputs) {
  if (period) {
    const days = (Date.parse(period.to) - Date.parse(period.from)) / 86400000;
    if (!(days >= 1 && days <= 31)) return "Choose a date range of 1 to 31 days.";
  }
  for (const { title, control } of doc.blocks) {
    if (!control) continue;
    const value = inputs[control.variable];
    if (control.type === "integer" && (!Number.isInteger(value) || value < -2147483648 || value > 2147483647)) {
      return `Enter a whole number from −2147483648 to 2147483647 for “${title}”.`;
    }
    if (control.type === "number" && !Number.isFinite(value)) return `Enter a number for “${title}”.`;
    if (control.type === "text" && new TextEncoder().encode(value).length > 256) return `Shorten the text for “${title}”.`;
  }
  return "";
}

export function Results({ view, live, staged, target, workspace, onSelect, onRevise, saveRecord, draft, onDraft, onRemove, inputs = view.snapshot.inputs, onInput, patches, onSheet, onApplied, onFailure, canPage }) {
  const { document: doc, snapshot } = view;
  const focus = target?.id===doc.id && target.revision===doc.revision ? target : null;
  const [selecting, setSelecting] = React.useState(() => focus?.end ? focus.block : "");
  const [tables, setTables] = React.useState({});
  const [activeBlock, setActiveBlock] = React.useState("");
  const anchor = React.useRef(null);
  React.useLayoutEffect(() => {
    anchor.current?.scrollIntoView?.({block:"center"});
  }, [focus]);
  return (
    <div className="doc-results grid min-w-0 grid-cols-[minmax(0,1fr)] gap-6">
      {(!workspace || snapshot.mode === "frozen" || snapshot.period) && <p className="doc-result-stamp text-xs text-muted-foreground">
        {!workspace && <>{snapshot.mode === "frozen" ? "Frozen report" : "Live results"} · Revision {doc.revision} · {stamp(snapshot.finished_at)}</>}
        {workspace && snapshot.mode === "frozen" && <>
          {view.access?.role==="owner" && snapshot.checkpoint?.label || "Saved report"} · {historyTime(snapshot.finished_at)}
        </>}
        {snapshot.period && <span>{(!workspace || snapshot.mode === "frozen") && " · "}{snapshot.period.from} to {snapshot.period.to} (exclusive)</span>}
      </p>}
      {doc.blocks.map((block) => {
        const result = snapshot.results[block.source];
        const attach = !block.plan && onSelect && ((location={}, edit=false) => onSelect({
          id:doc.id, revision:doc.revision, block:block.id, ...location, edit,
          grant:view.access?.grant, inputs:snapshot.inputs, period:snapshot.period,
        }, doc.title+" · "+(block.title || block.id)));
        const peers = live?.cursors.filter(peer => peer.block === block.id) || [];
        const chart = block.kind === "chart" && result?.rows?.length ? chartView(block,result) : null;
        const chartToggle = workspace && chart?.canChart;
        const canExplain = !staged && !!(view.access?.role && doc.id && doc.revision);
        const canEditInChat = !!onRevise && !view.access?.no_chat_edit?.includes(block.id) &&
          (!view.access?.limited || block.kind === "markdown" || block.kind === "records" || (block.sheet && !block.source));
        const hasActions = onRevise || attach || chartToggle || canExplain;
        const activeNote = onRevise && live && block.kind === "markdown";
        const editLive = activeNote && <Button size="sm" variant="ghost" disabled={!live.session}
          onClick={() => live.begin(block.id)}>Edit live</Button>;
        const actions = <>
          {workspace && editLive}
          {canExplain && <WhoCanSee showLabel={workspace}
            key={[doc.revision, view.capture, view.access.grant, view.access.visibility].join("/")}
            load={signal => requestDocument({ action: "visibility", id: doc.id, revision: doc.revision,
              block: block.id, capture: view.capture || undefined }, signal)} />}
          {chartToggle && <Button size="sm" variant="ghost" onClick={() => setTables(previous => ({...previous,[block.id]:!previous[block.id]}))}>
            {tables[block.id] ? "Show chart" : "Show table"}
          </Button>}
          {onRevise && !(view.access?.limited && (block.image || block.plan || (block.source && !block.title))) && <Button size="sm" variant="ghost" onClick={() => onRevise(block)}>{block.plan ? "Edit plan criteria" : block.image ? "Edit image" : block.kind === "markdown" && !live ? "Edit text" : "Rename"}</Button>}
          {onRemove && (block.image || block.records || block.plan) && <Button size="sm" variant="ghost" onClick={() => onRemove(block)}>Delete {block.plan ? "plan comparison" : block.image ? "image" : "table"}</Button>}
          {attach && <>
            <Button size="sm" variant="ghost" onClick={() => attach()}>{workspace ? "Ask privately" : "Attach section"}</Button>
            {canEditInChat && <Button size="sm" variant="ghost" onClick={() => attach({}, true)}>Edit in chat</Button>}
            {block.kind === "markdown" && <Button size="sm" variant="ghost" onClick={() => setSelecting(block.id)}>Select text</Button>}
          </>}
        </>;
        const title = block.image ? "" : block.title || (block.kind !== "markdown" && (block.field || block.id));
        return (
          <section key={block.id} data-doc-block={block.id} data-kind={block.kind} data-block-active={workspace && activeBlock === block.id || undefined}
            onPointerDown={workspace && hasActions ? event => {
              if (event.pointerType === "touch" || event.pointerType === "pen") setActiveBlock(block.id);
            } : undefined}
            data-agent-change={view.origin?.checkpoint?.source==="agent" && view.origin.checkpoint.blocks?.includes(block.id) || undefined} ref={focus?.block===block.id ? anchor : null}
            className={"grid min-w-0 grid-cols-[minmax(0,1fr)] gap-2" + (focus?.block===block.id ? " rounded-md ring-2 ring-brand/40 ring-inset p-2" : "")}>
            {(title || hasActions) && <div className="doc-block-heading flex items-center justify-between gap-2">
              {title && <h3 className="font-semibold">{title}</h3>}
              {hasActions && <div className="doc-block-actions flex flex-wrap justify-end gap-1">
                {!workspace && editLive}
                {workspace ? <details name="document-block-actions" className="doc-block-menu"
                  onClick={event => {
                    if (event.target.closest("button")) {
                      event.currentTarget.open = false;
                      event.currentTarget.querySelector("summary").focus();
                    }
                  }}
                  onKeyDown={event => {
                    if (event.key === "Escape" && event.currentTarget.open) {
                      event.stopPropagation();
                      event.currentTarget.open = false;
                      event.currentTarget.querySelector("summary").focus();
                    }
                  }}>
                  <summary aria-label={"Actions for " + (title || block.title || block.id)} title="Section options"><Ellipsis size={17}/></summary>
                  <div>{actions}</div>
                </details> : actions}
              </div>}
            </div>}
            {selecting===block.id && block.kind==="markdown" && !live?.active ? (
              <SelectNoteText initial={focus?.block===block.id ? focus : null} key={doc.revision} block={block} attach={attach} canEdit={canEditInChat} close={()=>setSelecting("")}/>
            ) : live && block.kind === "markdown" && (live.active === block.id || peers.length) ? (
              <LiveNote block={block} live={live} peers={peers} />
            ) : block.image ? (
              <ImageBlock view={view} block={block} onFailure={onFailure}/>
            ) : block.plan ? (
              <DocumentPlanBlock key={JSON.stringify([doc.id, doc.revision, view.head, view.capture, view.access?.grant, view.access?.visibility])}
                doc={doc} block={block} frozen={Boolean(view.capture || snapshot.mode !== "live" || view.head && view.head !== doc.revision)} onFailure={onFailure} />
            ) : block.records ? (
              <DocumentRecords view={view} block={block} save={(!draft || draft===block.id) && saveRecord} onDraft={onDraft} onFailure={onFailure}/>
            ) : block.form ? (
              <DocumentAction key={JSON.stringify(block.form)} block={block} doc={doc} disabled={!onApplied} onApplied={onApplied} onFailure={onFailure} />
            ) : block.page_size && result?.rows?.length && !view.capture && onFailure ? (
              <DocumentTable key={snapshot.execution_id} block={block} view={view} result={result} onFailure={onFailure} disabled={!canPage} />
            ) : block.sheet ? (
              <React.Suspense fallback={<p role="status">Opening spreadsheet…</p>}>
                <Spreadsheet key={live ? doc.id : doc.revision} block={block} workspace={workspace} initialCell={focus?.block===block.id ? focus.cell : undefined} onSelect={attach} allowChatEdits={canEditInChat} peers={peers} live={live} rows={result?.rows} saved={snapshot.sheets?.[block.id]}
                  patch={patches?.[block.id]} onChange={onSheet && ((patch) => onSheet(block.id, patch))} />
              </React.Suspense>
            ) : block.control ? (
              <Control block={block} value={inputs[block.control.variable]}
                onChange={onInput && ((value) => onInput(block.control.variable, value))} />
            ) : <Block block={block} result={result} chart={chart} showChartTable={tables[block.id]} workspace={workspace} />}
            {snapshot.cached_at?.[block.source] && <p className="text-xs text-muted-foreground">Cached from {stamp(snapshot.cached_at[block.source])}</p>}
            {result?.at_limit && (!block.page_size || view.capture || !onFailure) && <p className="text-xs">Query limit reached. Showing {result.limit} rows.</p>}
          </section>
        );
      })}
      {(!workspace || doc.definitions?.length>0) && <details className="doc-evidence min-w-0 text-xs text-muted-foreground">
        <summary className="cursor-pointer">Execution details and queries</summary>
        {view.origin && <p className="mt-3 break-words">Revision saved {stamp(view.origin.created_at)} by member {view.origin.author}{view.origin.run && ` · Chat run ${view.origin.run}`}</p>}
        <p className="mt-3 break-all font-mono">{snapshot.execution_id}</p>
        <p>Started {stamp(snapshot.started_at)} · Finished {stamp(snapshot.finished_at)}</p>
        {doc.definitions?.map(({ id, query }) => (
          <div key={id} className="my-3 grid gap-1">
            <p>{snapshot.results[id].source} · {id} · {snapshot.results[id].rows.length} rows</p>
            <GraphQLBlock value={query} />
          </div>
        ))}
      </details>}
    </div>
  );
}

// Keep result bodies local to this open sheet. A selection supersedes any
// in-flight read. Neither an identity change nor a late completion can
// repopulate another operator's view.
export function DocumentSheet({ target, onClose, onSelect, writable, workspace = false }) {
  const [list, setList] = React.useState([]);
  const [view, setView] = React.useState(null);
  const [comparison, setComparison] = React.useState(null);
  const [historyPoint,setHistoryPoint]=React.useState();
  const [historyBar,setHistoryBar]=React.useState(null);
  const [startPoint,setStartPoint]=React.useState();
  const [replaying, setReplaying] = React.useState(false);
  const [reportPage, setReportPage] = React.useState({});
  const reports = reportPage.captures || [];
  const [period, setPeriod] = React.useState(null);
  const [inputs, setInputs] = React.useState();
  const [patches, setPatches] = React.useState({});
  const [editing, setEditing] = React.useState(null);
  const [insert,setInsert] = React.useState(null);
  const [recordDraft,setRecordDraft] = React.useState("");
  const sheetDraft = Object.keys(patches).length > 0;
  const staged = Boolean(editing || insert || recordDraft || sheetDraft);
  const [pending, setPending] = React.useState("");
  const busy = Boolean(pending);
  const changing = pending === "change";
  const debounce = React.useRef(null);
  const [error, setError] = React.useState("");
  const active = React.useRef(null);

  const clearAccess = React.useCallback((e) => {
    if (![401,403,404].includes(e.status)) return;
    active.current?.abort();
    clearTimeout(debounce.current);
    setPending("");
    setView(null);
    setComparison(null);
    setList([]);
    setReportPage({});
    setReplaying(false);
    setPatches({});
    setEditing(null);
    setInsert(null);
    setRecordDraft("");
    setInputs(undefined);
    setPeriod(null);
    setError("Document unavailable");
  }, []);
  const load = React.useCallback(async (command, { compare = false, overrides, reopen } = {}) => {
    clearTimeout(debounce.current);
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    const { signal } = controller;
    setComparison(null);
    setReplaying(false);
    let committed = false;
    setPending(command?.action || "list");
    setError("");
    try {
      let response = await requestDocument(command, signal);
      if (signal.aborted) return;
      if (command?.action === "maintenance" || command?.action === "edit" || command?.action === "restore") {
        // The revision has committed. Do not resubmit if reloading fails.
        committed = true;
        setInsert(null);
        setRecordDraft("");
        setPatches({});
        setEditing(null);
        setView(response);
        setPeriod(response.snapshot.period);
        setInputs(response.snapshot.inputs);
        if (overrides) {
          response = await requestDocument({ action: "live", id: command.id, revision: response.document.revision, ...overrides }, signal);
        }
      }
      if (signal.aborted) return;
      if (!command) {
        setList(response);
        setView(null);
      } else if (compare) {
        setComparison({...response, reference:command.compare});
      } else {
        // A peer can commit between a successful read or save and history.
        // Keep following the room unless this tab chose an older revision.
        const keepFollowing = prev => command.action === "maintenance" || command.action === "edit" || command.action === "restore" || !command.revision ||
          ((workspace || prev?.access?.collaborative) && prev?.document.id === command.id &&
            prev.document.revision === command.revision && (prev.following || prev.head === command.revision));
        if (command.action !== "change") {
          const history = await requestDocument({ action: "history", id: response.document.id, revision: response.document.revision, capture: response.capture }, signal);
          if (signal.aborted) return;
          setReportPage(history);
          setView(prev => ({ ...response, head: history.head, canSchedule: history.can_schedule, schedule: history.schedule, datedMetrics: history.dated_metrics || [], following: keepFollowing(prev) }));
        } else {
          setView(prev => ({ ...response, following: keepFollowing(prev) }));
        }
        setPeriod(response.snapshot.period);
        setInputs(response.snapshot.inputs);
        if (reopen) {
          const result = await requestDocument({action:"compare",id:command.id,revision:command.revision,capture:command.capture,compare:reopen},signal);
          if (!signal.aborted) setComparison({...result,reference:reopen});
        }
      }
    } catch (e) {
      if (signal.aborted) return;
      clearAccess(e);
      if (command?.action === "restore" && e.status===409) {
        setError("Someone changed the document. Open the latest revision before restoring.");
      } else if (command?.action === "edit" && e.status === 409) {
        setError(e.message + " Your draft is still here. Copy any changes you want to keep before opening the latest revision.");
        try {
          const status = await requestDocument({action:"status", id:command.id, revision:command.revision}, signal);
          if (!signal.aborted) setView(prev => prev && status.head > prev.head ? {...prev, head:status.head} : prev);
        } catch (checkError) { if (!signal.aborted) clearAccess(checkError); }
      } else setError(e.message);
    } finally {
      if (!signal.aborted) setPending("");
    }
    return committed;
  }, [clearAccess,workspace]);

  React.useEffect(() => {
    setPatches({});
    setEditing(null);
    setInsert(null);
    setRecordDraft("");
    void load(target.id ? { action: target.capture ? "frozen" : "live", id: target.id, revision: target.revision, capture: target.capture, inputs:target.inputs, period:target.period } : null, {reopen:target.compare});
    return () => {
      clearTimeout(debounce.current);
      active.current?.abort();
    };
  }, [load, target.id, target.revision, target.capture, target.inputs, target.period, target.compare]);

  // Refresh shared titles when returning to the list. A list holds no
  // grant of its own and a single row can be revoked independently.
  React.useEffect(() => {
    if (view || busy || !list.some(item => item.role && item.role !== "owner")) return;
    const update = () => { setList([]); void load(null); };
    window.addEventListener("focus", update);
    return () => window.removeEventListener("focus", update);
  }, [view, list, busy, load]);

  const doc = view?.document;
  const frozen = Boolean(view?.capture);
  const ref = { id: doc?.id, revision: doc?.revision };
  const alternatives = reports.filter(r => r.revision === doc?.revision && r.id !== view?.capture);
  const compareReport = (compare) => load({...ref, action:"compare", capture:view.capture, compare}, {compare:true});
  async function askChange(change) {
    const controller = new AbortController();
    active.current?.abort();
    active.current = controller;
    setPending("ask");
    try {
      let compare = comparison.reference;
      if (!compare) {
        const saved = await requestDocument({...ref,action:"capture",capture:view.capture,digest:comparison.snapshot.digest},controller.signal);
        if (controller.signal.aborted) return;
        compare = {...ref,capture:saved.capture};
      }
      onSelect({...ref,capture:view.capture,block:change.block,compare},doc.title+" · "+change.title);
    } catch (e) {
      if (controller.signal.aborted) return;
      clearAccess(e);
      setError(e.status===409 ? "The data changed. Compare again before saving." : e.message);
    } finally {
      if (!controller.signal.aborted) setPending("");
    }
  }
  const role = view?.access?.role || "owner";
  const owner = role === "owner";
  const canWrite = writable && (owner || role === "editor");
  const limited = view?.access?.limited;
  const [updateError, setUpdateError] = React.useState(false);
  const invalid = doc && !frozen && invalidInputs(doc, period, inputs);
  const applyLive = React.useCallback((next) => {
    setView({ ...next, following: true });
    setInputs(next.snapshot.inputs);
    setPeriod(next.snapshot.period);
    setComparison(null);
  }, []);
  const room = useLiveDocument({followAgent:workspace,view:replaying && !workspace ? null : view, setView: applyLive,
    paused:busy || staged || Boolean(invalid) || replaying || frozen || Boolean(workspace && view && !view.following && view.head>doc.revision),
    inputs, period, onFailure:clearAccess});
  const live= !replaying && !frozen && (view?.following || doc?.revision===view?.head) ? room : null;
  // Private workspaces also receive capture-only invalidations. Keep the
  // controls and any in-progress edits intact while refreshing metadata.
  const latest=room?.latest;
  const timeline=useTimeline(owner ? view : null, reportPage, latest, room?.head, workspace, clearAccess);
  const lastCapture=React.useRef();
  // For same-revision reports, refresh the live results once when the
  // committed capture changes. Do not repoint an open historical view.
  React.useEffect(()=>{
    if (!workspace || !owner || !doc || !room?.session || !latest || busy || staged || room?.dirty || room?.active || room?.cellFocused || invalid || replaying || frozen || comparison) return;
    const previous=lastCapture.current;
    lastCapture.current={id:doc.id,revision:doc.revision,latest};
    if (previous?.id===doc.id && previous.revision===doc.revision && previous.latest!==latest && room.head===doc.revision && view.following)
      void load({action:"live",id:doc.id,inputs,period});
  },[workspace,owner,doc,room,latest,busy,staged,invalid,replaying,frozen,comparison,view,load,inputs,period]);
  React.useEffect(()=>{
    if (!workspace || !owner || !doc || frozen || replaying || reportPage.head===doc.revision && latest===reportPage.captures?.[0]?.id) return;
    const ac=new AbortController();
    requestDocument({id:doc.id,revision:doc.revision,action:"history"},ac.signal).then(page=>{
      if(!ac.signal.aborted) setReportPage(page);
    }).catch(e=>{if(!ac.signal.aborted) clearAccess(e);});
    return ()=>ac.abort();
  },[workspace,owner,doc?.id,doc?.revision,latest,frozen,replaying,clearAccess]);
  const dirty = staged || Boolean(live?.dirty);
  const writing = Boolean(live?.active);
  // Check version and authorization without polling business data. Never
  // replace a collaborator's draft, even when a newer head is available.
  React.useEffect(() => {
    setUpdateError(false);
    if (!doc || !view.access) return;
    const controller = new AbortController();
    let checking = false;
    const check = async () => {
      if (checking || controller.signal.aborted) return;
      checking = true;
      try {
        const status = await requestDocument({action:"status", id:doc.id, revision:doc.revision}, controller.signal);
        if (controller.signal.aborted) return;
        if (status.access?.role !== role || status.access?.grant !== view.access.grant ||
            status.access?.visibility !== view.access.visibility) {
          clearAccess({status:403});
          return;
        }
        setUpdateError(false);
        setView(prev => prev && prev.document.id === doc.id && prev.document.revision === doc.revision && !prev.access?.collaborative
          ? {...prev, access:status.access, head:Math.max(status.head, prev.head)} : prev);
      } catch (e) {
        if (!controller.signal.aborted) { clearAccess(e); setUpdateError(true); }
      } finally { checking = false; }
    };
    const timer = window.setInterval(check, 10000);
    window.addEventListener("focus", check);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      window.removeEventListener("focus", check);
    };
  }, [doc?.id, doc?.revision, view?.access?.grant, view?.access?.visibility, role, clearAccess]);
  const change = (nextPeriod, nextInputs) => {
    clearTimeout(debounce.current);
    active.current?.abort();
    setInputs(nextInputs);
    setPeriod(nextPeriod);
    setError("");
    const same = nextPeriod?.from === view.snapshot.period?.from && nextPeriod?.to === view.snapshot.period?.to &&
      Object.entries(nextInputs || {}).every(([name, value]) => value === view.snapshot.inputs[name]);
    if (same || invalidInputs(doc, nextPeriod, nextInputs)) {
      setPending("");
      return;
    }
    setPending("change");
    debounce.current = setTimeout(() => {
      void load({ ...ref, action: "change", period: nextPeriod, inputs: nextInputs });
    }, 250);
  };
  const locked = (busy && !changing) || writing;
  const current = !busy && !frozen && doc?.revision === view?.head;
  const follow = !replaying && !frozen && doc && view.head === doc.revision && doc.blocks.some(b => b.subscribe);
  const liveKey = follow ? JSON.stringify({ ...ref, period:view.snapshot.period, inputs:view.snapshot.inputs }) : "";
  const [streamError, setStreamError] = React.useState(false);
  const [retry, setRetry] = React.useState(0);
  const [changed, setChanged] = React.useState(false);
  React.useEffect(() => {
    setChanged(false);
    setStreamError(false);
    if (!liveKey) return;
    const controller = new AbortController();
    const ended = e => {
      if (controller.signal.aborted) return;
      if (e) clearAccess(e);
      setStreamError(true);
      // A closed stream can mean a revoked grant. Recheck through a scoped read.
      setChanged(true);
    };
    watchDocument(JSON.parse(liveKey), controller.signal, () => {
      if (!controller.signal.aborted) setChanged(true);
    }).then(() => ended(), ended);
    return () => controller.abort();
  }, [liveKey, retry, clearAccess]);
  React.useEffect(() => {
    if (!liveKey || busy || invalid || !changed || writing || dirty || live?.cellFocused) return;
    const timeout = setTimeout(() => {
      setChanged(false);
      void load({action:"live", ...JSON.parse(liveKey)});
    }, 250);
    return () => clearTimeout(timeout);
  }, [liveKey, busy, changed, invalid, load, writing, dirty, live?.cellFocused]);
  const refresh = () => load({ action:"live", ...ref, period, inputs });
  const canRevise = canWrite && !writing && current && !dirty && !error && !invalid;
  const chat = !frozen && !writing && !dirty && !busy && !invalid && !error && onSelect;
  const changeSheet = (id, patch) => {
    setPatches((prev) => {
      const next = { ...prev };
      if (patch) next[id] = patch;
      else delete next[id];
      return next;
    });
    setError("");
  };
  const saveBlock = () => {
    const {block, title, text} = editing;
    const patch = block.kind === "markdown" && !live
      ? {put:[{...block, title, text}]}
      : {rename:{[block.id]:title}};
    void load({action:"edit", ...ref, patch}, {overrides:inputs || period ? {inputs,period} : undefined});
  };
  const insertBlock = (e,kind) => {
    const menu = e.currentTarget.closest("details");
    if (menu) menu.open = false;
    setInsert(kind);
  };
  const cancelInsert = () => {
    if (!busy) {setInsert(null);setError("");}
  };
  const saveRecord = (block,uploads) => {
    if (busy || writing || !canWrite || frozen || invalid) return false;
    return load({action:"edit", ...ref, patch:{put:[block]}, uploads}, {overrides:inputs || period ? {inputs,period} : undefined});
  };
  const removeBlock = block => {
    if (window.confirm("Delete “"+block.title+"” from this document?")) {
      void load({action:"edit", ...ref, patch:{remove:[block.id]}}, {overrides:inputs || period ? {inputs,period} : undefined});
    }
  };
  const saveSheets = () => {
    const overrides = inputs || period ? { period, inputs } : undefined;
    const sheets = Object.entries(patches).map(([id, patch]) => ({ id, ...patch }));
    void load({ action: "edit", ...ref, session: live?.session, patch: { sheets } }, { overrides });
  };
  // A cell is committed by Enter, paste, format, fill or blur. Coalesce
  // adjacent changes and retain the patch if the server reports a conflict.
  React.useEffect(() => {
    if (!live?.session || !sheetDraft || editing || busy || invalid || error || live.cellFocused) return;
    const timer = setTimeout(saveSheets, 200);
    return () => clearTimeout(timer);
  }, [live?.session, live?.cellFocused, sheetDraft, editing, busy, invalid, error, patches, inputs, period, doc?.revision]);
  const documentSettings = doc && (
    <div className={workspace ? "doc-settings" : "contents"}>
      {owner && writable && (frozen || doc.revision === view.head) &&
        <DocumentSharing workspace={workspace} key={doc.id+"-"+doc.revision+"-"+(view.capture||"")} doc={doc} capture={view.capture} privateOnly={view.access?.private_only} disabled={busy || dirty || writing || Boolean(error)} onFailure={clearAccess}
          onLive={() => setView(prev => prev && ({...prev, access:{...prev.access, collaborative:true}}))} />}
      {owner && writable && !frozen && doc.revision===view.head &&
        <DocumentMaintenance workspace={workspace} key={"maintenance-"+doc.id+"-"+doc.revision} doc={doc} initial={view.origin?.maintenance || reportPage.maintenance} canReview={reportPage.can_review_edits}
          disabled={busy || dirty || writing || Boolean(error || invalid)}
          onSave={maintenance=>load({...ref,action:"maintenance",maintenance},{overrides:{period,inputs}})} />}
    </div>
  );
  const reportControls = doc && (
    <fieldset disabled={locked} className="doc-controls flex min-w-0 flex-wrap items-end gap-2 border-b pb-4">
      {!frozen && onSelect && <Button size="sm" variant="ghost" disabled={!chat} onClick={()=>onSelect({
        ...ref, whole:true, grant:view.access?.grant, inputs:view.snapshot.inputs, period:view.snapshot.period,
      },doc.title)}><BookOpenText size={16}/>{workspace ? "Ask privately about document" : "Attach whole document"}</Button>}
      {!frozen && canWrite && !limited && <>
        <Button size="sm" variant="ghost" disabled={!canRevise} onClick={e=>insertBlock(e,"table")}><Table2 size={16}/>Add table</Button>
        <Button size="sm" variant="ghost" disabled={!canRevise} onClick={e=>insertBlock(e,"image")}><PhotoIcon/>Add image</Button>
        <Button size="sm" variant="ghost" disabled={!canRevise} onClick={e=>insertBlock(e,"plan")}><ArrowRightLeft size={16}/>Add Compare plans</Button>
      </>}
      {!workspace && <Button size="sm" variant="ghost" disabled={dirty} onClick={() => load(null)}>All documents</Button>}
      {(!workspace || !owner) && <Button size="sm" variant="outline" disabled={dirty || doc.revision <= (view.access?.from_revision || 1)} onClick={() => load({ action: "live", ...ref, revision: doc.revision - 1 })}>Previous</Button>}
      {(!workspace || !owner) && doc.revision < view.head && <Button size="sm" variant="outline" disabled={dirty} onClick={() => load({ action: "live", id: doc.id })}>Latest · {view.head}</Button>}
      {owner && !workspace && <Button size="sm" variant="outline" disabled={dirty || busy} onClick={()=>setReplaying(true)}>Time travel</Button>}
      {reports.length > 0 && !workspace && (
        <Select compact disabled={dirty} aria-label="Saved reports" value={view.capture || ""} onChange={(e) => {
          const report = reports.find((item) => item.id === e.target.value);
          void load(report ? { action: "frozen", id: doc.id, capture: report.id, revision: report.revision } : { ...ref, action: "live" });
        }}>
          <option value="">Live results</option>
          {frozen && !reports.some(r=>r.id===view.capture) && <option value={view.capture}>Revision {doc.revision} · {stamp(view.snapshot.finished_at)}</option>}
          {reports.map((item) => <option key={item.id} value={item.id}>Revision {item.revision} · {stamp(item.created_at)}</option>)}
        </Select>
      )}
      {!frozen && period && <div className="doc-dates flex flex-wrap gap-3">
        {["from", "to"].map((key) => <label key={key} className="grid gap-1 text-xs">{key === "from" ? "Start" : "End (exclusive)"}
          <Input compact type="date" value={period[key]} onChange={(e) => change({ ...period, [key]: e.target.value }, inputs)} />
        </label>)}
      </div>}
      {frozen ? owner && <Button size="sm" onClick={() => compareReport()}>{workspace && <ArrowRightLeft size={16}/>}Compare with current data</Button> : <>
        <Button size="sm" variant="outline" disabled={!!recordDraft || !!insert || Boolean(invalid)} onClick={() => load({ ...ref, action: "live", period, inputs })}>{workspace && <RefreshCw size={16}/>}Refresh</Button>
        {owner && writable && <SaveCheckpoint workspace={workspace} key={"save-"+doc.id+"-"+doc.revision} disabled={dirty || busy || Boolean(invalid || error)}
          onSave={label=>load({ ...ref, action: "capture", period, inputs, digest: view.snapshot.digest, ...(label ? {label} : {}) })} />}
      </>}
      {frozen && owner && alternatives.length > 0 &&
        <Select compact aria-label="Compare with another saved report" value={comparison?.capture || ""}
          onChange={e => e.target.value ? compareReport({...ref,capture:e.target.value}) : setComparison(null)}>
          <option value="">Compare with another saved report</option>
          {alternatives.map(r => <option key={r.id} value={r.id}>{stamp(r.created_at)}</option>)}
        </Select>}
    </fieldset>
  );
  const reportOptions = doc && (
    <>
    {frozen && owner && <OtherReport key={view.capture} view={view} compare={compareReport} disabled={busy} onFailure={clearAccess} />}
    {owner && writable && frozen && doc.period && doc.revision === view.head &&
      <RollingReport key={view.capture} disabled={busy || Boolean(error)}
        onSave={rolling=>load({...ref,action:"rolling",capture:view.capture,rolling})} />}
    {owner && writable && frozen && view.canSchedule && (doc.revision === view.head || initialUpdates(view.schedule?.rule).length>0) &&
      <ReportSchedule page={reportPage} privateOnly={view.access?.private_only} policy={reportPage.maintenance} dated={!!doc.period} datedMetrics={view.datedMetrics} blocks={doc.blocks} key={view.capture + ":" + view.schedule?.version}
        initial={view.schedule} plan={target.schedulePlan?.capture === view.capture ? target.schedulePlan : null} report={{...ref, capture: view.capture}} disabled={busy || Boolean(error)} onFailure={clearAccess} />}
    </>
  );
  const content = (
        <div className="grid min-w-0 content-start gap-5 overflow-auto pr-1" aria-busy={busy}>
          {busy && <p className={pending==="edit" ? "sr-only" : undefined} role="status">{changing ? "Updating filters. Previous results are still visible." : "Loading…"}</p>}
          {(invalid || error) && <p role="alert" className="text-sm text-destructive">{invalid || error}</p>}
          {!doc && !busy && !error && (list.length ? list.map((entry) => (
            <RowButton key={entry.id} className="flex justify-between gap-4 rounded-lg border p-4"
              onClick={() => load(entry.capture ? { action:"frozen", id:entry.id, revision:entry.revision, capture:entry.capture } : {action:"live", id:entry.id})}>
              <span className="font-medium">{entry.title}</span>
              <span className="shrink-0 text-xs text-muted-foreground">{entry.role && accessLabel[entry.role] + " · "}Revision {entry.revision}</span>
            </RowButton>
          )) : <p>Ask the agent to create a document in a private chat.</p>)}
          {doc && <>
            {owner && replaying ? <React.Suspense fallback={<p role="status" data-opening-history>Opening history…</p>}>
              <DocumentHistory timeline={timeline} toolbar={historyBar}
                onOpenReport={workspace && (point=>load({action:"frozen",id:doc.id,revision:point.document.revision,capture:point.capture}))}
                onPoint={workspace ? setHistoryPoint : undefined} startPoint={startPoint} view={view}
                onRestore={writable && ((revision,source)=>load({id:doc.id,action:"restore",revision,restore_revision:source}))}
                onExit={()=>setReplaying(false)} onFailure={clearAccess} />
            </React.Suspense> : <>
            {!workspace && documentSettings}
            {limited && <p className="text-xs text-muted-foreground">
              You see the sections you have access to. {canWrite && "Edits are shared with people who can read that section. "}Questions stay private.
            </p>}
            {!workspace && owner && frozen && view.snapshot.checkpoint && <p className="text-sm break-words">{view.snapshot.checkpoint.label} · {view.snapshot.checkpoint.source}</p>}
            {live && (!workspace || live.active || live.dirty || live.error || live.cursors.length>0 || live.refreshFailed) && <LiveStatus live={live} />}
            {updateError && <p role="status">Could not check for newer revisions. Reconnecting…</p>}
            {!frozen && view.head > doc.revision && <p role="status">Revision {view.head} is available. {dirty && "Saving will check for overlapping changes."}</p>}
            {!workspace && reportControls}
            {frozen && owner && (view.snapshot.review || view.snapshot.window) && <ReportReview view={view} disabled={busy}
              onOpen={() => load({...ref,action:"frozen",capture:view.snapshot.window?.baseline || view.snapshot.review.baseline},{reopen:{...ref,capture:view.capture}})} />}
            {!workspace && reportOptions}
            {comparison && <DocumentComparison before={view} after={comparison} disabled={busy || Boolean(error)}
              onAsk={onSelect && (comparison.capture || writable) && askChange} />}
            {follow && <div className="flex items-center gap-3 text-xs text-muted-foreground">
              {streamError ? <>Live updates stopped. <Button size="inline" variant="quiet" type="button" onClick={() => setRetry(n => n+1)}>Reconnect</Button></> : "Watching for changes"}
            </div>}
            {editing && <section className="grid gap-3 rounded-lg border border-border p-4 text-sm" aria-label="Edit block">
              <label className="grid gap-1">Block title<Input disabled={busy} compact value={editing.title}
                onChange={e => setEditing({...editing, title:e.target.value})} /></label>
              {editing.block.kind === "markdown" && !live && <label className="grid gap-1">Markdown text
                <Textarea disabled={busy} compact rows={5} value={editing.text} onChange={e => setEditing({...editing, text:e.target.value})} />
              </label>}
              <div className="flex gap-2">
                <Button size="sm" disabled={busy || Boolean(invalid) || !(editing.block.kind === "markdown" && !live ? editing.text : editing.title).trim()} onClick={saveBlock}>Save revision</Button>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => { setEditing(null); setError(""); }}>Discard changes</Button>
              </div>
            </section>}
            {sheetDraft && !editing && <div className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-muted p-3">
              <span className="mr-auto text-sm">Unsaved spreadsheet changes</span>
              <Button size="sm" variant="outline" disabled={busy} onClick={() => { setPatches({}); setError(""); }}>Discard changes</Button>
              <Button size="sm" disabled={!canWrite || busy || frozen || Boolean(invalid)} onClick={saveSheets}>Save revision</Button>
            </div>}
            {(error || invalid) && <p className="text-sm">Showing the last successful results.</p>}
            <RecordSaveError.Provider value={insert || recordDraft ? error : ""}>
            <Results target={target} staged={dirty || writing} workspace={workspace} key={doc.id} view={view} live={live} onSelect={chat} inputs={inputs}
              saveRecord={(canRevise || !!recordDraft) && saveRecord} draft={recordDraft}
              onDraft={id=>{setRecordDraft(id);if(!id && recordDraft) setError("");}}
              onRemove={!limited && canRevise && doc.blocks.length>1 && removeBlock}
              onRevise={canRevise && (block => block.image || block.plan ? setInsert(block) : setEditing({block, title:block.title || "", text:block.text || ""}))}
              patches={patches} onSheet={!writing && !editing && !insert && !recordDraft && (current || dirty && !busy) && canWrite && changeSheet}
              canPage={current && !invalid && !error} onFailure={clearAccess}
              onApplied={!writing && current && canWrite && !dirty && !invalid && !error && refresh}
              onInput={!frozen && !locked && !insert && !recordDraft && ((name, value) => change(period, { ...inputs, [name]: value }))} />
            {insert==="table" && <NewTable save={saveRecord} close={cancelInsert}/>}
            {(insert==="image" || insert?.image) && <ImageEditor block={insert?.image && insert} save={saveRecord} close={cancelInsert}/>}
            {(insert==="plan" || insert?.plan) && <DocumentPlanEditor doc={doc} block={insert?.plan ? insert : undefined} busy={busy} save={saveRecord} close={cancelInsert}/>}
            </RecordSaveError.Provider>
            {workspace && !frozen && canWrite && !limited && <div className="record-insert">
              <Button variant="ghost" size="toolbar" type="button" disabled={!canRevise} onClick={e=>insertBlock(e,"table")}><Table2 size={15}/>Add table</Button>
              <Button variant="ghost" size="toolbar" type="button" disabled={!canRevise} onClick={e=>insertBlock(e,"image")}><PhotoIcon size={15}/>Add image</Button>
              <Button variant="ghost" size="toolbar" type="button" disabled={!canRevise} onClick={e=>insertBlock(e,"plan")}><ArrowRightLeft size={15}/>Add Compare plans</Button>
            </div>}
            {comparison && <div className="grid gap-4 border-t pt-4"><h3 className="font-semibold">{comparison.capture ? "Compared report · "+comparison.document.title : "Current data"}</h3><Results view={comparison} /></div>}
            </>}
          </>}
        </div>
  );
  if (workspace) return <DocumentWorkspace timeline={timeline} historyBar={setHistoryBar} tools={doc && !replaying && (!frozen || owner) && <>{reportControls}{documentSettings}{reportOptions}</>}
    openTools={Boolean(target.schedulePlan?.capture && target.schedulePlan.capture === view?.capture)} historyPoint={replaying ? historyPoint : null} view={view} room={room} replaying={replaying} busy={busy} dirty={dirty || writing}
    onClose={onClose} onLatest={()=>{
      if (replaying && !frozen && doc.revision===view.head && !(room?.head>doc.revision)) setReplaying(false);
      else void load({action:"live",id:doc.id});
    }}
    onTravel={point=>{setHistoryPoint(null);setStartPoint(point);setReplaying(true);}}>
    {content}
  </DocumentWorkspace>;
  return (
    <Sheet open onOpenChange={(open) => { if (!open && (!dirty || window.confirm("Discard unsaved changes?"))) onClose(); }}>
      <SheetContent className="grid w-[min(95vw,50rem)] grid-rows-[auto_minmax(0,1fr)] gap-4 sm:w-[min(95vw,50rem)]">
        <SheetHeader>
          <SheetTitle>{doc?.title || "Documents"}</SheetTitle>
          <SheetDescription>{doc ? owner ? "Your document" : "Shared with you · " + accessLabel[role] : "Your documents and shared work"}</SheetDescription>
        </SheetHeader>
        {content}
      </SheetContent>
    </Sheet>
  );
}

function PeriodOptions() {
  return Object.entries(completedPeriods).map(([key,title])=><option key={key} value={key}>{title}</option>);
}

function RollingReport({disabled,onSave}) {
  const [rolling,setRolling]=React.useState("last_week");
  return <details className="rounded-lg border p-3 text-sm">
    <summary className="cursor-pointer font-medium"><Repeat className="doc-menu-icon" size={16}/>Compare completed periods</summary>
    <p className="my-2">Save two private reports using the reporting calendar and these filters. Each period is compared with the one before it.</p>
    <fieldset className="flex flex-wrap items-center gap-2" disabled={disabled}>
      <Select compact aria-label="Completed period" value={rolling} onChange={e=>setRolling(e.target.value)}><PeriodOptions /></Select>
      <Button size="sm" onClick={()=>onSave(rolling)}>Save both periods</Button>
    </fieldset>
  </details>;
}

function localScheduleDeadline(value) {
  const date = new Date(value || "");
  if (!Number.isFinite(date.getTime())) return "";
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

function ReportSchedule({ page, privateOnly, policy, report, blocks, disabled, onFailure, initial, plan, dated, datedMetrics }) {
  const [rolling,setRolling]=React.useState(initial?.rolling || "");
  const metrics = blocks.filter(b => b.kind === "metric" && (!rolling || datedMetrics.includes(b.id)));
  const notes = blocks.filter(b => b.kind === "markdown");
  const [current, setCurrent] = React.useState(initial);
  const [confirmed, setConfirmed] = React.useState(false);
  const stale = plan && !confirmed && plan.version !== current?.version;
  const proposal = stale || confirmed ? null : plan;
  const action = proposal?.action;
  const toggle = action === "pause" || action === "resume";
  const renewing = !action && current?.status === "expired";
  const rule = initial?.rule;
  const [metric,setMetric] = React.useState(rule?.metric || "");
  const [operator,setOperator] = React.useState(rule?.operator || "changed");
  const [threshold,setThreshold] = React.useState(rule?.threshold || "");
  const [decision,setDecision] = React.useState(rule?.decision || "");
  const [live,setLive] = React.useState(Boolean(rule?.live));
  const [updates,setUpdates]=React.useState(()=>initialUpdates(rule));
  const allowUpdates=policy?.refresh==="scheduled" && ["review","direct"].includes(policy?.edits);
  const [investigate,setInvestigate] = React.useState(Boolean(rule?.investigate));
  const editing=Boolean(metric && investigate && updates.length);
  const [recipients, setRecipients] = React.useState((initial?.recipients || []).join(", "));
  // Re-enabling updates can restore a selection while the form has new
  // recipients. Keep the recipient field editable so this can be resolved.
  const conflict=editing && Boolean(recipients.trim());
  const problem=editing && updateProblem(updates,blocks);
  const cron = proposal?.cron || initial?.cron || "0 9 * * *";
  const simple = /^(\d{1,2}) (\d{1,2}) \* \* (\*|1-5|[0-6])$/.exec(cron);
  const [custom, setCustom] = React.useState(cron);
  const monthly = /^(\d{1,2}) (\d{1,2}) 1 \* \*$/.exec(cron);
  const [day, setDay] = React.useState(simple?.[3] || (monthly ? "monthly" : "custom"));
  const parts = simple || monthly;
  const [time, setTime] = React.useState(parts ? parts[2].padStart(2,"0")+":"+parts[1].padStart(2,"0") : "09:00");
  const [zone, setZone] = React.useState(() => proposal?.timezone || initial?.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
  const [endDate, setEndDate] = React.useState(() => localScheduleDeadline(initial?.expires_at));
  const [endChanged, setEndChanged] = React.useState(false);
  const deadlineHelp = React.useId();
  const [saving, setSaving] = React.useState(false);
  const [message, setMessage] = React.useState("");
  const [error, setError] = React.useState("");
  const proposedRule = metric ? {metric, operator, threshold:operator==="changed" ? undefined : threshold,
    decision:decision || undefined, investigate, live:investigate && !editing && live || undefined,
    ...(editing && (updates.length===1 && updates[0].cell===undefined && !initial?.rule?.updates
      ? {maintain:updates[0].block} : {updates}))} : undefined;
  const timedReport = !rolling && !proposedRule && !recipients.trim();
  const deadline = endDate ? new Date(!endChanged && current?.expires_at || endDate) : null;
  const invalidEnd = !toggle && (Boolean(deadline && (!timedReport || !(deadline.getTime() > Date.now()))) ||
    Boolean(current?.expires_at && !deadline));
  const invalid=conflict || (privateOnly && !toggle && !!recipients.trim()) || invalidEnd || Boolean(problem) || !zone.trim() || Boolean(metric && operator!=="changed" && (!threshold || operator.endsWith("_pct") && Number(threshold)<0));
  async function schedule() {
    const [hour, minute] = time.split(":").map(Number);
    setSaving(true);
    setError("");
    setMessage("");
    try {
      const members = recipients.split(/[,;\n]/).map(value => value.trim()).filter(Boolean);
      const watch = await scheduleDocumentReport({
        ...report, rule:proposedRule, rolling: rolling || undefined, expected: current?.version, recipients: members.length ? members : undefined,
      }, { cron: day === "custom" ? custom.trim() : `${minute} ${hour} ${day==="monthly" ? "1 * *" : "* * "+day}`, timezone: zone.trim() },
      renewing ? "resume" : action, !toggle && deadline ? deadline.toISOString().replace(".000Z", "Z") : undefined);
      if (!watch?.id) throw new Error("Could not save this schedule.");
      setConfirmed(true);
      setCurrent(null);
      const history = await requestDocument({ ...report, action: "history" });
      if (history.schedule) {
        setCurrent(history.schedule);
        setRecipients((history.schedule?.recipients || []).join(", "));
        setEndDate(localScheduleDeadline(history.schedule?.expires_at));
        setEndChanged(false);
      }
      if (watch.enabled === false || watch.status === "paused") {
        setMessage(action === "pause" ? "Schedule paused." : "Schedule saved. It’s still paused. Resume it in Watches.");
      } else {
        const savedDeadline = history.schedule?.expires_at || (toggle ? current?.expires_at : deadline);
        if (savedDeadline && (!watch.next_fire_at || !(new Date(watch.next_fire_at) < new Date(savedDeadline)))) {
          setMessage("Schedule saved. No run is scheduled before the end time.");
        } else {
          setMessage(watch.next_fire_at ? `Next report on ${stamp(watch.next_fire_at)}. Manage it in Watches.` : "Schedule saved. Check its status in Watches.");
        }
      }
    } catch (e) {
      onFailure(e);
      setError(e.message);
    } finally {
      setSaving(false);
    }
  }
  return <details open={plan ? true : undefined} className="rounded-lg border border-border p-3 text-sm">
    <summary className="cursor-pointer font-medium"><CalendarClock className="doc-menu-icon" size={16}/>Schedule this report</summary>
    <p className="my-2">Each run keeps these filters. {rolling ? "It saves the last two completed periods using the reporting calendar in the schedule’s time zone." : "It saves a report for the same dates."} Edits outside this schedule pause the next run. Saving again replaces this report’s schedule.</p>
    <p className="my-2"><a className="underline" href="/user/agent?permissions=job">Ask what access this job needs</a></p>
    {stale && <p role="alert">This proposal is out of date. Reopen the report from Documents to review the current schedule.</p>}
    {current?.cron && <p className="mb-2">{current.status === "expired" ? "Expired" : current.enabled ? "Active" : "Paused"} · {current.cron} · {current.timezone}
      {current.expires_at && ` · Ends ${stamp(current.expires_at)}`}</p>}
    {proposal && <p className="mb-2 font-medium">Proposed action — {action} schedule</p>}
    <fieldset disabled={disabled || saving || stale || (initial && !current)} className="grid gap-3">
      <fieldset disabled={toggle} className="flex flex-wrap items-end gap-2">
      {dated && <label className="grid gap-1">Reporting period
        <Select compact value={rolling} onChange={e=>{
          setRolling(e.target.value);
          if (e.target.value && !datedMetrics.includes(metric)) setMetric("");
        }}>
          <option value="">Saved dates</option>
          <PeriodOptions />
        </Select>
      </label>}
      <label className="grid gap-1">Repeat
        <Select compact value={day} onChange={e => setDay(e.target.value)}>
          <option value="*">Every day</option>
          <option value="1-5">Weekdays</option>
          <option value="monthly">First of every month</option>
          <option value="custom">Custom</option>
          {weekDays.map((name, i) => <option key={name} value={i}>Every {name}</option>)}
        </Select>
      </label>
      {day === "custom" ? <label className="grid gap-1">Cron expression<Input compact value={custom} onChange={e => setCustom(e.target.value)} /></label>
        : <label className="grid gap-1">Time<Input type="time" compact value={time} onChange={e => setTime(e.target.value)} /></label>}
      <label className="grid gap-1">Time zone<Input compact value={zone} onChange={e => setZone(e.target.value)} /></label>
      {(timedReport || endDate) && <div className="grid gap-1">
        <label className="grid gap-1">End date and time
          <Input type="datetime-local" compact value={endDate} aria-describedby={deadlineHelp}
            onChange={e => { setEndDate(e.target.value); setEndChanged(true); }} />
        </label>
        <p id={deadlineHelp} className="text-xs text-muted-foreground">Uses your device’s time zone. A private report with saved dates stops running at this time.</p>
      </div>}
      {invalidEnd && <p role="alert" className="w-full text-xs text-destructive">
        Choose a future end time for a private report with saved dates and no conditions.
      </p>}
      {metrics.length > 0 && <label className="grid gap-1">Notify me
        <Select compact value={metric} onChange={e=>setMetric(e.target.value)}>
          <option value="">Every report</option>
          {metrics.map(b=><option key={b.id} value={b.id}>Check {b.title || b.field || b.id}</option>)}
        </Select>
      </label>}
      {metric && <>
        <label className="grid gap-1">Condition
          <Select compact value={operator} onChange={e=>setOperator(e.target.value)}>
            <option value="changed">{rolling ? "Differs from preceding period" : "Differs from this report"}</option>
            <option value="decrease_pct">Down by more than (%)</option>
            <option value="increase_pct">Up by more than (%)</option>
            <option value="below">Below</option>
            <option value="above">Above</option>
          </Select>
        </label>
        {operator!=="changed" && <label className="grid gap-1">Threshold
          <Input type="number" step="any" min={operator.endsWith("_pct") ? 0 : undefined} compact value={threshold} onChange={e=>setThreshold(e.target.value)}/>
        </label>}
        {notes.length>0 && <label className="grid gap-1">Decision to review
          <Select compact value={decision} onChange={e=>{setDecision(e.target.value);setUpdates(updates.filter(t=>t.block!==e.target.value));}}>
            <option value="">No decision linked</option>
            {notes.map(b=><option key={b.id} value={b.id}>{b.title || b.id}</option>)}
          </Select>
        </label>}
        <label className="flex w-full items-center gap-2">
          <Input type="checkbox" checked={investigate} onChange={e=>setInvestigate(e.target.checked)}/>
          Ask the agent to investigate or update the document when the condition is met
        </label>
        {investigate && !editing && <label className="flex w-full items-center gap-2">
          <Input type="checkbox" checked={live} onChange={e=>setLive(e.target.checked)}/>
          Let the agent check current data I can access for a breakdown
        </label>}
        {investigate && allowUpdates && <ScheduledUpdates blocks={blocks} policy={policy} decision={decision} updates={updates}
          problem={problem} disabled={!!recipients.trim()} onChange={next=>{setUpdates(next);setLive(false);}}/>}
        {!editing && <p className="w-full text-xs text-muted-foreground">You’ll be notified when the condition is met or the check fails. Enable scheduled refreshes and agent edits under Agent maintenance to update a private document.</p>}
      </>}
      {privateOnly ? <>
        <p className="text-xs text-muted-foreground">Only you can receive this report because DeepORG couldn’t verify all its sources.</p>
        {!!recipients.trim() && <Button type="button" variant="outline" size="sm" onClick={()=>setRecipients("")}>Remove teammates from this schedule</Button>}
      </> : <>
      <label className="grid w-full gap-1">Teammate emails or membership IDs
        <Input compact disabled={editing && !conflict} value={recipients} placeholder="Separate with commas" onChange={e => setRecipients(e.target.value)} />
      </label>
      <p className="text-xs text-muted-foreground">Each teammate gets every saved report in Inbox while they have access. Your alerts and investigations stay private. Removing a teammate also closes earlier Inbox links. Leave blank to keep reports private.</p>
      </>}
      </fieldset>
      {editing && allowUpdates && !invalid && current?.version && !toggle && !saving &&
        <MaintenanceReplay key={JSON.stringify([report.id,report.capture,page.head,rolling,current.version])}
          report={report} page={page} rule={proposedRule} expected={current.version} rolling={rolling} timezone={zone.trim()} onFailure={onFailure}/>}
      <Button type="button" className="justify-self-start" size="sm" disabled={invalid || !(day === "custom" ? custom.trim() : time)} onClick={schedule}>{saving ? "Saving…" : action ? "Confirm " + action : renewing ? "Renew schedule" : "Save schedule"}</Button>
    </fieldset>
    {message && <p role="status" className="mt-2">{message}</p>}
    {error && <p role="alert" className="mt-2 text-destructive">{error}</p>}
  </details>;
}
