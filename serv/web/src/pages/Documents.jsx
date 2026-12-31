import React, { useEffect, useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { Input } from "@/components/ui/input";
import { FilterChips, SearchField } from "@/components/ui";
import { Select } from "@/components/ui/select";
import { Link, useNavigate, useSearchParams } from "@/app/router";
import { BookOpenText, Bot, ChevronRight, FileCheck2, Gauge, Plus, RefreshCw, Sparkles, Table2 } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { useQuery } from "@/lib/query";
import { agentStatus, requestDocument } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { newRecords } from "./RecordSettings";
import { DocumentSheet } from "./DocumentSheet";
import { accessLabel } from "./DocumentSharing";

const kinds = {
  report: ["Report", Gauge], spreadsheet: ["Spreadsheet", Table2],
  form: ["Form", FileCheck2], records: ["Table", Table2], document: ["Document", BookOpenText],
};

export default function Documents() {
  const identity = operatorIdentityKey(useOperatorIdentity());
  const {data:status, error} = useQuery({queryKey:["agent-status",identity],queryFn:agentStatus});
  const [params,setParams] = useSearchParams();
  const navigate = useNavigate();
  const id = params.get("id");
  const capture = params.get("capture");
  if (!status?.documents_enabled) return <p className="p-8" role="status">{error || status ? "Documents are unavailable for this account." : "Opening documents…"}</p>;
  if (!id) return <DocumentDirectory key={identity} writable={status.documents_writable} onOpen={doc=>setParams({id:doc.id})} />;
  return <DocumentSheet workspace key={JSON.stringify([identity,id,capture])} writable={status.documents_writable}
    target={capture ? {id, capture, revision:Number(params.get("revision"))} : {id}} onClose={()=>setParams({})}
    onSelect={status.threads_enabled && status.ready ? (selection,title)=>navigate("/user/agent?bot=", {
      state:{documentAttachment:{selection,title,thread:"",identity}},
    }) : undefined} />;
}

export function DocumentDirectory({writable,onOpen}) {
  const [rows,setRows]=useState(null);
  const [query,setQuery]=useState("");
  const [filter,setFilter]=useState("All");
  const [sort,setSort]=useState("Recent");
  const archived = filter === "Archived";
  const [pages,setPages]=useState([]);
  const [next,setNext]=useState("");
  const [moving,setMoving]=useState("");
  const [refresh,setRefresh]=useState(0);
  const [error,setError]=useState("");
  const [table,setTable]=useState(false);
  const [creating,setCreating]=useState(false);
  const [saving,setSaving]=useState(false);
  const save=React.useRef(null);
  useEffect(()=>()=>save.current?.abort(),[]);
  useEffect(()=>{
    const ac=new AbortController();
    setError("");
    setRows(null);
    setNext("");
    requestDocument(archived ? {action:"archived", id:pages.at(-1) || ""} : null,ac.signal).then(data=>{
      if (!ac.signal.aborted) {
        setRows((archived ? data.documents : data) || []);
        setNext(archived ? data.next : "");
      }
    }).catch(e=>{if(!ac.signal.aborted){setRows(null);setError(e.message);}});
    const reload=()=>{setRows(null);setRefresh(n=>n+1);};
    window.addEventListener("focus",reload);
    return ()=>{ac.abort();window.removeEventListener("focus",reload);};
  },[refresh,archived,pages]);

  function changeFilter(value) {
    if ((value==="Archived")!==archived) {setRows(null);setPages([]);}
    setFilter(value);
  }

  async function move(doc) {
    if (moving) return;
    setMoving(doc.id);
    setError("");
    try {
      await requestDocument({action:archived ? "unarchive" : "archive",id:doc.id,revision:doc.revision});
      setRefresh(n=>n+1);
    } catch (e) {setError(e.message);}
    finally {setMoving("");}
  }

  async function create(e) {
    e.preventDefault();
    const form=new FormData(e.currentTarget);
    const title=form.get("title").trim(), text=form.get("note")?.trim();
    if (!title || (!table && !text) || saving) return;
    setSaving(true);
    setError("");
    const ac=new AbortController();
    save.current=ac;
    try {
      const view=await requestDocument({action:"create",patch:{title,put:[table ? newRecords(text || "Records") : {id:"intro",kind:"markdown",text}]}},ac.signal);
      if (!ac.signal.aborted) onOpen(view.document);
    } catch(e) {if (!ac.signal.aborted) setError(e.message);}
    finally {if (!ac.signal.aborted) setSaving(false);}
  }
  const items=(rows || []).filter(d=> (archived || filter==="All" || (filter==="Mine" && d.role==="owner") ||
    (filter==="Shared with me" && d.role!=="owner") || (filter==="With policy" && d.maintained)) &&
    (d.title+" "+d.kind).toLowerCase().includes(query.trim().toLowerCase()));
  if(sort==="Title") items.sort((a,b)=>a.title.localeCompare(b.title));
  return <section className="doc-directory" aria-label="Document directory">
    <header>
      <div><h1>Documents</h1><p>Open a live document or revisit a saved version.</p></div>
      <div className="doc-actions">
        <Link className="doc-ask" to="/user/agent?bot="><Sparkles size={16}/> Ask the agent</Link>
        {writable && <Button onClick={()=>setCreating(true)}><Plus size={16}/> New document</Button>}
      </div>
    </header>
    {creating && <form onSubmit={create} className="doc-compose">
      <label>Document title<Input name="title" autoFocus required maxLength={120} placeholder="Weekly operations"/></label>
      <FilterChips label="Start with" className="doc-tabs" value={table} onChange={setTable}
        options={[{ label: "Note", value: false }, { label: "Table", value: true }]} />
      {table ? <label>Table name<Input name="note" maxLength={100} placeholder="Records"/></label> : <label>First note<Textarea name="note" required rows={3} placeholder="Write a note in Markdown. You can edit it with the agent later."/></label>}
      <div className="doc-actions"><Button type="submit" disabled={saving}>{saving ? "Creating…" : "Create private document"}</Button>
        <Button variant="ghost" type="button" disabled={saving} onClick={()=>setCreating(false)}>Cancel</Button></div>
    </form>}
    <div className="doc-filters">
      <FilterChips label="Filter documents" className="doc-tabs" value={filter} onChange={changeFilter}
        options={["All","Mine","Shared with me","With policy","Archived"].map(label => ({ label, value: label }))} />
      <SearchField className="doc-search" placeholder="Search" aria-label="Search recent documents" value={query} onChange={e=>setQuery(e.target.value)} />
      <Select value={sort} onChange={e=>setSort(e.target.value)} aria-label="Sort documents">
        <option value="Recent">Recent</option>
        <option value="Title">Title A–Z</option>
      </Select>
      <Button size="sm" variant="ghost" aria-label="Reload documents" onClick={()=>setRefresh(n=>n+1)}><RefreshCw size={16}/></Button>
    </div>
    {error && <p role="alert">{error}</p>}
    {!rows && !error && <p role="status">Loading documents…</p>}
    {rows && (items.length ? <>
      <div className="doc-list">
        <div className="doc-item"><div className="doc-row doc-labels"><span>Document</span><span>Access</span><span>Version</span><span>Updated</span></div></div>
        {items.map(d=>{
          const [name,Icon]=kinds[d.kind] || kinds.document;
          const params=new URLSearchParams(d.capture ? {id:d.id,revision:d.revision,capture:d.capture} : {id:d.id});
          const Row = archived ? "div" : Link;
          const verb = archived ? "Restore" : "Archive";
          return <div className="doc-item" key={d.id}>
            <Row className="doc-row" {...(!archived && {to:"/user/documents?"+params})}>
            <div className="doc-name"><span className="doc-icon" data-kind={d.kind}><Icon size={20}/></span>
              <div><strong>{d.title}</strong><small>{name}{!!d.blocks && (" · "+d.blocks)+(d.blocks===1 ? " block" : " blocks")}
                {d.maintained && <span className="doc-policy"><Bot size={14}/> Policy set</span>}</small></div></div>
            <span>{accessLabel[d.role] || "Owner"}</span><span>Rev. {d.revision}</span>
            <time dateTime={d.updated_at}>{d.updated_at ? new Date(d.updated_at).toLocaleDateString(undefined,{day:"numeric",month:"short",year:"numeric"}) : "—"}</time>
            {!archived && <ChevronRight size={16}/>}
          </Row>
          {writable && d.role==="owner" && !d.maintained && <Button type="button" size="sm" variant="ghost" aria-label={verb+" "+d.title}
            disabled={!!moving} onClick={()=>move(d)}>{moving===d.id ? "Saving…" : verb}</Button>}
          </div>;
        })}
      </div>
      {!archived && <p className="doc-count">{items.length} recent {items.length===1?"document":"documents"} · Up to 50 of yours and 50 shared with you</p>}
    </> : <div className="doc-empty"><BookOpenText size={34}/><h2>{rows.length ? "No matching documents" : archived ? "No archived documents on this page" : "Your documents will appear here"}</h2>
      {rows.length ? <Button variant="outline" onClick={()=>{setQuery("");changeFilter("All");}}>Clear filters</Button> :
        !archived && <p>Ask the agent to create a report, spreadsheet or form in a private chat.</p>}</div>)}
    {archived && <div className="doc-actions">
      {pages.length>0 && <Button variant="outline" onClick={()=>setPages(p=>p.slice(0,-1))}>Previous</Button>}
      {next && <Button variant="outline" onClick={()=>setPages(p=>[...p,next])}>Next</Button>}
    </div>}
  </section>;
}
