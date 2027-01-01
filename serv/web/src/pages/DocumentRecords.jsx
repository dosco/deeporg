import { SearchField } from "@/components/ui";
import { Button, RowButton } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import React, {useRef, useState} from "react";
import { ArrowDown, ArrowUp, Check, Ellipsis, ListFilter, Plus, Search, Table2, Trash2, Users, X } from "@/components/icons";
import { requestDocument } from "../services/agent";
import { DocumentAsset, FileIcon, fileTypes, prepareFiles, RecordDialog, recordID } from "./DocumentMedia";
import { ColumnEditor, ViewEditor } from "./RecordSettings";

const labelOf=cell=>cell?.tags?.join(", ") || cell?.files?.map(file=>file.name).join(", ") || cell?.text || "";
const matches=(value,term)=>value.toLocaleLowerCase().includes(term.trim().toLocaleLowerCase());
const collator=new Intl.Collator(undefined,{numeric:true,sensitivity:"base"});
function rowsInView(table,selected,search,order) {
  const rows=table.rows.filter(({cells})=>
    (!selected.filter || matches(labelOf(cells[selected.filter]),selected.value)) &&
    (!search || table.columns.some(c=>!selected.hidden?.includes(c.id) && matches(labelOf(cells[c.id]),search))));
  if (order.sort) {
    const numeric=table.columns.find(c=>c.id===order.sort)?.type==="number";
    const key=r=>labelOf(r.cells[order.sort]);
    rows.sort((a,b)=>(order.descending?-1:1)*(numeric?Number(key(a))-Number(key(b)):collator.compare(key(a),key(b))));
  }
  return rows;
}

function Person({cell}){
  const name=cell.text;
  const parts=name.split("@")[0].split(/[\s._-]+/).filter(Boolean);
  const initials=parts.slice(0,2).map(s=>s[0].toUpperCase()).join("");
  return <span className="record-person" title={cell.member ? name+" · Member "+cell.member:name}>
    <span aria-hidden="true" style={{"--hue":(name.charCodeAt(0)*29+name.length*37)%360}}>{initials}</span>{name}
  </span>;
}

function PersonEditor({table,column,cell,save,close,anchor,view}) {
  const [name,setName]=useState(cell?.text || "");
  const [error,setError]=useState("");
  const [pending,setPending]=useState(false);
  const recent=new Map();
  for (const row of table.rows) {
    const person=row.cells[column.id];
    if (person?.text) recent.set(person.text,person);
  }
  async function submit(e) {
    e.preventDefault();
    const text=name.trim();
    if (!text) return save();
    setPending(true);
    try {
      const found=text.includes("@") && await requestDocument({action:"person",id:view.document.id,revision:view.document.revision,person:text});
      await save({text,...(found && {member:found.member})});
    } catch {setError("Use a teammate’s account email or enter a display name.");}
    finally {setPending(false);}
  }
  return <RecordDialog title={column.name} anchor={anchor} close={()=>!pending && close()}>
    <form onSubmit={submit}>
      <label>Person<Input compact autoFocus placeholder="Name or teammate email" maxLength={100} value={name} onChange={e=>setName(e.target.value)}/></label>
      <small>Adding a person doesn’t share the document.</small>
      {[...recent.values()].filter(c=>!name || name===cell?.text || matches(c.text,name)).slice(0,6).map(c=>
        <RowButton className="flex p-1.5" disabled={pending} key={c.text} onClick={()=>save(c)}><Person cell={c}/></RowButton>)}
      {error && <p role="alert">{error}</p>}
      <footer>{cell && <Button variant="ghost" size="sm" disabled={pending} type="button" onClick={()=>save()}>Clear</Button>}
        <Button size="sm" disabled={pending} type="submit">Save</Button></footer>
    </form>
  </RecordDialog>;
}

function TagsEditor({column,cell,save,close,anchor}) {
  const [tags,setTags]=useState(cell?.tags || []);
  const options=column.options || [];
  const [name,setName]=useState("");
  const [color,setColor]=useState("blue");
  const add=name.trim() && !options.some(o=>o.name===name.trim()) && options.length<48;
  return <RecordDialog title={column.name} anchor={anchor} close={close}>
    <form onSubmit={e=>{
      e.preventDefault();
      const values=add ? [...tags,name.trim()] : tags;
      save(values.length ? {tags:values} : undefined,undefined,{...column,options:add?[...options,{name:name.trim(),color}]:options});
    }}>
      <div className="record-choices">
        {options.map(o=><RowButton className="flex p-1.5" key={o.name} aria-pressed={tags.includes(o.name)}
          onClick={()=>setTags(tags.includes(o.name)?tags.filter(t=>t!==o.name):[...tags,o.name])}>
          <span className="record-tag" data-color={o.color}>{o.name}</span>
          {tags.includes(o.name) && <Check size={15}/>}
        </RowButton>)}
      </div>
      {options.length<48 && <div className="record-new-tag">
        <Input compact aria-label="New tag" value={name} maxLength={60} placeholder="New tag" onChange={e=>setName(e.target.value)}/>
        <Select compact aria-label="Tag color" className="record-tag" data-color={color} value={color} onChange={e=>setColor(e.target.value)}>
          {["blue","green","yellow","purple","red","pink","orange","gray"].map(value=><option key={value}>{value}</option>)}
        </Select>
      </div>}
      <footer><Button size="sm" variant="ghost" type="button" onClick={close}>Cancel</Button><Button size="sm" type="submit">{add ? "Create and apply":"Apply"}</Button></footer>
    </form>
  </RecordDialog>;
}

function FilesEditor({column,cell,save,close,anchor}) {
  const [files,setFiles]=useState(cell?.files || []);
  const [added,setAdded]=useState([]);
  const [error,setError]=useState("");
  const [busy,setBusy]=useState(false);
  return <RecordDialog title={column.name} anchor={anchor} close={()=>!busy && close()}>
    <form onSubmit={async e=>{
      e.preventDefault();setBusy(true);
      try {
        const {uploads,refs}=await prepareFiles(added);
        const all=[...files,...refs];
        await save(all.length ? {files:all}:undefined,refs.length?uploads:undefined);
      } catch (e) {setError(e.message);}
      finally {setBusy(false);}
    }}>
      {files.map(file=><div className="record-file-line" key={file.id}><FileIcon/>{file.name}
        <Button variant="ghost" size="icon-xs" type="button" aria-label={"Remove "+file.name} onClick={()=>setFiles(files.filter(f=>f.id!==file.id))}><X size={15}/></Button>
      </div>)}
      <label>Add files<Input type="file" multiple accept={fileTypes} onChange={e=>{setAdded([...e.target.files]);setError("");}}/></label>
      <small>Images, PDF, TXT or CSV · 4 MiB per upload · {files.length+added.length} of 12 files</small>
      {error && <p role="alert">{error}</p>}
      <footer><Button size="sm" variant="ghost" type="button" disabled={busy} onClick={close}>Cancel</Button>
        <Button size="sm" type="submit" disabled={busy || files.length+added.length>12}>Save files</Button></footer>
    </form>
  </RecordDialog>;
}

function EditText({cell,column,label,save,close}) {
  const ref=useRef(false);
  const finish=async input=>{
    if (ref.current || !input.reportValidity()) return;
    ref.current=true;
    const text=input.value.trim();
    if (text===(cell?.text || "")) close();
    else {await save(text ? {text}:undefined);ref.current=false;}
  };
  return <Input compact autoFocus className="record-input" type={column.type} aria-label={label}
    step={column.type==="number" ? "any":undefined} maxLength={500} defaultValue={cell?.text || ""}
    onBlur={e=>finish(e.target)} onKeyDown={e=>{
      if (e.nativeEvent.isComposing) return;
      if (e.key==="Escape"){ref.current=true;close();}
      if (e.key==="Enter"){e.preventDefault();finish(e.target);}
    }}/>;
}

function Value({cell,column,view,onFailure,edit,label,editing,save,close}) {
  const type=column.type;
  const dialog={cell,column,view,save,close,anchor:editing?.anchor};
  if (type==="checkbox") return <Input type="checkbox" aria-label={label} disabled={!edit} checked={cell?.text==="true"}
    onChange={e=>save({text:String(e.target.checked)})}/>;
  if (type==="files") return <div className="record-files">
    {cell?.files?.map(file=><DocumentAsset key={file.id} file={file} view={view} thumbnail onFailure={onFailure}/>)}
    {edit && <Button variant="ghost" size="icon-xs" className="record-add-file" type="button" aria-label={label} title="Manage attachments" onClick={edit}><Plus size={15}/></Button>}
    {editing && <FilesEditor {...dialog}/>}
  </div>;
  if (editing && type!=="person" && type!=="tags") return <EditText {...dialog} label={label}/>;
  const children=type==="tags" ? cell?.tags?.map(tag=><span className="record-tag" key={tag} data-color={column.options?.find(o=>o.name===tag)?.color}>{tag}</span>)
    : type==="person" && cell?.text ? <Person cell={cell}/> : cell?.text;
  return <>
    {edit ? <button type="button" aria-label={label} className="record-cell" onClick={edit}>{children}</button> : <span className="record-cell">{children}</span>}
    {editing && (type==="person" ? <PersonEditor {...dialog} table={editing.table}/> : <TagsEditor {...dialog}/>)}
  </>;
}

export function DocumentRecords({block,view,save,onDraft,onFailure}) {
  const table=block.records;
  const [viewID,setViewID]=useState();
  const [search,setSearch]=useState(null);
  const [sort,setSort]=useState(null);
  const [editing,setEditing]=useState(null);
  const [notice,setNotice]=useState("");
  const saving=useRef(false);
  const selected=table.views.find(v=>v.id===viewID) || table.views[0];
  const columns=table.columns.filter(c=>!selected.hidden?.includes(c.id));
  const ordered=sort || selected;
  const rows=rowsInView(table,selected,search,ordered);
  const gallery=selected.layout==="gallery";
  function start(next){if(saving.current || editing)return;setEditing(next);onDraft(block.id);setNotice("");}
  function close(){if(saving.current)return;setEditing(null);setNotice("");onDraft?.("");}
  function choose(id){setViewID(id);setSort(null);setSearch(null);setNotice("");}
  async function commit(records,uploads,nextView){
    if (!save || saving.current) return false;
    if (JSON.stringify(records)===JSON.stringify(table)) {close();return;}
    saving.current=true;
    let saved;
    try {saved=await save({...block,records},uploads);}
    finally {saving.current=false;}
    if (saved) {
      close();
      if (nextView) choose(nextView);
    } else setNotice("Could not save this change. Check the document and try again.");
    return saved;
  }
  function change(row,column,cell,uploads,field){
    const cells={...row.cells};
    if (cell) cells[column.id]=cell; else delete cells[column.id];
    const records={...table,rows:table.rows.map(r=>r.id===row.id?{...r,cells}:r)};
    if (field) records.columns=table.columns.map(c=>c.id===field.id?field:c);
    return commit(records,uploads);
  }
  function value(row,c,i) {
    const editingCell=editing?.row===row.id && editing.column===c.id;
    const text=labelOf(row.cells[c.id]);
    return <Value cell={row.cells[c.id]} column={c} view={view} onFailure={onFailure}
      label={c.name+", row "+(i+1)+(text?", "+text:"")}
      edit={save && !(view.access?.limited && c.type==="files") && (event=>start({row:row.id,column:c.id,anchor:event.currentTarget}))}
      editing={editingCell && {...editing,table}} close={close}
      save={(...args)=>change(row,c,...args)}/>;
  }
  function addRow(e) {
    e.preventDefault();
    const name=e.currentTarget.elements.title.value.trim();
    const first=table.columns.find(c=>c.type==="text");
    const row={id:recordID(),cells:first && name?{[first.id]:{text:name}}:{}};
    const records={...table,rows:[...table.rows,row]};
    const visible=rowsInView(records,selected,search,ordered).includes(row);
    commit(records).then(saved=>{if (saved && !visible) setNotice("Row added. This view filters it out.");});
  }
  function toggleSort(id) {setSort(ordered.sort!==id?{sort:id}:ordered.descending?{}:{sort:id,descending:true});}
  const remove=(row,i)=>save && <Button variant="ghost" size="icon-xs" type="button" className="record-delete" title="Delete row" aria-label={"Delete row "+(i+1)}
    onClick={()=>{if(window.confirm("Delete this row from every view?")) commit({...table,rows:table.rows.filter(r=>r.id!==row.id)});}}><Trash2 size={14}/></Button>;
  return <div className="records" aria-label={block.title} role="group">
    <div className="record-nav">
      <div className="record-tabs" role="group" aria-label="Table views">
        {table.views.map(v=><button type="button" key={v.id} aria-pressed={v.id===selected.id} disabled={!!editing} onClick={()=>choose(v.id)}>
          {v.layout==="gallery"?<GalleryIcon/>:<Table2 size={15}/>}{v.name}
        </button>)}
        {save && table.views.length<16 && <Button variant="ghost" size="icon-xs" type="button" aria-label="New view" title="New view" onClick={()=>start({type:"view"})}><Plus size={16}/></Button>}
      </div>
      <div className="record-tools">
        <Button variant="ghost" size="icon-xs" type="button" title="Search records" aria-label="Search records" aria-pressed={search!==null} onClick={()=>setSearch(search===null?"":null)}><Search size={16}/></Button>
        {save && <Button variant="ghost" size="icon-xs" type="button" title="Edit view, filter and sort" aria-label="Edit view" data-filter={!!selected.filter} onClick={()=>start({type:"view",view:selected})}><ListFilter size={17}/></Button>}
      </div>
    </div>
    {search!==null && <SearchField compact autoFocus aria-label="Find records" placeholder="Search this view" value={search}
      onChange={e=>setSearch(e.target.value)} onKeyDown={e=>{if(e.key==="Escape")setSearch(null);}}/>}
    {gallery ? <div className="record-gallery">{rows.map((row,i)=><article key={row.id}>
      {columns.map(c=><div key={c.id} data-field={c.type}>{c.type!=="files" && <small>{c.name}</small>}{value(row,c,i)}</div>)}
      {remove(row,i)}
    </article>)}</div> : <div className="record-scroll">
      <table aria-label={block.title}>
        <thead><tr>{columns.map(c=><th key={c.id} data-field={c.type} aria-sort={ordered.sort===c.id ? ordered.descending?"descending":"ascending":"none"}>
          <div><Button variant="ghost" size="toolbar" type="button" title={"Sort by "+c.name} onClick={()=>toggleSort(c.id)}>
            <ColumnIcon type={c.type}/>{c.name}
            {ordered.sort===c.id && (ordered.descending?<ArrowDown size={13}/>:<ArrowUp size={13}/>)}
          </Button>
          {save && <Button variant="ghost" size="icon-xs" className="record-field-edit" type="button" aria-label={"Edit "+c.name+" field"} title="Edit field"
            onClick={()=>start({type:"column",field:c})}><Ellipsis size={15}/></Button>}</div>
        </th>)}
        {save && <th>{table.columns.length<24 && <Button variant="ghost" size="icon-xs" type="button" aria-label="Add field" title="Add field" onClick={()=>start({type:"column"})}><Plus size={15}/></Button>}</th>}
        </tr></thead>
        <tbody>{rows.map((row,i)=><tr key={row.id}>
          {columns.map(c=><td key={c.id} data-field={c.type}>{value(row,c,i)}</td>)}
          {save && <td>{remove(row,i)}</td>}
        </tr>)}</tbody>
      </table>
    </div>}
    {!rows.length && !!table.rows.length && <p>No records match this view.</p>}
    {notice && <p role="status">{notice}</p>}
    {save && table.rows.length<500 && (editing?.type==="row" ? <form className="record-new-row" onSubmit={addRow}>
      <Input compact autoFocus name="title" aria-label="New record" placeholder={table.columns.find(c=>c.type==="text")?.name || "Add an empty row"} maxLength={500}
        disabled={!table.columns.some(c=>c.type==="text")} onKeyDown={e=>{if(e.key==="Escape") close();}}/>
      <Button size="sm" type="submit">Add</Button><Button size="sm" variant="ghost" type="button" onClick={close}>Cancel</Button>
    </form> : <Button variant="ghost" size="toolbar" type="button" className="record-new" onClick={()=>start({type:"row"})}><Plus size={15}/>New row</Button>)}
    {editing?.type==="column" && <ColumnEditor table={table} column={editing.field} save={records=>commit(records)} close={close}/>}
    {editing?.type==="view" && <ViewEditor table={table} view={editing.view} save={(records,id)=>commit(records,undefined,id)} close={close}/>}
  </div>;
}

function GalleryIcon() {
  return <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.3" aria-hidden="true">
    {[1.5,9].flatMap(x=>[1.5,9].map(y=><rect key={x+"-"+y} x={x} y={y} width="5.5" height="5.5" rx="1"/>))}
  </svg>;
}
function ColumnIcon({type}) {
  if(type==="files")return <FileIcon size={15}/>;
  if(type==="person")return <Users size={14}/>;
  if(type==="text" || type==="number") return <span aria-hidden="true">{type==="text"?"Aa":"#"}</span>;
  const path={
    tags:"M2 3a1 1 0 0 1 1-1h5l6 6-6 6-6-6z M5.5 5.5h.1",
    date:"M3 3h10q1 0 1 1v9q0 1-1 1H3q-1 0-1-1V4q0-1 1-1 M5 1v4m6-4v4M2 7h12",
    checkbox:"M4 2h8q2 0 2 2v8q0 2-2 2H4q-2 0-2-2V4q0-2 2-2 M5 8l2 2 4-4",
  }[type];
  return <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" strokeLinecap="round" aria-hidden="true"><path d={path}/></svg>;
}
