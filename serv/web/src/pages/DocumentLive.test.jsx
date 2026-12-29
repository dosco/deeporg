import React from "react";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { movePoint, offsetAt, pendingText, pointAt } from "../lib/document-text";
import { DocumentSheet } from "./DocumentSheet";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const target = {id:"shift",revision:2};
const member = "9191234567891234567";
const original = "🚚 Ship at noon.";
function view(revision, text, role="editor") {
  return {
    document:{ id:target.id, title:"Dispatch",revision,blocks:[{id:"shift",title:"Handoff",text,kind:"markdown"}] },
    access:{role,collaborative:true,grant:"grant1",from_revision:2}, head:revision,
    snapshot:{mode:"live",results:{},execution_id:"x"+revision}
  };
}
async function mount({ role="editor", edit, initial=view(2,original,role) } = {}) {
  const calls=[];
  let stream, latest=initial, signal, sessions=0;
  function send(event, data) {
    stream.enqueue(new TextEncoder().encode("event: "+event+"\ndata: "+JSON.stringify(data)+"\n\n"));
  }
  const present = (cursors=[]) => send("presence",{session:sessions === 1 ? "tab" : "new-tab",head:latest.head,cursors});
  vi.stubGlobal("fetch",vi.fn(async (_,opts)=>{
    const cmd=JSON.parse(opts.body);
    calls.push(cmd);
    if (cmd.action==="collaborate") {
      sessions++;
      signal=opts.signal;
      return new Response(new ReadableStream({start(c){stream=c;present();}}),{headers:{"Content-Type":"text/event-stream"}});
    }
    if (cmd.action==="edit") return edit(cmd);
    if (cmd.action==="history") return Response.json({head:latest.head,captures:[]});
    if (cmd.action==="status" || cmd.action==="cursor") return Response.json({head:latest.head,access:latest.access});
    return Response.json(latest);
  }));
  const app=render(<DocumentSheet target={target} writable onSelect={vi.fn()} onClose={vi.fn()} />);
  await screen.findByText("Live");
  return {calls,signal,app, drop:async()=>act(async()=>stream.close()),
    peer: async (peers,next=latest)=>act(async()=>{latest=next;present(peers);}),
    revoke:async()=>act(async()=>send("access",null))};
}
it("uses Unicode positions, keeps simultaneous inserts and flags overlaps",()=>{
  expect(pointAt(original,2)).toBe(1);
  expect(offsetAt(original,1)).toBe(2);
  expect(movePoint(original,"✅ "+original,4)).toBe(6);
  expect(pendingText("xy","xAy","xBy")).toBe("xBAy");
  expect(pendingText("abc","a","a!c")).toBeNull();
  expect(pendingText(original,original+" Later.","📦 Ship at noon.")).toBe("📦 Ship at noon. Later.");
});

it("displays remote carets, publishes only positions and preserves the local selection as text moves", async()=>{
  const room=await mount();
  const user=userEvent.setup();
  await user.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  note.setSelectionRange(2,7);
  fireEvent.select(note);
  await waitFor(()=>expect(room.calls).toContainEqual({...target,action:"cursor",session:"tab",cursor:{block:"shift",start:1,end:6}}));
  await room.peer([{block:"shift",member,start:1,end:3}]);
  expect(document.querySelector("[data-cursor]")).toHaveAttribute("data-cursor",member);
  await room.peer([],view(3,"OK "+original));
  await waitFor(()=>expect(note).toHaveValue("OK "+original));
  expect(note).toHaveFocus();
  expect([note.selectionStart,note.selectionEnd]).toEqual([5,10]);
  expect(room.calls.some(c=>c.action==="edit")).toBe(false);
  room.app.unmount();
  expect(room.signal.aborted).toBe(true);
});

it("queues keystrokes while saving and carries them over a concurrent edit",async()=>{
  let resolve;
  const room=await mount({edit:cmd=>cmd.revision===2 ? new Promise(r=>{resolve=r;}) : Response.json(view(4,cmd.patch.put[0].text))});
  await userEvent.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  fireEvent.change(note,{target:{value:original+" Keep"}});
  await waitFor(()=>expect(resolve).toBeDefined());
  fireEvent.change(note,{target:{value:original+" Keep dry."}});
  await room.peer([], view(3,"📦 Ship at noon. Keep"));
  await act(async()=>resolve(Response.json(view(3,"📦 Ship at noon. Keep"))));
  await waitFor(()=>expect(note).toHaveValue("📦 Ship at noon. Keep dry."));
  await screen.findByText(/Live results · Revision 4/);
  const edits=room.calls.filter(c=>c.action==="edit");
  expect(edits.map(e=>[e.revision,e.session,e.patch.put[0].text])).toEqual([[2,"tab",original+" Keep"],[3,"tab","📦 Ship at noon. Keep dry."]]);
});

it("keeps a conflicting draft until explicitly discarded or access ends",async()=>{
  const room=await mount({edit:()=>Response.json({error:"Conflict"},{status:409})});
  await userEvent.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  fireEvent.change(note,{target:{value:"Local draft"}});
  await screen.findByText(/overlaps yours/);
  await room.peer([],view(3,"Another version"));
  expect(note).toHaveValue("Local draft");
  await room.revoke();
  await screen.findByText("Document unavailable");
  expect(screen.queryByDisplayValue("Local draft")).toBeNull();
  expect(room.signal.aborted).toBe(true);
});

it("retains queued typing when a filtered read sees a newer head during a save",async()=>{
  const initial=view(2,original);
  initial.snapshot.inputs={filter_region:"East"};
  let resolve;
  const room=await mount({initial,edit:cmd=>cmd.revision===2 ? new Promise(r=>{resolve=r;}) :
    Response.json({...view(5,"Peer "+cmd.patch.put[0].text),snapshot:initial.snapshot})});
  await userEvent.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  fireEvent.change(note,{target:{value:"Sent"}});
  await waitFor(()=>expect(resolve).toBeDefined());
  fireEvent.change(note,{target:{value:"Sent more"}});
  const filtered=view(3,"Sent");
  filtered.snapshot.inputs=initial.snapshot.inputs;
  filtered.head=4;
  await room.peer([],filtered);
  await act(async()=>resolve(Response.json(view(3,"Sent"))));
  await screen.findByText(/Live results · Revision 5/);
  expect(note).toHaveValue("Peer Sent more");
  expect(room.calls.filter(c=>c.action==="edit").map(c=>c.revision)).toEqual([2,3]);
});

it("shows live notes to a viewer without sending their selections",async()=>{
  const room=await mount({role:"viewer"});
  await room.peer([{block:"shift",member,start:1,end:3}],view(3,"A peer update","viewer"));
  const note=await screen.findByLabelText("Handoff live text");
  expect(note).toHaveAttribute("readonly");
  expect(note).toHaveValue("A peer update");
  expect(screen.queryByText("Edit live")).toBeNull();
  await room.peer([]);
  await screen.findByText("A peer update");
  expect(room.calls.some(c=>["edit","cursor"].includes(c.action))).toBe(false);
});

it("keeps form input across peer edits but requires a fresh review before submitting",async()=>{
  function formView(revision, table="orders") {
    const v=view(revision,"Note "+revision);
    v.document.blocks.push({id:"route",kind:"form",title:"Routing",form:{
      table,operation:"insert",submit:"Send order",fields:[{column:"notes",label:"Notes",type:"text"}]
    }});
    return v;
  }
  const room=await mount({initial:formView(2)});
  const user=userEvent.setup();
  await user.type(screen.getByLabelText("Notes"),"Fragile");
  await user.click(screen.getByText("Review changes"));
  await room.peer([],formView(3));
  await screen.findByText(/Live results · Revision 3/);
  await user.click(screen.getByText("Send order"));
  await screen.findByText(/Review your values again/);
  expect(screen.getByLabelText("Notes")).toHaveValue("Fragile");
  expect(room.calls.some(c=>c.action==="submit")).toBe(false);
  await room.peer([],formView(4,"returns"));
  await screen.findByText(/Live results · Revision 4/);
  expect(screen.getByLabelText("Notes")).toHaveValue("");
});

it("shows a shared cell selection and saves a cell on commit",async()=>{
  function sheet(revision,value) {
    const v=view(revision,"");
    v.document.blocks=[{id:"grid",kind:"spreadsheet",title:"Plan",sheet:{cells:{A1:value}}}];
    v.snapshot.sheets={grid:{values:{A1:value}}};
    return v;
  }
  const room=await mount({initial:sheet(2,7),edit:()=>Response.json(sheet(3,9))});
  await room.peer([{member,block:"grid",cell:"B2"}]);
  const user=userEvent.setup();
  const peer=await screen.findByRole("button",{name:"B2"});
  expect(peer).toHaveAttribute("data-peer",member);
  const input=screen.getByLabelText("Plan cell A1");
  await user.clear(input);
  await user.type(input,"9");
  await waitFor(()=>expect(room.calls.some(c=>c.cursor?.cell==="A1")).toBe(true));
  await user.keyboard("{Enter}");
  await screen.findByText(/Live results · Revision 3/);
  expect(room.calls.find(c=>c.action==="edit")).toEqual({...target,action:"edit",session:"tab",patch:{sheets:[{id:"grid",cells:{A1:9}}]}});
});

it("rejoins after a dropped stream without replaying a save or retaining an old cursor",async()=>{
  const room=await mount({edit:cmd=>Response.json(view(3,cmd.patch.put[0].text))});
  await room.peer([{member,block:"shift",start:1,end:1}]);
  await userEvent.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  fireEvent.change(note,{target:{value:"Unsaved work"}});
  await room.drop();
  await screen.findByText("Reconnecting…");
  expect(document.querySelector("[data-cursor]")).toBeNull();
  expect(note).toHaveValue("Unsaved work");
  await screen.findByText(/Live results · Revision 3/,{}, {timeout:4000});
  expect(room.calls.filter(c=>c.action==="edit").map(c=>c.session)).toEqual(["new-tab"]);
});

it("retains this tab's filters after autosave and never sends them as document content",async()=>{
  const initial=view(2,original);
  initial.snapshot.inputs={filter_region:"East"};
  const room=await mount({initial, edit:cmd=>{
    const saved=view(3,cmd.patch.put[0].text);
    saved.snapshot.inputs={filter_region:"West"};
    Object.assign(initial,view(3,cmd.patch.put[0].text));
    initial.snapshot.inputs={filter_region:"East"};
    return Response.json(saved);
  }});
  await userEvent.click(screen.getByText("Edit live"));
  const note=screen.getByLabelText("Handoff live text");
  fireEvent.change(note,{target:{value:"Revised"}});
  await screen.findByText(/Live results · Revision 3/);
  expect(room.calls.filter(c=>c.action==="edit")).toHaveLength(1);
  expect(room.calls.find(c=>c.action==="edit")).not.toHaveProperty("inputs");
  expect(room.calls).toContainEqual({action:"live",id:target.id,revision:3,inputs:{filter_region:"East"}});
});
