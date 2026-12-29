import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import React, { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { X } from "@/components/icons";
import { requestDocument } from "../services/agent";
import "./document-records.css";

export const photoTypes="image/png,image/jpeg,image/gif,image/webp";
export const fileTypes=photoTypes+",application/pdf,text/plain,text/csv,.csv";
export const newID=()=>Array.from(crypto.getRandomValues(new Uint8Array(16)),n=>n.toString(16).padStart(2,"0")).join("");
export const recordID=()=>"r"+newID().slice(0,14);
export const isPhoto=file=>file.type.startsWith("image/");

export async function prepareFiles(files,imagesOnly=false) {
  const uploads={},refs=[];
  let total=0;
  for (const file of files) {
    const ext=file.name.split(".").at(-1).toLowerCase();
    const type={png:"image/png",jpg:"image/jpeg",jpeg:"image/jpeg",webp:"image/webp",gif:"image/gif",txt:"text/plain",csv:"text/csv",pdf:"application/pdf"}[ext];
    if (!type || (imagesOnly && !type.startsWith("image/"))) throw Error("Choose a supported file type.");
    total+=file.size;
    if (!file.size || total>4*1024*1024) throw Error("Choose non-empty files totaling at most 4 MiB.");
    const id=newID();
    uploads[id]=await new Promise((resolve,reject)=>{
      const reader=new FileReader();
      reader.onload=()=>resolve(reader.result.split(",")[1]);
      reader.onerror=()=>reject(Error("Could not read "+file.name));
      reader.readAsDataURL(file);
    });
    refs.push({id,name:file.name,size:file.size,type});
  }
  return {uploads,refs};
}

export const RecordSaveError=React.createContext("");

export function RecordDialog({title,close,children,anchor,large=false}) {
  const ref=useRef(null);
  const saveError=React.useContext(RecordSaveError);
  useEffect(()=>{
    const el=ref.current;
    if (el.showModal) el.showModal();
    else el.open=true;
    if (anchor) {
      const {left,top,bottom}=anchor.getBoundingClientRect();
      el.style.margin="0";
      el.style.left=Math.max(8,Math.min(left,window.innerWidth-el.offsetWidth-8))+"px";
      el.style.top=Math.max(8,bottom+el.offsetHeight+12>window.innerHeight ? top-el.offsetHeight-4 : bottom+4)+"px";
    }
    return ()=>el.close?.();
  },[anchor]);
  return createPortal(<dialog ref={ref} className="record-dialog" data-popover={Boolean(anchor)} data-large={large}
    aria-label={title} onCancel={e=>{e.preventDefault();close();}}
    onSubmit={e=>e.stopPropagation()}
    onClick={e=>{if(e.target===e.currentTarget) close();}}>
    <div>
      <header><strong>{title}</strong><button type="button" aria-label="Close" onClick={close}><X size={17}/></button></header>
      {children}
      {saveError && !large && <p className="mt-2" role="alert">{saveError}</p>}
    </div>
  </dialog>,document.body);
}

export function FileIcon({size=16}) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" aria-hidden="true">
    <path d="m8 13 7.4-7.4a3 3 0 0 1 4.2 4.2l-10 10a5 5 0 0 1-7-7l10.7-10.7M6 15l10-10" transform="translate(1 1) scale(.93)"/>
  </svg>;
}
export function PhotoIcon({size=16}) {
  return <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinejoin="round" aria-hidden="true">
    <rect x="3" y="3" width="18" height="18" rx="3"/><circle cx="9" cy="9" r="1.5"/><path d="m4 19 5-5 3 3 5-6 4 4"/>
  </svg>;
}

// Never interpret a URL from a cell. File contents are fetched only while
// visible, using the same account, document, revision and report as the page.
export function DocumentAsset({file,view,thumbnail=false,alt,onFailure}) {
  const {id,revision}=view.document, capture=view.capture;
  const ref=useRef(null);
  const [visible,setVisible]=useState(false);
  const [open,setOpen]=useState(false);
  const [url,setURL]=useState("");
  const [error,setError]=useState(false);
  const photo=isPhoto(file);
  const active=visible || open;
  useEffect(()=>{
    if (!photo) return;
    if (!window.IntersectionObserver) {setVisible(true);return;}
    const observer=new IntersectionObserver(entries=>{
      const near=entries.some(entry=>entry.isIntersecting);
      if (near || thumbnail) setVisible(near);
    },{rootMargin:"200px"});
    observer.observe(ref.current);
    return ()=>observer.disconnect();
  },[photo,thumbnail]);
  useEffect(()=>{
    if (!active) {setURL("");return;}
    const controller=new AbortController();
    let local;
    setError(false);
    requestDocument({action:"file",id,revision,capture,file:file.id},controller.signal).then(({data})=>{
      if (controller.signal.aborted) return;
      const bytes=Uint8Array.from(atob(data),x=>x.charCodeAt(0));
      local=URL.createObjectURL(new Blob([bytes],{type:photo ? file.type : "application/octet-stream"}));
      setURL(local);
    }).catch(e=>{
      if (!controller.signal.aborted) {setError(true);onFailure?.(e);}
    });
    return ()=>{controller.abort();if (local) URL.revokeObjectURL(local);};
  },[file.id,id,revision,capture,active,photo,onFailure]);
  const label=alt || file.name;
  return <>
    <button type="button" ref={ref} className="record-asset" data-thumb={thumbnail} data-photo={photo}
      title={file.name} aria-label={"Preview "+file.name} onClick={()=>setOpen(true)}>
      {error ? "File unavailable" : photo && url ? <img src={url} alt={label} onError={()=>setError(true)}/> :
        photo ? <PhotoIcon/> : <><FileIcon/>{file.name}</>}
    </button>
    {open && <RecordDialog large title={file.name} close={()=>setOpen(false)}>
      {error ? <p role="alert">File unavailable</p> : url ? <>
        {photo && <img src={url} alt={label}/>}
        <footer><span>{Math.ceil(file.size/1024)} KB</span><a download={file.name} href={url}>Download</a></footer>
      </> : <p role="status">Loading…</p>}
    </RecordDialog>}
  </>;
}

export function ImageBlock({block,view,onFailure}) {
  return <figure className="record-figure">
    <DocumentAsset key={block.image.id} file={block.image} view={view} alt={block.title} onFailure={onFailure}/>
    {block.text && <figcaption>{block.text}</figcaption>}
  </figure>;
}

export function ImageEditor({block,save,close}) {
  const [chosen,setChosen]=useState();
  const [preview,setPreview]=useState("");
  const [title,setTitle]=useState(block?.title || "");
  const [error,setError]=useState("");
  const [busy,setBusy]=useState(false);
  useEffect(()=>{
    if (!chosen) return;
    const url=URL.createObjectURL(chosen);
    setPreview(url);
    return ()=>URL.revokeObjectURL(url);
  },[chosen]);
  async function submit(e){
    e.preventDefault();
    const text=e.currentTarget.elements.caption.value.trim();
    setBusy(true);
    try {
      const {uploads,refs}=chosen ? await prepareFiles([chosen],true) : {};
      if (!await save({id:block?.id || recordID(),kind:"image",image:refs?.[0] || block.image,title:title.trim(),text},uploads)) {
        setError("Could not save the image. Check the file and try again.");
      }
    } catch(e) {setError(e.message);}
    finally {setBusy(false);}
  }
  return <RecordDialog title={block?"Edit image":"Add image"} close={()=>!busy && close()}>
    <form onSubmit={submit}>
      {preview && <img className="record-preview" src={preview} alt={title}/>}
      <label>{block ? "Replace image" : "Image file"}
        <Input type="file" required={!block} accept={photoTypes} onChange={e=>{
          const file=e.target.files[0];setChosen(file);setError("");
          if (file && !title) setTitle(file.name.replace(/\.[^.]+$/,"").slice(0,140));
        }}/>
      </label>
      <small>PNG, JPEG, GIF or WebP up to 4 MiB</small>
      <label>Alt text<Input value={title} placeholder="Describe the image" required maxLength={160} onChange={e=>setTitle(e.target.value)}/></label>
      <label>Caption<Input name="caption" defaultValue={block?.text} placeholder="Optional" maxLength={500}/></label>
      {error && <p role="alert">{error}</p>}
      <footer><Button size="sm" variant="ghost" type="button" disabled={busy} onClick={close}>Cancel</Button>
        <Button size="sm" type="submit" disabled={busy || !title.trim()}>{block?"Save":"Add image"}</Button></footer>
    </form>
  </RecordDialog>;
}
