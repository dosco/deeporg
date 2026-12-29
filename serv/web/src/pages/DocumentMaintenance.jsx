import React from "react";
import { Select } from "@/components/ui/select";
import { Bot, Save } from "@/components/icons";
import { Button } from "@/components/ui/button";

const field = "min-w-0 rounded-md border border-border bg-background px-2 py-1.5 text-sm";
const bytes = text => new TextEncoder().encode(text).length;

export function DocumentMaintenance({workspace, doc, initial, canReview, disabled, onSave}) {
  const [policy, setPolicy] = React.useState(() => initial || {
    purpose: "", refresh: "chat", edits: canReview ? "review" : "disabled", checkpoints: "on_change",
  });
  const set = change => setPolicy(prev => ({...prev, ...change}));
  const protectedIDs = policy.protected || [];
  const missing = protectedIDs.filter(id => !doc.blocks.some(b => b.id===id));
  const invalid = missing.length>0 || !policy.purpose.trim() || bytes(policy.purpose.trim()) > 512 || (!canReview && policy.edits === "review");
  return <details className="min-w-0 rounded-lg border p-3 text-sm">
    <summary className="cursor-pointer font-medium">{workspace && <Bot size={16}/>}Agent maintenance</summary>
    <fieldset disabled={disabled} className="mt-3 grid min-w-0 gap-3">
      {!initial && <p>Agents can currently edit with the requester’s permissions. Chat and scheduled refreshes each save a report.</p>}
      <label className="grid gap-1">What should the agent maintain?
        <textarea className={field} rows={2} maxLength={512} value={policy.purpose}
          placeholder="Keep the weekly forecast current and preserve signed decisions."
          onChange={e => set({purpose:e.target.value})} />
      </label>
      {bytes(policy.purpose.trim())>512 && <p role="alert">Shorten the purpose to 512 bytes.</p>}
      <p className="text-xs text-muted-foreground">The purpose guides the agent. The settings below determine what it can change.</p>
      <label className="grid gap-1">Refresh reports
        <Select compact value={policy.refresh} onChange={e => set({refresh:e.target.value})}>
          <option value="manual">Manually only</option>
          <option value="chat">Manually or in chat</option>
          <option value="scheduled">Also allow confirmed schedules</option>
        </Select>
      </label>
      <label className="grid gap-1">Agent edits
        <Select compact value={policy.edits} onChange={e => set({edits:e.target.value})}>
          <option value="disabled">Off</option>
          <option value="review" disabled={!canReview}>Require my approval before saving</option>
          <option value="direct">Apply directly for members who can edit</option>
        </Select>
      </label>
      {!canReview && <p className="text-xs text-muted-foreground">Approval requires access to write approvals on this account.</p>}
      <label className="grid gap-1">Automatic checkpoints
        <Select compact value={policy.checkpoints} onChange={e => set({checkpoints:e.target.value})}>
          <option value="on_change">When results, periods or checks change</option>
          <option value="always">Every refresh</option>
        </Select>
      </label>
      {policy.checkpoints==="on_change" && <p className="text-xs text-muted-foreground">Unchanged scheduled reports skip alerts and recipient copies. You can always save a report manually.</p>}
      <fieldset className="grid min-w-0 gap-2">
        <legend className="mb-2 font-medium">Protect blocks from agent edits</legend>
        {missing.length>0 && <p className="text-xs">An earlier revision protected blocks that are now absent. Clear those protections before saving a new policy.</p>}
        {missing.map(id => <label className="flex items-center gap-2" key={id}>
          <input type="checkbox" checked onChange={()=>set({protected:protectedIDs.filter(key=>key!==id)})} />
          Missing block · {id}
        </label>)}
        {doc.blocks.map(block => <label key={block.id} className="flex items-start gap-2 break-words">
          <input className="mt-1" type="checkbox" checked={protectedIDs.includes(block.id)}
            onChange={e => set({protected:e.target.checked ? [...protectedIDs,block.id] : protectedIDs.filter(id => id!==block.id)})} />
          <span className="min-w-0">{block.title || block.field || block.kind} · {block.id}</span>
        </label>)}
      </fieldset>
      <p className="text-xs text-muted-foreground">Saving a changed policy creates a revision. Confirm any schedules again on that revision. Existing permissions still apply.</p>
      <Button size="sm" disabled={invalid} onClick={()=>onSave({...policy,purpose:policy.purpose.trim()})}>Save maintenance policy</Button>
    </fieldset>
  </details>;
}

export function SaveCheckpoint({disabled,onSave,workspace}) {
  const [label,setLabel]=React.useState("");
  const tooLong=bytes(label.trim())>160;
  const controls = <>
    <input className={field} aria-label="Checkpoint label" placeholder={workspace ? "Report name (optional)" : "Checkpoint label"}
      value={label} maxLength={160} onChange={e=>setLabel(e.target.value)} />
    <Button size="sm" disabled={disabled || tooLong} onClick={()=>onSave(label.trim())}>{workspace ? "Save" : "Save report"}</Button>
    {tooLong && <span role="alert">Shorten the label to 160 bytes.</span>}
  </>;
  return workspace ? <details>
    <summary><Save size={16}/>Save report</summary>
    <div className="doc-save">{controls}</div>
  </details> : controls;
}
