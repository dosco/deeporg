import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import React, {useState} from "react";
import { Plus, Trash2 } from "@/components/icons";
import { RecordDialog, recordID } from "./DocumentMedia";

const types={text:"Text",tags:"Tags",person:"Person",files:"Attachments",number:"Number",date:"Date",checkbox:"Checkbox"};
const colors=["blue","green","yellow","purple","red","pink","orange","gray"];
export function newRecords(title) {
  return {kind:"records",title,id:recordID(),records:{
    columns:[
      {id:"name",type:"text",name:"Name"},
      {id:"status",type:"tags",name:"Status",options:[{name:"Open",color:"blue"},{name:"In progress",color:"yellow"},{name:"Done",color:"green"}]},
      {id:"person",type:"person",name:"Owner"},
      {id:"files",type:"files",name:"Attachments"},
    ],rows:[],views:[{id:"all",name:"All records",layout:"table"},{id:"gallery",name:"Gallery",layout:"gallery"}],
  }};
}

export function NewTable({close,save}){
  return <RecordDialog title="Add table" close={close}>
    <form onSubmit={e=>{e.preventDefault();const name=e.currentTarget.elements.title.value.trim();if(name) save(newRecords(name));}}>
      <label>Table name<Input compact autoFocus name="title" required maxLength={100} placeholder="Support tickets"/></label>
      <small>Start with a name, status, owner and attachments. You can customize every field.</small>
      <footer><Button size="sm" variant="ghost" type="button" onClick={close}>Cancel</Button><Button size="sm" type="submit">Add table</Button></footer>
    </form>
  </RecordDialog>;
}

function Actions({remove,close,disabled,submit="Save"}){
  return <footer>
    {remove && <Button variant="ghost" size="sm" type="button" className="record-remove" onClick={remove}><Trash2 size={15}/> Delete</Button>}
    <Button size="sm" variant="ghost" type="button" onClick={close}>Cancel</Button>
    <Button size="sm" type="submit" disabled={disabled}>{submit}</Button>
  </footer>;
}

export function ColumnEditor({table,column,save,close}){
  const [field,setField]=useState(column || {id:recordID(),name:"",type:"text"});
  const options=field.options || [];
  const patch=props=>setField({...field,...props});
  const used=option=>table.rows.some(row=>row.cells[field.id]?.tags?.includes(option));
  const setOption=(index,change)=>patch({options:options.map((o,i)=>i===index ? {...o,...change}:o)});
  function submit(e){
    e.preventDefault();
    const updated={...field,name:field.name.trim()};
    if (updated.type==="tags") updated.options=options.map(x=>({...x,name:x.name.trim()}));
    save({...table,columns:column ? table.columns.map(c=>c.id===field.id?updated:c) : [...table.columns,updated]});
  }
  function remove(){
    if (!window.confirm("Delete "+column.name+" and its values from every view?")) return;
    const columns=table.columns.filter(c=>c.id!==column.id);
    const rows=table.rows.map(r=>{const cells={...r.cells};delete cells[column.id];return {...r,cells};});
    const views=table.views.map(view=>{
      const next={...view,hidden:view.hidden?.filter(id=>id!==field.id)};
      if (next.filter===field.id) {delete next.filter;delete next.value;}
      if (next.sort===field.id) {delete next.sort;delete next.descending;}
      if (next.hidden?.length===columns.length) next.hidden=[];
      return next;
    });
    save({...table,columns,rows,views});
  }
  const names=options.map(o=>o.name.trim());
  return <RecordDialog title={column?"Edit field":"Add field"} close={close}>
    <form onSubmit={submit}>
      <label>Field name<Input compact autoFocus value={field.name} maxLength={80} onChange={e=>patch({name:e.target.value})}/></label>
      <label>Type<Select compact value={field.type} disabled={!!column && table.rows.some(r=>r.cells[column.id])}
        onChange={e=>patch({type:e.target.value,options:undefined})}>
        {Object.entries(types).map(([value,name])=><option key={value} value={value}>{name}</option>)}
      </Select></label>
      {field.type==="tags" && <div className="record-options">
        {options.map((o,i)=><div key={i}>
          <Input compact aria-label={"Tag "+(i+1)} placeholder="Tag name" maxLength={60} value={o.name} disabled={used(o.name)} onChange={e=>setOption(i,{name:e.target.value})}/>
          <Select compact className="record-tag" data-color={o.color} aria-label={"Color for "+o.name} value={o.color} onChange={e=>setOption(i,{color:e.target.value})}>
            {colors.map(c=><option key={c}>{c}</option>)}
          </Select>
          <Button variant="ghost" size="icon-xs" type="button" disabled={used(o.name)} aria-label={"Remove "+o.name} onClick={()=>patch({options:options.filter((_,j)=>i!==j)})}><Trash2 size={14}/></Button>
        </div>)}
        <Button variant="ghost" size="toolbar" type="button" disabled={options.length>=48} onClick={()=>patch({options:[...options,{name:"",color:colors[options.length%colors.length]}]})}><Plus size={14}/>Add tag</Button>
      </div>}
      <Actions close={close} remove={column && table.columns.length>1 && remove}
        disabled={!field.name.trim() || names.includes("") || new Set(names).size!==names.length}/>
    </form>
  </RecordDialog>;
}

export function ViewEditor({table,view,save,close}) {
  const [choice,setChoice]=useState(view || {id:recordID(),layout:"table",name:""});
  const patch=props=>setChoice({...choice,...props});
  const hidden=choice.hidden || [];
  const options=table.columns.map(c=><option key={c.id} value={c.id}>{c.name}</option>);
  function submit(e) {
    e.preventDefault();
    const next={...choice,name:choice.name.trim(),value:choice.value?.trim()};
    save({...table,views:view ? table.views.map(v=>v.id===next.id?next:v) : [...table.views,next]},next.id);
  }
  function remove(){
    const views=table.views.filter(v=>v.id!==view.id);
    if (window.confirm("Delete this view? All records will stay in the table.")) save({...table,views},views[0].id);
  }
  return <RecordDialog title={view?"Edit view":"New view"} close={close}>
    <form onSubmit={submit}>
      <label>View name<Input compact autoFocus maxLength={80} value={choice.name} placeholder="Urgent tickets" onChange={e=>patch({name:e.target.value})}/></label>
      <label>Layout<Select compact value={choice.layout} onChange={e=>patch({layout:e.target.value})}>
        <option value="table">Table</option><option value="gallery">Gallery</option>
      </Select></label>
      <label>Filter by<Select compact value={choice.filter || ""} onChange={e=>patch({filter:e.target.value,value:undefined})}>
        <option value="">All records</option>{options}
      </Select></label>
      {choice.filter && <label>Contains<Input compact maxLength={150} value={choice.value || ""} onChange={e=>patch({value:e.target.value})}/></label>}
      <label>Sort by<Select compact value={choice.sort || ""} onChange={e=>patch({sort:e.target.value})}>
        <option value="">Original order</option>{options}
      </Select></label>
      {choice.sort && <label className="record-check"><Input type="checkbox" checked={!!choice.descending} onChange={e=>patch({descending:e.target.checked})}/>Descending</label>}
      <fieldset><legend>Visible fields</legend>
        {table.columns.map(c=><label className="record-check" key={c.id}>
          <Input type="checkbox" checked={!hidden.includes(c.id)}
            onChange={e=>patch({hidden:e.target.checked ? hidden.filter(id=>id!==c.id):[...hidden,c.id]})}/>{c.name}
        </label>)}
      </fieldset>
      <Actions close={close} remove={view && table.views.length>1 && remove} submit="Save view"
        disabled={!choice.name.trim() || choice.filter && !choice.value?.trim() || hidden.length===table.columns.length}/>
    </form>
  </RecordDialog>;
}
