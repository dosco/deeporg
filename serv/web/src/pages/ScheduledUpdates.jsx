import React from "react";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";

const field = "min-w-0 rounded-md border border-border bg-background px-2 py-1.5 text-sm";
const values = {after:"Current value",before:"Baseline value",delta:"Change",rate:"Relative change"};

export function initialUpdates(rule) {
  return rule?.maintain ? [{block:rule.maintain}] : rule?.updates || [];
}

export function updateProblem(updates,blocks) {
  const seen = new Set(), added = new Map();
  for (const {block,cell} of updates) {
    if (cell === undefined) continue;
    if (!/^[A-Z]([1-9][0-9]?|100)$/.test(cell)) return "Enter a cell address from A1 to Z100.";
    if (seen.has(block+"."+cell)) return "Choose each cell only once.";
    seen.add(block+"."+cell);
    const sheet = blocks.find(b=>b.id===block)?.sheet;
    if (!sheet || (cell in sheet.cells && typeof sheet.cells[cell]!=="number"))
      return "Choose an empty cell or a numeric input. Formulas, text and checkboxes stay unchanged.";
    if (!(cell in sheet.cells)) {
      added.set(block,(added.get(block)||0)+1);
      if (Object.keys(sheet.cells).length+added.get(block)>512) return "This update would exceed 512 cells on one sheet.";
    }
  }
  return "";
}

export function ScheduledUpdates({updates,blocks,policy,decision,disabled,onChange,problem}) {
  const available = blocks.filter(b=>b.id!==decision && !policy.protected?.includes(b.id));
  const notes = available.filter(b=>b.kind==="markdown");
  const sheets = available.filter(b=>b.kind==="spreadsheet");
  const noteCount = updates.filter(t=>t.cell===undefined).length;
  const full = updates.length>=32;
  const change = (index,data) => onChange(updates.map((t,i)=> i===index ? {...t,...data} : t));
  return <fieldset disabled={disabled} className="grid w-full min-w-0 gap-3 rounded-lg border border-border bg-muted/30 p-3">
    <legend className="px-1 font-medium">Update this document</legend>
    <p className="text-xs text-muted-foreground">{disabled ? "Remove recipients to schedule private edits." :
      "Choose up to 8 notes and 32 targets in total. Leave everything empty to keep a private finding."}</p>
    {notes.length>0 && <div className="flex flex-wrap gap-2">
      {notes.map(b=>{
        const checked = updates.some(t=>t.block===b.id);
        return <label key={b.id} className="flex min-w-0 items-center gap-2 rounded-md border border-border bg-background px-2 py-1.5">
          <input type="checkbox" checked={checked} disabled={!checked && (full || noteCount>=8)}
            onChange={()=>onChange(checked ? updates.filter(t=>t.block!==b.id) : [...updates,{block:b.id}])}/>
          <span className="break-words">Update note · {b.title || b.id}</span>
        </label>;
      })}
    </div>}
    {updates.map(({block,cell,value},i)=>{
      if (cell===undefined) return null;
      const current = blocks.find(b=>b.id===block)?.sheet?.cells?.[cell];
      return <div key={i} className="flex min-w-0 flex-wrap items-end gap-2 border-t border-border pt-2">
        <label className="grid min-w-0 grow basis-36 gap-1">Spreadsheet
          <Select compact value={block} onChange={e=>change(i,{block:e.target.value})}>
            {sheets.map(b=><option key={b.id} value={b.id}>{b.title || b.id}</option>)}
          </Select>
        </label>
        <label className="grid gap-1">Cell
          <input className={field+" w-20 uppercase"} placeholder="A1" autoComplete="off" maxLength={4} value={cell}
            onChange={e=>change(i,{cell:e.target.value.trim().toUpperCase()})}/>
        </label>
        <label className="grid min-w-0 gap-1">Write
          <Select compact value={value} onChange={e=>change(i,{value:e.target.value})}>
            {Object.entries(values).map(([key,name])=><option key={key} value={key}>{name}</option>)}
          </Select>
        </label>
        <Button type="button" variant="ghost" size="sm" aria-label={"Remove cell "+cell}
          onClick={()=>onChange(updates.filter((_,index)=>index!==i))}>Remove</Button>
        {cell && current!==undefined && <span className="w-full break-words text-xs text-muted-foreground">Saved value in {cell} · {String(current)}</span>}
      </div>;
    })}
    {sheets.length>0 && <Button className="justify-self-start" type="button" variant="outline" size="sm" disabled={full}
      onClick={()=>onChange([...updates,{block:sheets[0].id,cell:"",value:"after"}])}>Add cell</Button>}
    {problem && <p role="alert" className="text-xs text-destructive">{problem}</p>}
    {updates.some(t=>t.value==="rate") && <p className="text-xs">Relative change is a fraction. A rise of 10% writes 0.1. A zero baseline skips the entire update.</p>}
    {updates.length>0 && <p className="text-xs text-muted-foreground">
      {noteCount ? "The agent drafts the selected notes from the saved comparison. " : "Cell updates use the saved comparison without a model call. "}
      {policy.edits==="review" ? "You approve all changes together." : "All changes save together in one revision."}
    </p>}
  </fieldset>;
}
